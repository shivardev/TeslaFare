import tz from "tz-lookup";
import { plan } from "./planner.js";
async function get(endpoint, q) {
  const res = await fetch(endpoint + (q ? "?q=" + encodeURIComponent(q) : ""));
  if (!res.ok) throw Error(await res.text());
  return res.json();
}
async function resolve(name) {
  const direct = name.match(/^\s*(-?\d+\.?\d*)\s*,\s*(-?\d+\.?\d*)\s*$/);
  if (direct) return { name, point: [+direct[2], +direct[1]] };
  const f = (await get("/api/search", name)).features[0];
  if (!f) throw Error("Could not locate " + name);
  const p = f.properties;
  return {
    name: [
      ...new Set([p.name, p.city, p.state, p.country].filter(Boolean)),
    ].join(", "),
    point: f.geometry.coordinates,
  };
}
const coords = (points) =>
  points.map((p) => p.map((n) => n.toFixed(6)).join(",")).join(";");
async function route(points) {
  const r = (await get("/api/route", coords(points))).routes?.[0];
  if (!r) throw Error("No driving route found");
  return r;
}
// Project sites onto a simplified road polyline, then distribute slots along
// the corridor so a city cluster cannot fill the whole routing matrix.
function corridor(line, sites, count, prices) {
  const scale = 69 * Math.cos((line[0][1] * Math.PI) / 180);
  const x = line.map((p) => p[0]),
    y = line.map((p) => p[1]);
  const bounds = [
    Math.min(...x) - 30 / scale,
    Math.max(...x) + 30 / scale,
    Math.min(...y) - 0.45,
    Math.max(...y) + 0.45,
  ];
  let length = 0;
  const segments = line.slice(1).map(([lon, lat], i) => {
    const [a, b] = line[i],
      dx = (lon - a) * scale,
      dy = (lat - b) * 69,
      len = Math.hypot(dx, dy);
    const offset = length;
    length += len;
    return { a, b, dx, dy, len, offset };
  });
  const buckets = Array.from({ length: count }, () => []);
  for (const [id, name, lon, lat, power] of sites) {
    if (
      lon < bounds[0] ||
      lon > bounds[1] ||
      lat < bounds[2] ||
      lat > bounds[3]
    )
      continue;
    let distance = 30,
      progress;
    for (const { a, b, dx, dy, len, offset } of segments) {
      if (!len) continue;
      const u = (lon - a) * scale,
        v = (lat - b) * 69,
        t = Math.min(1, Math.max(0, (u * dx + v * dy) / (len * len)));
      const d = Math.hypot(u - dx * t, v - dy * t);
      if (d < distance) {
        distance = d;
        progress = (offset + t * len) / length;
      }
    }
    if (progress == null) continue;
    buckets[Math.min(count - 1, Math.floor(progress * count))].push({
      id,
      name,
      point: [lon, lat],
      power,
      distance,
      progress,
      pricing: prices[id]?.pricing,
      zone: tz(lat, lon),
    });
  }
  for (const b of buckets) b.sort((a, b) => a.distance - b.distance);
  const chosen = [];
  while (chosen.length < count && buckets.some((b) => b.length)) {
    for (const b of buckets)
      if (b.length && chosen.length < count) chosen.push(b.shift());
  }
  return chosen.sort((a, b) => a.progress - b.progress);
}
let cache;
async function prepare(s) {
  const key = JSON.stringify([s.from, s.stops, s.to]);
  if (cache?.key === key) return cache;
  postMessage({ status: "Finding your route…" });
  const points = [];
  for (const name of [s.from, ...s.stops.map((x) => x.name), s.to])
    points.push(await resolve(name));
  const sites = await get("/api/sites"),
    { prices } = await get("/prices.json");
  let baseMinutes = 0;
  const nodes = [points[0]];
  for (let i = 1; i < points.length; i++) {
    const r = await route([points[i - 1].point, points[i].point]);
    baseMinutes += r.duration / 60;
    nodes.push(
      ...corridor(
        r.geometry.coordinates,
        sites,
        Math.floor(36 / (points.length - 1)),
        prices,
      ),
      { ...points[i], dwell: s.stops[i - 1]?.dwell || 0 },
    );
  }
  postMessage({ status: "Checking road distances between chargers…" });
  const matrix = await get("/api/table", coords(nodes.map((n) => n.point)));
  if (!matrix.distances) throw Error("No road distances available");
  return (cache = { nodes, matrix, baseMinutes, key, points });
}
self.onmessage = async ({ data: s }) => {
  try {
    const { nodes, matrix, baseMinutes, points } = await prepare(s);
    const options = [];
    for (let i = 0; i <= s.hours * 2; i++) {
      postMessage({
        status:
          "Comparing departure " +
          (i + 1) +
          " of " +
          (s.hours * 2 + 1) +
          " on this device…",
      });
      const p = plan(
        nodes,
        matrix,
        { ...s, baseMinutes },
        s.departure + i * 1800000,
      );
      if (p) options.push(p);
    }
    options.sort((a, b) => a.cost - b.cost || a.minutes - b.minutes);
    const best = options[0];
    if (best) {
      // A drawing failure should not discard a valid road-matrix plan.
      try {
        best.geometry = (await route(best.path)).geometry.coordinates;
      } catch {}
    }
    postMessage({
      result: { options, points, sites: nodes.filter((n) => n.id) },
    });
  } catch (e) {
    postMessage({ error: e.message });
  }
};

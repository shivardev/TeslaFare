// Forward search on the road matrix. Each mandatory waypoint closes one leg.
// Keep a bounded set of cost/time/battery alternatives at each station.
const clocks = new Map();
export function rateAt(schedule, time, zone) {
  if (!schedule?.bands?.length) return;
  if (!clocks.has(zone))
    clocks.set(
      zone,
      new Intl.DateTimeFormat("en-US", {
        timeZone: zone,
        weekday: "short",
        hour: "2-digit",
        minute: "2-digit",
        hourCycle: "h23",
      }),
    );
  const parts = Object.fromEntries(
    clocks
      .get(zone)
      .formatToParts(time)
      .map((p) => [p.type, p.value]),
  );
  const minute = +parts.hour * 60 + +parts.minute;
  const day = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].indexOf(
    parts.weekday,
  );
  return schedule.bands.find(
    ({ days, start_minute: a, end_minute: b }) =>
      (!days?.length || days.includes(day)) &&
      (a === b ||
        (a < b ? minute >= a && minute < b : minute >= a || minute < b)),
  );
}
export function charge(car, from, to, band, power) {
  let minutes = 0,
    cost = 0;
  const kwh = ((to - from) * car.battery_usable_kwh) / 100;
  for (const [lo, hi, peak] of car.charging_curve_kw) {
    const kw = Math.min(peak, power || peak);
    const duration =
      ((Math.max(0, Math.min(to, hi) - Math.max(from, lo)) *
        car.battery_usable_kwh) /
        100 /
        kw) *
      60;
    minutes += duration;
    const rates = band.minute_rates;
    if (rates?.length)
      cost +=
        duration *
        rates[
          Math.min(
            rates.length - 1,
            [60, 100, 180].filter((x) => kw > x).length,
          )
        ];
  }
  return {
    minutes,
    kwh,
    cost: band.minute_rates?.length ? cost : kwh * band.price_per_kwh,
  };
}
const cheapest = (a, b) => a.cost - b.cost || a.minutes - b.minutes;
function prune(states) {
  // Preserve high-SOC arrivals even if buying more energy upstream costs more.
  const unique = new Map();
  for (const s of states.sort(cheapest)) {
    const key = Math.floor(s.soc / 2) + ":" + Math.floor(s.minutes / 20);
    if (!unique.has(key)) unique.set(key, s);
  }
  const labels = [...unique.values()];
  if (labels.length <= 48) return labels;
  const byRange = labels.slice().sort((a, b) => b.soc - a.soc);
  const byTime = labels.slice().sort((a, b) => a.minutes - b.minutes);
  return [
    ...new Set([
      ...labels.slice(0, 24),
      ...byRange.slice(0, 12),
      ...byTime.slice(0, 12),
    ]),
  ];
}
export function plan(nodes, matrix, settings, departure) {
  const {
    car,
    start,
    reserve,
    finish,
    fallback,
    overrides = {},
    excluded = [],
  } = settings;
  const arrivals = nodes.map(() => []);
  arrivals[0].push({
    departure,
    minutes: 0,
    drive: 0,
    cost: 0,
    miles: 0,
    soc: start,
    stops: [],
    path: [nodes[0].point],
  });
  const last = nodes.length - 1;
  for (let i = 0; i < last; i++) {
    const here = nodes[i];
    if (here.id && excluded.includes(here.id)) continue;
    const edges = [];
    for (let j = i + 1; j <= last; j++) {
      const meters = matrix.distances[i][j],
        seconds = matrix.durations[i][j];
      if (meters != null && seconds != null) {
        const miles = meters / 1609.344;
        const use =
          ((miles * car.highway_wh_per_mile) / 1000 / car.battery_usable_kwh) *
          100;
        const need = use + (j === last ? finish : reserve);
        if (need <= 100)
          edges.push({ j, miles, use, need, drive: seconds / 60 });
      }
      if (!nodes[j].id) break;
    }
    for (const state of prune(arrivals[i])) {
      const at = departure + state.minutes * 60000;
      const manual = overrides[here.id];
      const saved = here.id && rateAt(here.pricing, at, here.zone);
      const band =
        manual != null
          ? { price_per_kwh: manual }
          : saved || { price_per_kwh: fallback };
      const source = manual != null ? "Manual" : saved ? "Saved" : "Estimate";
      const targets = here.id
        ? [
            ...new Set([
              ...edges.map((e) => Math.ceil(e.need * 2) / 2),
              50,
              60,
              70,
              80,
              85,
              95,
              100,
            ]),
          ]
        : [state.soc];
      for (const target of targets) {
        if (here.id && target <= state.soc) continue;
        const session = charge(car, state.soc, target, band, here.power);
        const minutes = state.minutes + session.minutes + (here.dwell || 0);
        const stops = i
          ? [
              ...state.stops,
              { ...here, ...session, source, at, arrival: state.soc, target },
            ]
          : [];
        for (const e of edges) {
          if (target + 1e-8 < e.need) continue;
          const drive = state.drive + e.drive;
          if (drive > settings.baseMinutes + settings.maxExtra) continue;
          arrivals[e.j].push({
            departure,
            drive,
            minutes: minutes + e.drive,
            cost: state.cost + session.cost,
            miles: state.miles + e.miles,
            soc: target - e.use,
            stops,
            path: [...state.path, nodes[e.j].point],
          });
          if (arrivals[e.j].length > 1500) arrivals[e.j] = prune(arrivals[e.j]);
        }
      }
    }
    arrivals[i] = [];
  }
  return arrivals[last].sort(cheapest)[0];
}

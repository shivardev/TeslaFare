import React, { useState, useEffect, useRef } from "react";
import { createRoot } from "react-dom/client";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import "./style.css";
import cars from "./cars.json";

const money = (n) => "$" + n.toFixed(2);
const duration = (n) =>
  Math.floor(Math.round(n) / 60) + "h " + (Math.round(n) % 60) + "m";
const clock = (t) =>
  new Date(t).toLocaleString([], {
    weekday: "short",
    hour: "numeric",
    minute: "2-digit",
  });
const latLng = ([lng, lat]) => [lat, lng];
const future = new Date(Math.ceil(Date.now() / 1800000) * 1800000);
const localDate = new Date(future - future.getTimezoneOffset() * 60000)
  .toISOString()
  .slice(0, 16);
const defaults = {
  from: "",
  to: "",
  stops: [],
  car: cars.find((c) => c.id === "model_y_standard_2026"),
  start: 100,
  reserve: 10,
  finish: 10,
  hours: 6,
  maxExtra: 60,
  fallback: 0.4,
  overrides: {},
  excluded: [],
};
function initial() {
  try {
    return {
      ...defaults,
      ...JSON.parse(localStorage.getItem("tf-settings")),
      time: localDate,
    };
  } catch {
    return { ...defaults, time: localDate };
  }
}
function RouteMap({ plan, points }) {
  const element = useRef();
  useEffect(() => {
    const map = L.map(element.current, { scrollWheelZoom: false });
    L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
      attribution: "© OpenStreetMap contributors",
      maxZoom: 19,
    }).addTo(map);
    const line = L.polyline((plan.geometry || plan.path).map(latLng), {
      color: "#126451",
      weight: 5,
      dashArray: plan.geometry ? null : "6,8",
    }).addTo(map);
    map.fitBounds(line.getBounds(), { padding: [26, 26] });
    const labels = [points[0], ...plan.stops, points.at(-1)];
    labels.forEach((s, i) => {
      const text = document.createElement("b");
      text.textContent = s.name;
      L.circleMarker(latLng(s.point), {
        radius: 8,
        color: "#fff",
        weight: 3,
        fillColor: s.id ? "#db542e" : "#103b38",
        fillOpacity: 1,
      })
        .bindTooltip(text)
        .addTo(map);
    });
    return () => map.remove();
  }, [plan, points]);
  return <div className="map" ref={element} />;
}
function Summary({ result }) {
  const [index, select] = useState(0);
  const [road, setRoad] = useState(null);
  const { options, points } = result,
    plan = options[index];
  useEffect(() => {
    if (!plan || plan.geometry) return;
    const controller = new AbortController();
    const q = plan.path
      .map((p) => p.map((v) => v.toFixed(6)).join(","))
      .join(";");
    fetch("/api/route?q=" + encodeURIComponent(q), {
      signal: controller.signal,
    })
      .then((r) => r.json())
      .then((r) =>
        setRoad({ ...plan, geometry: r.routes[0].geometry.coordinates }),
      )
      .catch(() => {});
    return () => controller.abort();
  }, [plan]);
  if (!plan)
    return (
      <h2>
        No feasible route found. Check your reserves, charging stops and driving
        time limit.
      </h2>
    );
  const shown = road?.departure === plan.departure ? road : plan;
  const estimated = plan.stops.some((s) => s.source === "Estimate");
  return (
    <>
      <div className="row">
        <h2>{index === 0 ? "Lowest estimated cost" : "Selected departure"}</h2>
        <select
          aria-label="Departure options"
          value={index}
          onChange={(e) => select(+e.target.value)}
        >
          {options.map((p, i) => (
            <option key={i} value={i}>
              {clock(p.departure)} · {money(p.cost)} · {duration(p.minutes)}
            </option>
          ))}
        </select>
      </div>
      <div className="metrics">
        {[
          [money(plan.cost), "Charging"],
          [Math.round(plan.miles) + " mi", "Distance"],
          [duration(plan.minutes), "Trip time"],
          [Math.floor(plan.soc) + "%", "Arrival"],
        ].map(([v, k]) => (
          <div key={k}>
            <strong>{v}</strong>
            {k}
          </div>
        ))}
      </div>
      {estimated && (
        <p className="warn">
          Some stops use your fallback price. Check rates before leaving.
        </p>
      )}
      <RouteMap plan={shown} points={points} />
      {!shown.geometry && (
        <small>
          Dashed lines connect stops directly. Road geometry unavailable or
          loading.
        </small>
      )}
      <div className="timeline">
        <article>
          <b>{points[0].name}</b>
          <span>{clock(plan.departure)}</span>
        </article>
        {plan.stops.map((s, i) => (
          <article key={i}>
            <b>
              {s.id ? (
                <a
                  href={
                    "https://www.tesla.com/findus/location/supercharger/" +
                    encodeURIComponent(s.id)
                  }
                  target="_blank"
                  rel="noreferrer"
                >
                  {s.name}
                </a>
              ) : (
                s.name
              )}
            </b>
            <span>{clock(s.at)}</span>
            {s.id ? (
              <small>
                {Math.floor(s.arrival)}% → {s.target}% · {s.kwh.toFixed(1)} kWh
                · {Math.ceil(s.minutes)} min · {money(s.cost)} ({s.source})
              </small>
            ) : (
              <small>
                {s.dwell} min stop · {Math.floor(s.arrival)}% arrival
              </small>
            )}
          </article>
        ))}
        <article>
          <b>{points.at(-1).name}</b>
          <span>{clock(plan.departure + plan.minutes * 60000)}</span>
        </article>
      </div>
    </>
  );
}
function App() {
  const [s, set] = useState(initial),
    [status, message] = useState(""),
    [error, fail] = useState(""),
    [result, show] = useState(null),
    [dirty, mark] = useState(false);
  const worker = useRef(),
    run = useRef(0);
  useEffect(() => {
    const w = (worker.current = new Worker("/worker.js"));
    w.onmessage = ({ data }) => {
      message(data.status || "");
      if (data.error) fail(data.error);
      if (data.result) {
        show({ ...data.result, run: ++run.current });
        mark(false);
      }
    };
    w.onerror = () => {
      message("");
      fail("Planner worker failed. Reload to retry.");
    };
    return () => w.terminate();
  }, []);
  function update(patch) {
    mark(true);
    set({ ...s, ...patch });
  }
  function submit(e) {
    e.preventDefault();
    try {
      localStorage.setItem("tf-settings", JSON.stringify(s));
    } catch {}
    message("Preparing trip…");
    fail("");
    worker.current.postMessage({ ...s, departure: new Date(s.time).getTime() });
  }
  function field(label, k, type = "text", props = {}) {
    return (
      <label>
        {label}
        <input
          required
          type={type}
          value={s[k]}
          onChange={(e) =>
            update({
              [k]:
                type === "number" && e.target.value !== ""
                  ? +e.target.value
                  : e.target.value,
            })
          }
          {...props}
        />
      </label>
    );
  }
  function stop(i, patch) {
    update({
      stops: s.stops.map((v, j) => (j === i ? { ...v, ...patch } : v)),
    });
  }
  return (
    <>
      <header>
        <b>⚡ TeslaFare</b>
        <span>Road trip planner</span>
      </header>
      <main>
        <form id="plan" onSubmit={submit}>
          <fieldset disabled={!!status}>
            <h2>Plan your drive</h2>
            {field("From", "from", "text", {
              placeholder: "City, address or lat, lon",
            })}
            {s.stops.map((v, i) => (
              <div className="row" key={i}>
                <label>
                  Stop {i + 1}
                  <input
                    required
                    value={v.name}
                    onChange={(e) => stop(i, { name: e.target.value })}
                  />
                </label>
                <label>
                  Minutes
                  <input
                    type="number"
                    min="0"
                    max="1440"
                    required
                    value={v.dwell}
                    onChange={(e) => stop(i, { dwell: +e.target.value })}
                  />
                </label>
                <button
                  type="button"
                  aria-label="Remove stop"
                  className="link"
                  onClick={() =>
                    update({ stops: s.stops.filter((_, j) => i !== j) })
                  }
                >
                  ×
                </button>
              </div>
            ))}
            {s.stops.length < 8 && (
              <button
                className="link"
                type="button"
                onClick={() =>
                  update({ stops: [...s.stops, { name: "", dwell: 15 }] })
                }
              >
                + Add stop
              </button>
            )}
            {field("To", "to", "text", { placeholder: "Destination" })}
            <label>
              Vehicle
              <select
                value={s.car.id}
                onChange={(e) =>
                  update({ car: cars.find((c) => c.id === e.target.value) })
                }
              >
                {cars.map((c) => (
                  <option value={c.id} key={c.id}>
                    {c.label}
                  </option>
                ))}
              </select>
            </label>
            <div className="grid">
              {field("Start %", "start", "number", { min: 1, max: 100 })}
              {field("Arrival min %", "finish", "number", { min: 0, max: 100 })}
            </div>
            {field(
              "Earliest departure · device time",
              "time",
              "datetime-local",
            )}
            <div className="grid">
              {field("Search next (h)", "hours", "number", { min: 0, max: 24 })}
              {field("Fallback $/kWh", "fallback", "number", {
                min: 0.01,
                max: 5,
                step: 0.01,
              })}
            </div>
            <details>
              <summary>Battery & detour settings</summary>
              <div className="grid">
                {field("Stop min %", "reserve", "number", { min: 0, max: 100 })}
                {field("Extra drive (min)", "maxExtra", "number", {
                  min: 0,
                  max: 600,
                })}
                {["battery_usable_kwh", "highway_wh_per_mile"].map((k, i) => (
                  <label key={k}>
                    {i ? "Wh / mile" : "Usable kWh"}
                    <input
                      type="number"
                      min="1"
                      step=".1"
                      required
                      value={s.car[k]}
                      onChange={(e) =>
                        update({ car: { ...s.car, [k]: +e.target.value } })
                      }
                    />
                  </label>
                ))}
              </div>
            </details>
            <button className="primary">
              {status
                ? "Planning…"
                : result
                  ? "Recalculate"
                  : "Find charging plans"}{" "}
              →
            </button>
          </fieldset>
          <small>
            Times use {Intl.DateTimeFormat().resolvedOptions().timeZone}. This
            browser saves your entries and manual prices. Addresses and
            coordinates go to route providers.
          </small>
          <br />
          <button
            type="button"
            className="link"
            disabled={!!status}
            onClick={() => {
              localStorage.removeItem("tf-settings");
              location.reload();
            }}
          >
            Clear saved trip and prices
          </button>
        </form>
        <section aria-live="polite">
          {status && <p role="status">{status}</p>}
          {error && <p role="alert">{error}</p>}
          {result && dirty && (
            <p className="warn">
              Showing the previous plan. Recalculate to apply changes.
            </p>
          )}
          {!result && !status && (
            <div className="welcome">
              <small>TESLAFARE / LITE</small>
              <h1>
                When should
                <br />
                you charge?
              </h1>
              <p>
                Compare departures in 30-minute steps. See the cost, charging
                time and arrival battery for each plan.
              </p>
            </div>
          )}
          {result && (
            <>
              <Summary key={result.run} result={result} />
              <details>
                <summary>
                  Charger prices & exclusions ({result.sites.length})
                </summary>
                <p>
                  Enter a price per kWh or exclude a station, then recalculate.
                  Saved rates may be outdated.
                </p>
                {[...new Map(result.sites.map((v) => [v.id, v])).values()].map(
                  (v) => (
                    <div className="station" key={v.id}>
                      <label>
                        <input
                          type="checkbox"
                          disabled={!!status}
                          checked={!s.excluded.includes(v.id)}
                          onChange={(e) =>
                            update({
                              excluded: e.target.checked
                                ? s.excluded.filter((id) => id !== v.id)
                                : [...s.excluded, v.id],
                            })
                          }
                        />
                        {v.name}
                      </label>
                      <input
                        form="plan"
                        disabled={!!status}
                        aria-label={v.name + " price"}
                        type="number"
                        min="0"
                        step=".001"
                        max="5"
                        placeholder={v.pricing ? "Saved" : "Estimate"}
                        value={s.overrides[v.id] ?? ""}
                        onChange={(e) =>
                          update({
                            overrides: {
                              ...s.overrides,
                              [v.id]:
                                e.target.value === ""
                                  ? undefined
                                  : +e.target.value,
                            },
                          })
                        }
                      />
                    </div>
                  ),
                )}
              </details>
            </>
          )}
          <footer>
            Saved prices come from a snapshot and may be outdated. Planning
            estimates only. Confirm stops, battery and live prices in Tesla
            navigation. Routing by OSRM · Photon · OpenStreetMap ·
            supercharge.info
          </footer>
        </section>
      </main>
    </>
  );
}
createRoot(document.getElementById("root")).render(<App />);

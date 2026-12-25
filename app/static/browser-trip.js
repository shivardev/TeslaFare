// Only loaded in the standalone SPA. The classic site remains the reference.
const localTrips = new WeakMap();
function runOptimizer(inputs, required, departure, explanation) {
  return new Promise((resolve, reject) => {
    const worker = new Worker("/static/optimizer.js?v=40");
    worker.onerror = (event) => {
      worker.terminate();
      reject(new Error(event.message || "Browser optimizer unavailable"));
    };
    worker.onmessage = ({ data }) => {
      if (data.completed) {
        updateProgressPanel({
          stage: "optimizing",
          message: "Comparing charging plans on this device",
          departure_completed: data.completed,
          departure_total: inputs.departures.length,
        });
        return;
      }
      worker.terminate();
      resolve(data.result);
    };
    worker.postMessage({ inputs, required, departure, explanation });
  });
}
async function attachRoads(id, plan) {
  const response = await apiFetch(
    "/api/trips/" + encodeURIComponent(id) + "/geometry",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ indices: plan.indices }),
    },
  );
  if (!response.ok) throw Error("Could not draw route");
  plan.route_geometry = (await response.json()).geometry;
  delete plan.indices;
}
async function browserTrip(request) {
  const response = await apiFetch("/api/trip/prepare", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(request),
    signal: AbortSignal.timeout?.(60000),
  });
  if (!response.ok) {
    if (response.status === 404 || response.status === 405) return null;
    throw Error((await response.json()).detail || "Could not prepare route");
  }
  const { trip, replay, ...inputs } = await response.json();
  if (request.leave_now && (inputs.departures.length !== 1 || !("origin_timezone" in trip))) {
    throw Error("This API does not support leave-now trips.");
  }
  if (!request.leave_now && !replay) {
    const now = Date.now();
    inputs.departures = inputs.departures.filter(d => Date.parse(d) >= now);
    if (!inputs.departures.length) throw Error("Choose a future departure or use Leave now.");
    trip.departures_tested = inputs.departures.length;
  }
  ++progressPollToken;
  inputs.cfg.prefer_margin = request.prefer_margin !== false;
  const { plans, departure_options, stop_alternatives = [] } = await runOptimizer(inputs);
  // A weak signal may lose the road drawing. The plan itself is still good.
  for (const plan of plans) {
    try { await attachRoads(trip.trip_id, plan); } catch (_) { delete plan.indices; }
  }
  for (const plan of [...departure_options,...stop_alternatives]) delete plan.indices;
  if (!plans.length)
    trip.warnings.push(
      "No feasible route was found within the configured SOC and detour constraints.",
    );
  Object.assign(trip, { plans, departure_options, stop_alternatives });
  if (replay && departure_options.length) {
    const delta = (p) =>
      Math.abs(Date.parse(p.departure_time) - Date.parse(replay.departure));
    const closest = departure_options.reduce((a, b) =>
      delta(a) <= delta(b) ? a : b,
    );
    const expected = replay.stations.map((s) => s[0]);
    const actual = closest.stops.map((s) => s.station_id);
    trip.replay_validation = {
      label: replay.label,
      actual_cost: replay.actual_cost,
      actual_kwh: replay.actual_kwh,
      actual_stations: replay.stations.map((s) => s[1]),
      modeled_cost: closest.charging_cost,
      modeled_kwh: closest.kwh_purchased,
      modeled_stations: closest.stops.map((s) => s.station_name),
      modeled_departure: closest.departure_time,
      cost_delta: +(closest.charging_cost - replay.actual_cost).toFixed(2),
      kwh_delta: +(closest.kwh_purchased - replay.actual_kwh).toFixed(2),
      exact_station_sequence:
        JSON.stringify(expected) === JSON.stringify(actual),
      matched_station_count: new Set(
        actual.filter((id) => expected.includes(id)),
      ).size,
    };
  }
  localTrips.set(trip, inputs);
  return trip;
}
async function localWhatIf(trip, plan, id) {
  const inputs = localTrips.get(trip);
  if (!inputs) return null;
  const { plans } = await runOptimizer(inputs, id, plan.departure_time);
  if (!plans.length) return { feasible: false, plan: null };
  const best = plans[0];
  best.category = "WHAT IF";
  await attachRoads(trip.trip_id, best);
  return {
    feasible: true,
    plan: best,
    cost_delta: +(best.charging_cost - plan.charging_cost).toFixed(2),
    minutes_delta: +(best.total_minutes - plan.total_minutes).toFixed(1),
  };
}

async function localExplanation(trip, plan) {
  const inputs = localTrips.get(trip);
  if (!inputs) return null;
  return (await runOptimizer(inputs, null, null, plan)).chargers;
}

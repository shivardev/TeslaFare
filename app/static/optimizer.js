class Queue {
  items = [];
  sequence = 0;
  before(a, b) {
    return (
      a.priority < b.priority || (a.priority === b.priority && a.seq < b.seq)
    );
  }
  push(s, priority) {
    s.seq = this.sequence++;
    s.priority = priority;
    const a = this.items;
    let i = a.length;
    while (i > 0 && this.before(s, a[(i - 1) >> 1])) {
      a[i] = a[(i - 1) >> 1];
      i = (i - 1) >> 1;
    }
    a[i] = s;
  }
  pop() {
    const a = this.items,
      first = a[0],
      last = a.pop();
    if (a.length) {
      let i = 0;
      while (i * 2 + 1 < a.length) {
        let j = i * 2 + 1;
        if (j + 1 < a.length && this.before(a[j + 1], a[j])) j++;
        if (!this.before(a[j], last)) break;
        a[i] = a[j];
        i = j;
      }
      a[i] = last;
    }
    return first;
  }
}
function round(n, d = 0) {
  const factor = 10 ** d,
    v = n * factor;
  if (v % 1 === 0.5 && Math.floor(v) % 2 === 0) return Math.floor(v) / factor;
  return Math.round(v) / factor;
}
const clocks = new Map();
function bandAt(node, ms) {
  const schedule = node.pricing;
  if (!["flat", "time_of_use", "estimate"].includes(schedule?.kind)) return;
  const zone = node.timezone || "UTC";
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
      .formatToParts(ms)
      .map((p) => [p.type, p.value]),
  );
  const minute = Number(parts.hour) * 60 + Number(parts.minute);
  const day = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].indexOf(
    parts.weekday,
  );
  return schedule.bands.find(
    ({ start_minute: a, end_minute: b, days }) =>
      (!days?.length || days.includes(day)) &&
      (a === b ||
        (a < b ? minute >= a && minute < b : minute >= a || minute < b)),
  );
}
function tier(rates, kw) {
  return rates[
    Math.min(
      rates.length - 1,
      Number(kw > 60) + Number(kw > 100) + Number(kw > 180),
    )
  ];
}
function session(charging, start, end, band) {
  const kwh = ((end - start) / 100) * charging.battery_usable_kwh;
  let minutes = 0,
    cost = 0;
  for (const [lo, hi, kw] of charging.curve_kw) {
    const overlap = Math.max(0, Math.min(end, hi) - Math.max(start, lo));
    const duration =
      (((overlap / 100) * charging.battery_usable_kwh) / kw) * 60;
    minutes += duration;
    if (band.minute_rates?.length)
      cost += duration * tier(band.minute_rates, kw);
  }
  if (!band.minute_rates?.length) cost = kwh * Math.max(0, band.price_per_kwh);
  return { kwh, minutes, cost };
}
const costOrder = (a, b) =>
  a.charging_cost - b.charging_cost || a.total_minutes - b.total_minutes;
const timeOrder = (a, b) =>
  a.total_minutes - b.total_minutes || a.charging_cost - b.charging_cost;
const iso = (ms) => new Date(ms).toISOString();
// Compare a quick reachability search with a bounded pass through stations
// in route order. Progress alone can skip a cheaper intermediate charger.
function search(inputs, departure, required) {
  const quick = explore(inputs, departure, required, false);
  if (inputs.replay || inputs.cfg.quick_only) return quick;
  const candidates = [
    ...quick,
    ...explore(inputs, departure, required, true),
    ...explore(inputs, departure, required, false, true),
    ...explore(inputs, departure, required, true, true),
  ].sort(costOrder);
  const seen = new Set();
  return candidates.filter(p => {
    const key = JSON.stringify([p.indices, p.stops.map(s => s.departure_soc)]);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}
function explore({ graph, cfg, energy, charging, replay }, departure, required, sweep, practical = false) {
  const overhead = replay ? 0 : (cfg.setup_minutes ?? 5);
  const { nodes, distances_miles: D, durations_minutes: T } = graph;
  const last = nodes.length - 1,
    start = Date.parse(departure);
  const limitMiles =
    graph.base_distance_miles * (1 + cfg.max_route_detour_percent / 100);
  const limitMinutes =
    graph.base_duration_minutes + cfg.max_total_extra_driving_minutes;
  const soc = (miles) =>
    ((miles * energy.highway_wh_per_mile) / 1000 / energy.battery_usable_kwh) *
    100;
  const reserve = (n) =>
    n.kind === "charger" ? cfg.min_charger_soc : cfg.destination_soc;
  const requiredProgress = Math.max(
    ...nodes
      .filter((n) => n.kind === "charger" && n.id === required)
      .map((n) => n.progress),
  );
  const rates = nodes.flatMap((n) =>
    (n.pricing?.bands || []).map((b) =>
      b.minute_rates?.length
        ? Math.min(
            ...charging.curve_kw.map(
              ([, , kw]) => (tier(b.minute_rates, kw) * 60) / kw,
            ),
          )
        : b.price_per_kwh,
    ),
  );
  const floor = rates.length ? Math.min(...rates) : 0;
  const targets = nodes.map((node, i) => {
    const values = new Set(
      [50, 60, 70, 80, cfg.max_preferred_charge_soc].filter(
        (t) => t <= cfg.max_preferred_charge_soc,
      ),
    );
    nodes.forEach((n, j) => {
      if (n.progress <= node.progress + 1e-5 || D[i][j] == null) return;
      const need = soc(D[i][j]) + reserve(n);
      if (need <= cfg.absolute_max_charge_soc + 1e-9)
        values.add(Math.ceil(2 * need - 1e-9) / 2);
    });
    return [...values]
      .filter((t) => t <= cfg.absolute_max_charge_soc + 1e-6)
      .sort((a, b) => a - b);
  });
  const counts = nodes.map(() => 0);
  const departuresSeen = nodes.map(() => new Map());
  const heap = new Queue(),
    labels = new Map(),
    plans = [],
    seen = new Set();
  heap.push(
    {
      i: 0,
      soc: cfg.starting_soc,
      ms: start,
      cost: 0,
      drive: 0,
      charge: 0,
      dwell: 0,
      miles: 0,
      kwh: 0,
      stops: [],
      waypoints: [],
      indices: [],
      done: false,
    },
    0,
  );
  let evaluated = 0;
  const perStation = Math.max(4, Math.min(32, Math.floor(cfg.max_states / nodes.length) - 1));
  while (heap.items.length && evaluated < cfg.max_states) {
    const s = heap.pop(),
      i = s.i,
      n = nodes[i];
    if (sweep && i !== last && ++counts[i] > perStation) continue;
    evaluated++;
    if (i === last) {
      if (required && !s.done) continue;
      const signature = JSON.stringify(s.stops.map((v) => v.station_id));
      if (seen.has(signature)) continue;
      seen.add(signature);
      plans.push({
        category: "",
        departure_time: departure,
        arrival_time: iso(s.ms),
        total_miles: round(s.miles, 1),
        extra_miles_vs_fastest: 0,
        driving_minutes: round(s.drive, 1),
        charging_minutes: round(s.charge, 1),
        dwell_minutes: round(s.dwell, 1),
        setup_minutes: overhead * s.stops.length,
        total_minutes: round(s.drive + s.charge + s.dwell + overhead * s.stops.length, 1),
        charging_cost: round(s.cost, 2),
        kwh_purchased: round(s.kwh, 2),
        starting_soc: round(cfg.starting_soc, 1),
        arrival_soc: round(s.soc, 1),
        stops: s.stops,
        waypoints: s.waypoints,
        route_geometry: [],
        indices: s.indices,
      });
      if (plans.length >= Math.max(6, cfg.results_per_departure * 3)) break;
      continue;
    }

    const charger = n.kind === "charger";
    const choices = charger
      ? targets[i].filter((t) => t > s.soc + 0.05)
      : [s.soc];
    const band = charger ? bandAt(n, s.ms) : null;
    // Keep arrival pricing, but flag a possible change before plug-in.
    const rateBoundary = band && overhead > 0 && n.pricing.kind === "time_of_use"
      && bandAt(n, s.ms + overhead * 60000) !== band;
    for (const target of choices) {
      if (target < s.soc - 1e-6) continue;
      let stops = s.stops,
        indices = s.indices,
        done = s.done,
        delta = { minutes: 0, cost: 0, kwh: 0 };
      if (target > s.soc + 0.05) {
        if (!band) continue;
        delta = session(charging, s.soc, target, band);
        if (practical && ((!sweep && target > cfg.max_preferred_charge_soc) || delta.minutes < 5)) continue;
        if (sweep) {
          const time = s.ms + (delta.minutes + overhead) * 60000;
          const cost = s.cost + delta.cost;
          const bin = [target, Math.floor(time / 900000), s.done].join('/');
          const prev = departuresSeen[i].get(bin);
          if (prev && prev.cost <= cost && prev.time <= time &&
              prev.drive <= s.drive && prev.miles <= s.miles) continue;
          departuresSeen[i].set(bin, {cost, time, drive:s.drive, miles:s.miles});
        }
        const perMinute = !!band.minute_rates?.length;
        stops = [
          ...stops,
          {
            setup_minutes: overhead,
            miles_from_start: round(s.miles, 1),
            station_id: n.id,
            station_name: n.name,
            tesla_url: n.charger.tesla_url,
            arrival_time: iso(s.ms),
            arrival_soc: round(s.soc, 1),
            price_per_kwh: round(
              perMinute ? delta.cost / delta.kwh : band.price_per_kwh,
              4,
            ),
            rate_boundary: !!rateBoundary,
            price_is_estimate: n.pricing.kind === "estimate",
            billed_per_minute: perMinute,
            kwh_purchased: round(delta.kwh, 2),
            departure_soc: round(target, 1),
            charging_minutes: round(delta.minutes, 1),
            cost: round(delta.cost, 2),
            coordinate: n.coordinate,
          },
        ];
        indices = [...indices, i];
        done = done || n.id === required;
      }
      for (let j = i + 1; j < nodes.length; j++) {
        const next = nodes[j];
        if (
          next.leg !== n.leg + Number(n.kind === "waypoint") ||
          // Parked at or just past a charger: it has no progress ahead of the start, but it is usable.
          (i !== 0 && next.kind === "charger" && next.progress <= n.progress + 0.002)
        )
          continue;
        if (required && !done && next.progress > requiredProgress + 1e-9)
          continue;
        if (D[i][j] == null || T[i][j] == null) continue;
        const arrival = target - soc(D[i][j]),
          miles = s.miles + D[i][j],
          drive = s.drive + T[i][j];
        // A charger under 3 miles from the start is reachable below the normal reserve.
        const needed = i === 0 && next.kind === "charger" && D[i][j] < 3 ? Math.min(2, reserve(next)) : reserve(next);
        if (
          arrival < needed - 1e-6 ||
          miles > limitMiles + 1e-6 ||
          drive > limitMinutes + 1e-6
        )
          continue;
        const at = s.ms + (delta.minutes + (charger ? overhead : 0) + T[i][j]) * 60000,
          wp = next.kind === "waypoint",
          dwell = wp ? next.dwell_minutes : 0,
          ms = at + dwell * 60000;
        const cost = s.cost + delta.cost,
          charge = s.charge + delta.minutes;
        const key = [
          j,
          round(arrival / 2.5),
          Math.floor((ms - start) / 900000),
          done,
        ].join("/");
        const bucket = labels.get(key) || [],
          c = round(cost, 5),
          t = round(drive + charge + overhead * stops.length, 2);
        if (
          bucket.some(([money, time]) => money <= c + 1e-6 && time <= t + 0.5)
        )
          continue;
        bucket.push([c, t]);
        bucket.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
        bucket.splice(3);
        labels.set(key, bucket);
        const remaining =
          D[j][last] == null
            ? 0
            : (Math.max(0, soc(D[j][last]) + cfg.destination_soc - arrival) /
                100) *
              energy.battery_usable_kwh *
              floor;
        const priority =
          sweep ? j * 10000 + (practical ? stops.length * 5 : 0) + cost + remaining + (drive + charge + stops.length * overhead) * 0.015
            : nodes.length > 12 ? -next.progress * 10000 + cost
            : cost + remaining + (drive + charge) * 1e-6;
        const waypoints = wp
          ? [
              ...s.waypoints,
              {
                index: next.waypoint_index,
                name: next.name,
                coordinate: next.coordinate,
                arrival_time: iso(at),
                arrival_soc: round(arrival, 1),
                dwell_minutes: dwell,
                departure_time: iso(ms),
              },
            ]
          : s.waypoints;
        heap.push(
          {
            i: j,
            soc: arrival,
            ms,
            cost,
            drive,
            charge,
            dwell: s.dwell + dwell,
            miles,
            kwh: s.kwh + delta.kwh,
            stops,
            waypoints,
            indices: wp ? [...indices, j] : indices,
            done,
          },
          priority,
        );
      }
    }
  }
  const ranked = plans.sort(costOrder).slice(0, cfg.results_per_departure);
  if (practical && plans.length) {
    const fewest = plans.reduce((a,b) => a.stops.length <= b.stops.length ? a : b);
    if (!ranked.includes(fewest)) ranked.push(fewest);
  }
  return ranked;
}
// Compare the money saved by an extra stop only against trips leaving at
// the same instant. Time-of-use prices can change between departures.
function selectPlans(pool, base, cfg = {}) {
  if (!pool.length) return [];
  const best = (list, compare) =>
    list.reduce((a, b) => (compare(a, b) <= 0 ? a : b));
  const distance = p => {
    if (!cfg.preferred) return 0;
    const local = !/(Z|[+-]\d\d:\d\d)$/.test(cfg.preferred);
    const at = local ? p.departure_time.slice(0,19) + 'Z' : p.departure_time;
    return Math.abs(Date.parse(at) - Date.parse(cfg.preferred + (local ? 'Z' : '')));
  };
  const byCost = (a,b) => a.charging_cost - b.charging_cost ||
    distance(a) - distance(b) || timeOrder(a,b);
  const cheap = best(pool, byCost);
  const minimum = cfg.min_stop_saving ?? 3;
  const acceptable = pool.filter(p => !pool.some(q =>
    p.departure_time === q.departure_time && q.stops.length < p.stops.length &&
    q.charging_cost - p.charging_cost + 1e-6 < minimum * (p.stops.length - q.stops.length)));
  const score = p => p.charging_cost +
    p.stops.filter(s => s.departure_soc > 85).length * 2 +
    p.stops.filter(s => s.charging_minutes < 5).length * 2 +
    p.stops.filter((s, i) => s.miles_from_start - (p.stops[i - 1]?.miles_from_start || 0) < 35).length * 1.5;
  const practical = best(acceptable, (a,b) => score(a) - score(b) || byCost(a,b));
  const same = pool.filter(p => p.departure_time === practical.departure_time);
  const categories = [
    [practical === cheap ? "CHEAPEST" : "PRACTICAL", practical],
    ["CHEAPEST", cheap],
    ["SAME TIME", best(same, costOrder)],
    ["FASTEST REASONABLE", best(same, timeOrder)],
  ];
  const seen = new Set();
  const plans = [];
  for (const [category,p] of categories) {
    if (seen.has(p)) continue;
    seen.add(p);
    plans.push({...p,category,extra_miles_vs_fastest:round(Math.max(0,p.total_miles-base),1)});
  }
  return plans;
}
function lowMargin(plan) {
  let from = plan.starting_soc;
  const visits = [...plan.stops, ...plan.waypoints].sort(
    (a,b) => Date.parse(a.arrival_time) - Date.parse(b.arrival_time));
  for (const visit of [...visits, plan]) {
    if (visit.arrival_soc - 0.12 * (from - visit.arrival_soc) < 5) return true;
    if (visit.station_id) from = visit.departure_soc;
  }
  return false;
}

const smoothStops = plan => plan.stops.every(s =>
  s.charging_minutes >= 5 && s.departure_soc <= 95);

function smootherChoice(current, candidates, base, cfg) {
  const eligible = candidates.filter(p =>
    p.departure_time === current.departure_time && smoothStops(p) &&
    !lowMargin(p) && p.charging_cost <= current.charging_cost + 3 + 1e-6);
  return selectPlans(eligible, base, cfg)[0];
}

// Rank each departure independently. The chart and the initial selection
// must use the same plan, including the driver's reserve preference.
function departurePlans(inputs, departure) {
  const {cfg, graph} = inputs;
  const candidates = search(inputs, departure);
  const ranked = selectPlans(candidates, graph.base_distance_miles, cfg);
  if (!ranked.length || inputs.replay) return ranked;
  const first = ranked[0];
  const needsMargin = lowMargin(first);
  const higher = {...cfg, min_charger_soc: Math.max(16, cfg.min_charger_soc),
    destination_soc: Math.max(16, cfg.destination_soc)};
  // A 16% arrival leaves at least 5.92% even after a full 84-point leg
  // at 12% higher consumption. If infeasible, try other existing plans.
  let alternative, safer = [];
  if (!cfg.quick_only && (needsMargin || Math.min(first.arrival_soc,
      ...first.stops.map(s => s.arrival_soc), ...first.waypoints.map(w => w.arrival_soc)) < 16)) {
    safer = search({...inputs, cfg:higher}, departure);
    if (safer.length) {
      alternative = {...selectPlans(safer, graph.base_distance_miles, higher)[0],
        category:"MORE MARGIN", reserve_floor:16};
    }
  }
  if (needsMargin && !alternative) {
    const safe = candidates.filter(p => !lowMargin(p));
    if (safe.length) alternative = {...selectPlans(safe,graph.base_distance_miles,cfg)[0],
      category:"MORE MARGIN"};
  }
  if (alternative) {
    if (needsMargin && cfg.prefer_margin !== false) ranked.unshift(alternative);
    else ranked.push(alternative);
  }
  const current = ranked[0];
  if (!smoothStops(current) && !cfg.quick_only) {
    // Search with hard limits before truncation. Price-only pruning can
    // otherwise lose every moderate target behind several 100% routes.
    const constrained = limits => {
      const capped = {...limits, absolute_max_charge_soc: Math.min(95, limits.absolute_max_charge_soc)};
      return explore({...inputs, cfg:capped}, departure, undefined, true, true);
    };
    const guarded = [...safer, ...constrained(higher)].map(p=>({...p,reserve_floor:16}));
    const pool = [...guarded, ...candidates];
    if (!pool.some(p => smoothStops(p) && !lowMargin(p) && p.charging_cost <= current.charging_cost + 3))
      pool.push(...constrained(cfg));
    const choice = smootherChoice(current, pool, graph.base_distance_miles, cfg);
    if (choice) {
      const duplicate = ranked.findIndex(p => p.departure_time === choice.departure_time &&
        p.charging_cost === choice.charging_cost && p.total_minutes === choice.total_minutes &&
        JSON.stringify(p.stops) === JSON.stringify(choice.stops));
      if (duplicate >= 0) ranked.splice(duplicate, 1);
      if (current.charging_cost < choice.charging_cost) current.category = "LOWER COST";
      ranked.unshift({...choice, category:"SMOOTHER"});
    }
  }
  return ranked;
}

function optimize(inputs, progress) {
  const groups = [];
  inputs.departures.forEach((departure, i) => {
    const ranked = departurePlans(inputs, departure);
    if (ranked.length) groups.push(ranked);
    progress(i + 1);
  });
  if (!groups.length) return {plans:[],departure_options:[]};
  const options = groups.map(group => group[0]);
  const guarded = options.filter(p => !lowMargin(p));
  const eligible = inputs.cfg.prefer_margin !== false && guarded.length ? guarded : options;
  const base = inputs.graph.base_distance_miles;
  const winner = selectPlans(eligible, base, inputs.cfg)[0].departure_time;
  const plans = groups.find(group => group[0].departure_time === winner).slice();
  const cheapest = selectPlans(groups.flat(), base, inputs.cfg).find(p => p.category === "CHEAPEST");
  if (cheapest && cheapest.departure_time !== winner) {
    for (const p of plans) if (p.category === "CHEAPEST") p.category = "SAME TIME";
    plans.push(cheapest);
  }
  // Separate the objects so attaching geometry to a card cannot mutate a bar.
  const stop_alternatives = groups.flatMap(group =>
    group[0].category === "SMOOTHER" && group[1]?.category === "LOWER COST" ? [{...group[1]}] : []);
  return {plans, departure_options:options.map(p => ({...p})), stop_alternatives};
}
// Reconstruct arrival/departure events in visit order. Repeated sites on
// return trips are identified by both station ID and route leg.
function explain({ graph, energy, cfg }, plan) {
  const { nodes, distances_miles: D, durations_minutes: T } = graph;
  const visits = [...plan.stops, ...plan.waypoints].sort(
    (a, b) => Date.parse(a.arrival_time) - Date.parse(b.arrival_time),
  );
  const events = [
    {
      i: 0,
      depart: Date.parse(plan.departure_time),
      soc: plan.starting_soc ?? cfg.starting_soc,
    },
  ];
  let leg = 0;
  for (const visit of visits) {
    if (visit.station_id) {
      const i = nodes.findIndex(
        (n) =>
          n.kind === "charger" && n.id === visit.station_id && n.leg === leg,
      );
      if (i < 0) throw Error("Unknown station");
      events.push({
        i,
        depart: Date.parse(visit.arrival_time) + (visit.charging_minutes + (visit.setup_minutes || 0)) * 60000,
        soc: visit.departure_soc,
        stop: visit,
      });
    } else {
      const i = nodes.findIndex(
        (n) => n.kind === "waypoint" && n.waypoint_index === visit.index,
      );
      if (i < 0) throw Error("Unknown stop");
      events.push({
        i,
        depart: Date.parse(visit.departure_time),
        soc: visit.arrival_soc,
      });
      leg = visit.index + 1;
    }
  }
  events.push({ i: nodes.length - 1 });
  let last = 0,
    miles = 0;
  events.forEach((e, k) => {
    if (k) miles += D[events[k - 1].i][e.i] || 0;
    e.miles = miles;
    if (e.stop) last = k;
    e.last = last;
  });
  const ref = [...plan.stops].sort(
    (a, b) =>
      a.price_per_kwh - b.price_per_kwh || b.kwh_purchased - a.kwh_purchased,
  )[0];
  const output = Object.create(null);
  nodes.forEach((node, i) => {
    if (node.kind !== "charger") return;
    const id = node.id;
    if (output[id] && output[id].verdict !== "off_path") return;
    const e = (output[id] = { station_id: id, verdict: "off_path" });
    const used = events.findIndex((v) => v.stop?.station_id === id);
    const segment =
      used > 0
        ? used - 1
        : events.findIndex((event, k) => {
            if (!events[k + 1]) return false;
            const a = nodes[event.i],
              b = nodes[events[k + 1].i];
            return (
              a.leg + Number(a.kind === "waypoint") === node.leg &&
              a.progress - 1e-9 <= node.progress &&
              b.progress + 1e-9 >= node.progress
            );
          });
    if (segment < 0) return;
    const start = events[segment],
      end = events[segment + 1],
      previous = events[start.last];
    const distance = used > 0 ? end.miles - start.miles : D[start.i][i];
    if (distance == null) return;
    e.last_charge_name = previous.stop?.station_name || "Start";
    e.trip_miles = round(start.miles + distance, 1);
    e.miles_from_last_charge = round(
      start.miles - previous.miles + distance,
      1,
    );
    if (used > 0) {
      e.verdict = "used";
      return;
    }
    const incoming = T[start.i][i],
      outgoing = T[i][end.i],
      direct = T[start.i][end.i];
    if (incoming == null) return;
    const consumption =
      ((distance * energy.highway_wh_per_mile) /
        1000 /
        energy.battery_usable_kwh) *
      100;
    const instead =
      start.stop &&
      start.stop.arrival_soc - consumption >= cfg.min_charger_soc - 0.5;
    const time =
      (instead ? Date.parse(start.stop.arrival_time) : start.depart) +
      incoming * 60000;
    const soc = (instead ? start.stop.arrival_soc : start.soc) - consumption;
    const detour =
      outgoing == null || direct == null
        ? null
        : Math.max(0, incoming + outgoing - direct);
    const price = bandAt(node, time)?.price_per_kwh;
    Object.assign(e, {
      pass_time: iso(time),
      pass_soc: round(soc, 1),
      price_at_pass: price ?? null,
      detour_minutes: detour == null ? null : round(detour, 1),
      ref_station_name: ref?.station_name ?? null,
      ref_price: ref?.price_per_kwh ?? null,
    });
    if (soc < cfg.min_charger_soc - 0.5) e.verdict = "out_of_range";
    else if (!ref) e.verdict = "not_needed";
    else if (soc >= 50) e.verdict = "too_early";
    else if (price != null && price > ref.price_per_kwh + 0.005) {
      e.verdict = "pricier";
      if (node.pricing.kind === "time_of_use") {
        for (let step = 1; step <= 720; step++) {
          const when = (Math.floor(time / 60000) + step) * 60000;
          const next = bandAt(node, when)?.price_per_kwh;
          if (next != null && next < price - 0.005) {
            e.cheaper_at = iso(when);
            e.cheaper_price = next;
            break;
          }
        }
      }
    } else e.verdict = detour != null && detour >= 5 ? "detour" : "no_saving";
  });
  return output;
}

if (typeof module !== "undefined")
  module.exports = { smootherChoice, smoothStops, lowMargin, selectPlans, search, optimize, session, bandAt, explain };
else
  self.onmessage = ({ data }) => {
    const { inputs, required, departure } = data;
    const result = data.explanation
      ? { chargers: explain(inputs, data.explanation) }
      : required
        ? { plans: search(inputs, departure, required) }
        : optimize(inputs, (completed) => postMessage({ completed }));
    postMessage({ result });
  };

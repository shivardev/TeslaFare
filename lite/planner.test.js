import { test } from "node:test";
import assert from "node:assert/strict";
import { charge, plan, rateAt } from "./src/planner.js";
const car = {
  battery_usable_kwh: 60,
  highway_wh_per_mile: 300,
  charging_curve_kw: [[0, 100, 100]],
};
const settings = {
  car,
  start: 100,
  reserve: 10,
  finish: 10,
  baseMinutes: 280,
  maxExtra: 120,
  fallback: 0.4,
  overrides: { A: 0.2, B: 0.48, C: 0.21 },
};
function solve(
  d,
  options = {},
  nodes = [
    {},
    ...["A", "B", "C"].slice(0, d.length - 2).map((id) => ({ id })),
    {},
  ],
  time = 0,
) {
  const convert = (k) =>
    d.map((row) => row.map((n) => (n === null ? null : n * k)));
  return plan(
    nodes,
    { distances: convert(1609.344), durations: convert(60) },
    { ...settings, ...options },
    time,
  );
}
test("cheaper detour matches Python optimizer fixture", () => {
  const p = solve([
    [0, 110, 100, 210],
    [110, 0, 90, 100],
    [100, 90, 0, 100],
    [210, 100, 100, 0],
  ]);
  assert.deepEqual(
    p.stops.map((v) => v.id),
    ["A"],
  );
  assert.ok(Math.abs(p.cost - 1.8) < 1e-6);
});
test("buy extra at A to skip expensive B", () => {
  const p = solve([
    [0, 100, 150, 200, 280],
    [100, 0, 50, 100, 200],
    [150, 50, 0, 50, 130],
    [200, 100, 50, 0, 80],
    [280, 200, 130, 80, 0],
  ]);
  assert.deepEqual(
    p.stops.map((v) => v.id),
    ["A", "C"],
  );
  assert.ok(p.stops[0].target >= 60);
});
const d = [
  [0, 100, 200],
  [100, 0, 100],
  [200, 100, 0],
];
test("unreachable, disconnected, excluded or over detour limit", () => {
  assert.equal(solve(d, { start: 20 }), undefined);
  assert.equal(solve(d, { excluded: ["A"] }), undefined);
  assert.equal(solve(d, { baseMinutes: 100, maxExtra: 5 }), undefined);
  assert.equal(
    solve([
      [0, null],
      [null, 0],
    ]),
    undefined,
  );
});
test("charger time and local weekday, overnight rate", () => {
  const pricing = {
    bands: [
      { start_minute: 1200, end_minute: 480, days: [3], price_per_kwh: 0.2 },
      { start_minute: 0, end_minute: 0, price_per_kwh: 0.5 },
    ],
  };
  const zone = "America/New_York";
  const midnight = Date.parse("2026-01-01T02:00Z");
  assert.equal(rateAt(pricing, midnight, zone).price_per_kwh, 0.2);
  const run = (t) =>
    solve(d, { overrides: {} }, [{}, { id: "A", pricing, zone }, {}], t);
  assert.ok(run(midnight).cost < run(midnight + 12 * 3600000).cost);
});
test("minute tiers honor station power", () => {
  const result = charge(car, 0, 50, { minute_rates: [0.1, 0.3, 0.4, 0.5] }, 50);
  assert.equal(result.minutes, 36);
  assert.equal(result.cost, 3.6);
});
test("mandatory stop dwell and no charging", () => {
  const p = solve(
    [
      [0, 20, 30],
      [20, 0, 20],
      [30, 20, 0],
    ],
    {},
    [{}, { dwell: 45 }, {}],
  );
  assert.equal(p.minutes, 85);
  assert.equal(p.cost, 0);
  assert.equal(p.soc, 80);
});

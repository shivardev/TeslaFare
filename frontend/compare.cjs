// Feed this script the JSON emitted by python -m frontend.reference.
const assert = require("node:assert/strict");
const { search, optimize, explain } = require("../app/static/optimizer.js");
const { inputs, expected } = JSON.parse(require("node:fs").readFileSync(0));
function normalized(o) {
  return JSON.parse(
    JSON.stringify(o, (k, v) => {
      if (k === "indices" || v === null) return undefined;
      if (k.endsWith("_time") || k === "cheaper_at") return Date.parse(v);
      return v;
    }),
  );
}
function equal(a, b, label) {
  try {
    assert.deepEqual(normalized(a), normalized(b));
  } catch (err) {
    console.error(label, err.message.slice(0, 700));
    process.exitCode = 1;
  }
}
const { plans } = optimize(inputs, () => {});
equal(plans, expected.chosen, "plans");
inputs.departures.forEach((d, i) =>
  equal(search(inputs, d), expected.by_time[i], d),
);
for (const [id, options] of Object.entries(expected.checks)) {
  equal(search(inputs, inputs.departures[0], id), options, "What if " + id);
}
plans.forEach((p, i) =>
  equal(explain(inputs, p), expected.explanations[i], "Explanation " + i),
);
if (!process.exitCode)
  console.log(
    inputs.departures.length,
    "departures,",
    plans.length,
    "ranked plans with explanations and",
    Object.keys(expected.checks).length,
    "what-if searches matched",
  );

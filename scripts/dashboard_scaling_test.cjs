// Run with: node scripts/dashboard_scaling_test.cjs
const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");
const src = fs.readFileSync(
  path.join(__dirname, "../internal/webui/assets/app.js"),
  "utf8",
);
const a = src.indexOf("// SCALING-BEGIN");
const b = src.indexOf("// SCALING-END");
assert.ok(a >= 0 && b > a);
const scalingUpdate = new Function(
  src.slice(a, b) + "\nreturn scalingUpdate;",
)();
const node = (id, model, active, capacity, queued, state = "ready") => ({
  id,
  model,
  active,
  capacity,
  queued,
  state,
});
const HINT =
  "Anfragen warten – ein weiterer Server für m würde die Wartezeit senken.";
let st = {};
let r;
// queued is per model: max across nodes, never the sum
r = scalingUpdate(st, [node("a", "m", 1, 4, 5), node("b", "m", 1, 4, 5)]);
assert.equal(r.rows[0].queued, 5);
assert.equal(r.rows[0].util, 0.25);
assert.equal(r.rows[0].hint, "");
r = scalingUpdate(r.streaks, [node("a", "m", 1, 4, 5), node("b", "m", 1, 4, 3)]);
assert.equal(r.rows[0].hint, "");
r = scalingUpdate(r.streaks, [node("a", "m", 1, 4, 5), node("b", "m", 1, 4, 5)]);
assert.equal(r.rows[0].hint, HINT);
// streak resets when the queue drains
r = scalingUpdate(r.streaks, [node("a", "m", 0, 4, 0)]);
assert.equal(r.rows[0].hint, "");
// utilization streak at >= 0.8
st = {};
for (let i = 0; i < 3; i++) {
  r = scalingUpdate(st, [node("a", "m", 4, 5, 0)]);
  st = r.streaks;
}
assert.equal(r.rows[0].hint, HINT);
// 0.79 never triggers
st = {};
for (let i = 0; i < 5; i++) {
  r = scalingUpdate(st, [node("a", "m", 79, 100, 0)]);
  st = r.streaks;
}
assert.equal(r.rows[0].hint, "");
// nodes exist but none ready
r = scalingUpdate({}, [node("a", "w", 0, 1, 0, "unavailable")]);
assert.equal(r.rows[0].hint, "Kein Server für w bereit.");
console.log("scaling ok");

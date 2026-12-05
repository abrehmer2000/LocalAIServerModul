// Run with: node scripts/dashboard_scaling_test.cjs
const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");
const src = fs.readFileSync(
  path.join(__dirname, "../internal/webui/assets/ui/scaling.js"),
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

// Claude Code readiness + planned context
{
  const s2 = fs.readFileSync(path.join(__dirname, "../internal/webui/assets/ui/scaling.js"), "utf8");
  const a2 = s2.indexOf("// SCALING-BEGIN"), b2 = s2.indexOf("// SCALING-END");
  const f = new Function(s2.slice(a2, b2) + "\nreturn {claudeCodeReadiness, plannedCtx, versionSkew};")();
  const n = (model, state, ctx) => ({ model, state, ctx_per_slot: ctx });
  const m = f.claudeCodeReadiness([
    n("a", "ready", 32768), n("b", "ready", 16384), n("b", "down", 65536), n("c", "ready", 0),
  ]);
  assert.equal(m.get("a"), true);
  assert.equal(m.get("b"), false);
  assert.equal(m.get("c"), false);
  assert.equal(f.plannedCtx(undefined), 0);
  assert.equal(f.plannedCtx({ ctx_per_slot: 0 }), 0);
  assert.equal(f.plannedCtx({ ctx_per_slot: 8192 }), 8192);
  assert.equal(f.versionSkew("1.2.0", "1.2.0"), "");
  assert.equal(f.versionSkew("", "1.3.0"), "Agent-Version unbekannt (älter) – bitte aktualisieren");
  assert.equal(f.versionSkew(undefined, "1.3.0"), "Agent-Version unbekannt (älter) – bitte aktualisieren");
  assert.equal(f.versionSkew("", ""), "");
  assert.equal(f.versionSkew("", "dev"), "");
  assert.equal(f.versionSkew("dev", "1.3.0"), "");
  assert.equal(f.versionSkew("1.2.0", "dev"), "");
  assert.equal(f.versionSkew("1.2.0", "1.3.0"), "Agent-Version 1.2.0 ≠ Zentrale 1.3.0 – bitte aktualisieren");
}

{
  const u = fs.readFileSync(path.join(__dirname, "../internal/webui/assets/ui/update.js"), "utf8");
  const a = u.indexOf("// UPDATE-BEGIN"), b = u.indexOf("// UPDATE-END");
  const f = new Function(u.slice(a, b) + "\nreturn {updateSettingBody, manifestAgeNotes};")();
  const st = { enabled: true, url: "https://example.org/m.json", proxy: "http://p:3128" };
  assert.deepEqual(f.updateSettingBody(st, { enabled: false }), { enabled: false, url: st.url, proxy: st.proxy });
  assert.deepEqual(f.updateSettingBody({ enabled: true }, { proxy: "x" }), { enabled: true, url: "", proxy: "x" });
  assert.deepEqual(f.manifestAgeNotes({ latest: { published: "2026-01-01" } }), ["Stand der Versionsinformation: 2026-01-01"]);
  assert.deepEqual(f.manifestAgeNotes({ latest: { published: "2026-01-01" }, stale: true }), [
    "Stand der Versionsinformation: 2026-01-01",
    "Versionsinformation veraltet – Update-Quelle prüfen",
  ]);
  assert.deepEqual(f.manifestAgeNotes({}), []);
}

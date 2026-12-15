// Run with: node scripts/dashboard_servers_test.cjs
// Pure server model of ui/nodes.js (merge, status pill, warnings, facts) with the helpers it needs from ui/scaling.js.
const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");
const dir = path.join(__dirname, "../internal/webui/assets/ui");
const cut = (file, name) => {
  const src = fs.readFileSync(path.join(dir, file), "utf8");
  const a = src.indexOf(`// ${name}-BEGIN`);
  const b = src.indexOf(`// ${name}-END`);
  assert.ok(a >= 0 && b > a, name);
  return src.slice(a, b);
};
const api = new Function(
  cut("scaling.js", "SCALING") + cut("nodes.js", "SERVERS") +
    "\nreturn { serverRows, serverPill, hardwareShort, tempoLabel, nextServerName, statusSentence, serverWarnings, serverFacts, primaryAction };",
)();

const report = (o) => ({ os: "linux", arch: "amd64", cpus: 16, state: "running", agent_version: "1.4.0", ...o });
const device = (id, o = {}) => ({ id, model: "m", connection: "outbound", revoked: false, report: report({}), ...o });
const node = (id, state, o = {}) => ({ id, model: "m", state, active: 0, capacity: 2, ...o });
const rowOf = (d, n) => api.serverRows({ nodes: n ? [n] : [] }, { devices: [d] })[0];
const pill = (d, n) => api.serverPill(rowOf(d, n));

// merge: slots join their machine, static nodes stay, order is by name and numeric-aware
const rows = api.serverRows(
  { nodes: [node("b-10", "ready"), node("b-2", "ready"), node("b-2-s2", "ready"), node("static-1", "configured")] },
  { devices: [device("b-10"), device("b-2"), device("b-2-s2", { device_id: "b-2", slot: 2 })] },
);
assert.deepEqual(rows.map((r) => r.id), ["b-2", "b-10", "static-1"]);
assert.equal(rows[0].slots.length, 1);
assert.equal(rows[2].device, null);
assert.equal(api.serverRows(null, null).length, 0);

// status vocabulary
assert.deepEqual(pill(device("a", { revoked: true })), { tone: "neutral", label: "Gesperrt", key: "revoked" });
assert.equal(pill(device("a", { report: report({ state: "error", error: "disk_full" }) })).label, "Fehler");
assert.equal(pill(device("a", { report: report({ state: "downloading", downloaded: 7.4e9, total: 17.6e9 }) })).label, "Lädt 42 %");
assert.equal(pill(device("a", { report: report({ state: "verifying" }) })).label, "Prüft");
assert.equal(pill(device("a", { report: report({ state: "starting" }) })).label, "Startet");
assert.equal(pill(device("a", { report: report({ state: "standby" }) }), node("a", "ready")).label, "Bereitschaft");
assert.equal(pill(device("a", { report: report({ gpu_layers: 31, total_layers: 31 }) }), node("a", "ready")).label, "Bereit");
assert.equal(pill(device("a", { report: report({ gpu_layers: 0, total_layers: 31 }) }), node("a", "ready")).label, "Läuft auf CPU");
assert.equal(pill(device("a", { report: report({ state: "stopped" }) }), node("a", "unavailable")).label, "Gestoppt");
assert.equal(pill(device("a", { report: {} }), node("a", "unavailable")).label, "Wartet auf Agent");
assert.equal(pill(device("a", { connection: "direct", report: {} }), node("a", "unavailable")).label, "Nicht erreichbar");
assert.equal(pill(device("a", { connection: "direct", report: {} }), node("a", "ready")).label, "Bereit");

// primary action follows the state; direct servers get none
const action = (d, n) => api.primaryAction(rowOf(d, n));
assert.equal(action(device("a"), node("a", "ready")), "test");
assert.equal(action(device("a", { report: report({ state: "stopped" }) })), "start");
assert.equal(action(device("a", { report: report({ state: "error", error: "x" }) })), "restart");
assert.equal(action(device("a", { report: report({ state: "error", error: "disk_full" }) })), "settings");
assert.equal(action(device("a", { report: report({ state: "downloading", total: 10, downloaded: 1 }) })), "");
assert.equal(action(device("a", { report: {} }), node("a", "unavailable")), "waiting");
assert.equal(action(device("a", { connection: "direct", report: {} }), node("a", "ready")), "");

// short hardware, tempo, names
assert.equal(api.hardwareShort(report({ gpu: "NVIDIA GeForce RTX 4090", vram_bytes: 24e9 })), "RTX 4090 · 24 GB");
assert.equal(api.hardwareShort(report({ cpus: 16 })), "CPU · 16 Threads");
assert.equal(api.hardwareShort({}), "–");
assert.equal(api.tempoLabel(48.3), "48 Token/s");
assert.equal(api.tempoLabel(7.9), "7,9 Token/s");
assert.equal(api.tempoLabel(0), "–");
assert.equal(api.nextServerName("buero-gpu-01", ["buero-gpu-01", "buero-gpu-02"]), "buero-gpu-03");
assert.equal(api.nextServerName("labor", []), "labor-2");

// warnings and sentence
const deps = { modelErrors: { disk_full: "Platte voll." }, central: "1.4.0", fit: () => "zu klein" };
const warn = (d) => api.serverWarnings(rowOf(d), deps);
assert.deepEqual(warn(device("a", { report: report({ error: "disk_full" }) })).map((w) => [w.tone, w.text]), [["err", "Platte voll."], ["warn", "zu klein"]]);
assert.ok(warn(device("a", { report: report({ gpu: "x", gpu_layers: 0, total_layers: 9 }) })).some((w) => w.text.includes("läuft auf der CPU")));
assert.ok(warn(device("a", { report: report({ agent_version: "1.3.0" }) })).some((w) => w.text.includes("1.3.0")));
assert.equal(api.serverWarnings(rowOf(device("a", { report: {} })), deps).length, 0);
assert.match(api.statusSentence(rowOf(device("a"), node("a", "ready", { active: 1 }))), /1 von 2 Plätzen/);
assert.match(api.statusSentence(rowOf(device("a", { revoked: true }))), /gesperrt/);

// facts: a dash instead of nothing, layers on their own row
const facts = Object.fromEntries(api.serverFacts(rowOf(device("a", { report: report({ total_layers: 31, gpu_layers: 31, backend: "cuda" }) }), node("a", "ready"))));
assert.equal(facts["Backend"], "NVIDIA CUDA");
assert.equal(facts["GPU-Schichten"], "31 von 31");
assert.equal(facts["GPU"], "Keine erkannt");
console.log("dashboard_servers_test: ok");

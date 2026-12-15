// Run with: node scripts/dashboard_overview_test.cjs
// Pure parts of ui/overview.js (attention list, sidebar badge), ui/shell.js (tab title) and the error routing helpers.
"use strict";
const fs = require("fs");
const path = require("path");
const assert = require("assert");
const dir = path.join(__dirname, "../internal/webui/assets/ui");
const cut = (file, name) => {
  const src = fs.readFileSync(path.join(dir, file), "utf8");
  const a = src.indexOf(`// ${name}-BEGIN`);
  const b = src.indexOf(`// ${name}-END`);
  assert.ok(a >= 0 && b > a, name);
  return src.slice(a, b);
};
const api = new Function(
  cut("scaling.js", "SCALING") + cut("overview.js", "OVERVIEW") + cut("shell.js", "SHELL") +
    "\nreturn { attentionItems, serverBadge, versionSkew, needsSettings, errorTab, pageTitle };",
)();

const dev = (id, report) => ({ id, revoked: false, report });
const run = (devices, nodes = []) =>
  api.attentionItems({ status: { nodes }, admin: { devices, central_version: "1.5.0" }, skew: api.versionSkew, errorTexts: {} });

// 1. Version skew only once the agent has reported; a waiting server keeps only its waiting item.
let items = run([dev("lager-05", {})]);
assert.deepEqual(items.map((i) => i.text), ["lager-05 wartet auf den Agenten."]);
items = run([dev("a", { os: "linux", state: "running" })]);
assert.ok(items.some((i) => i.text.includes("Agent-Version unbekannt")));
items = run([dev("b", { agent_version: "1.4.0", state: "running" })]);
assert.ok(items.some((i) => i.text.includes("1.4.0 ≠ Zentrale 1.5.0")));

// 2. Badge: red only with an error, amber with warnings only, count = server-related items.
assert.deepEqual(api.serverBadge([]), { count: 0, tone: "" });
const sv = (sev) => ({ sev, scope: "server" });
assert.deepEqual(api.serverBadge([sv("warn"), sv("warn"), { sev: "error", scope: "network" }]), { count: 2, tone: "warn" });
assert.deepEqual(api.serverBadge([sv("warn"), sv("error")]), { count: 2, tone: "err" });

// 4. Errors that need a settings change lead to the Erweitert details; transient ones do not.
for (const code of ["engine_out_of_memory", "insufficient_memory_slot", "engine_too_old", "disk_full", "local_copy_disk_full", "hash_mismatch", "external_engine_running", "engine_missing", "hub_models_disabled"]) {
  assert.ok(api.needsSettings(code), code);
  assert.equal(api.errorTab(code), "betrieb/erweitert");
}
for (const code of ["download_failed", "download_stalled", "engine_failed", "model_load_failed", "", undefined]) {
  assert.ok(!api.needsSettings(code), String(code));
  assert.equal(api.errorTab(code), "betrieb");
}
items = run([dev("c", { os: "linux", agent_version: "1.5.0", state: "error", error: "disk_full" })]);
assert.equal(items[0].href, "/server/c/betrieb/erweitert");
assert.equal(items[0].action, "Einstellungen anpassen");
items = run([dev("d", { os: "linux", agent_version: "1.5.0", state: "error", error: "download_failed" })]);
assert.equal(items[0].href, "/server/d/betrieb");

// 7. Tab title.
assert.equal(api.pageTitle({ title: "Übersicht" }), "Übersicht · KI-Basis");
assert.equal(api.pageTitle({ title: "Übersicht", count: 3 }), "(3) Übersicht · KI-Basis");
assert.equal(api.pageTitle({ title: "Übersicht", count: 3, down: true }), "Gateway nicht erreichbar · KI-Basis");
console.log("overview ok");

// Run with: node scripts/dashboard_router_test.cjs
"use strict";
const fs = require("fs");
const path = require("path");
const assert = require("assert");
const src = fs.readFileSync(path.join(__dirname, "../internal/webui/assets/ui/router.js"), "utf8");
const body = src.slice(src.indexOf("// ROUTER-BEGIN"), src.indexOf("// ROUTER-END"));
const parseRoute = new Function(body + "\nreturn parseRoute;")();
assert.equal(parseRoute("").path, "/uebersicht");
assert.equal(parseRoute("#/nonsense").view, "uebersicht");
assert.equal(parseRoute("#/server").view, "server");
assert.equal(parseRoute("#/server/neu").view, "server-neu");
let r = parseRoute("#/server/cpu-01/betrieb");
assert.deepEqual([r.view, r.id, r.tab, r.nav], ["server-detail", "cpu-01", "betrieb", "server"]);
r = parseRoute("#/server/cpu-01/betrieb/erweitert");
assert.deepEqual([r.tab, r.section, r.path], ["betrieb", "erweitert", "/server/cpu-01/betrieb/erweitert"]);
assert.equal(parseRoute("#/server/cpu-01/modelle/erweitert").path, "/server/cpu-01/modelle");
assert.equal(parseRoute("#/server/cpu-01").path, "/server/cpu-01/ueberblick");
assert.equal(parseRoute("#/server/cpu-01/x").tab, "ueberblick");
assert.equal(parseRoute("#/zugang").path, "/zugang/schluessel");
assert.equal(parseRoute("#/zugang/testen").tab, "testen");
assert.equal(parseRoute("#/netzwerk").view, "netzwerk");
// Without admin rights only overview and the non-key access tabs remain.
assert.equal(parseRoute("#/system", true).view, "uebersicht");
assert.equal(parseRoute("#/zugang", true).path, "/zugang/anwendungen");
assert.equal(parseRoute("#/zugang/schluessel", true).path, "/zugang/anwendungen");
console.log("router ok");

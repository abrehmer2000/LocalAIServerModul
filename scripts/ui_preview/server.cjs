#!/usr/bin/env node
"use strict";
// Mock-Gateway für die Dashboard-Vorschau: liefert internal/webui/assets wie webui.go und simuliert alle API-Aufrufe.
// Aufruf: node scripts/ui_preview/server.cjs [--port 4173] [--scenario busy|empty|unreachable]
const http = require("http");
const fs = require("fs");
const path = require("path");

const ASSETS = path.join(__dirname, "..", "..", "internal", "webui", "assets");
const argv = process.argv.slice(2);
const flag = (name, def) => {
  const i = argv.indexOf("--" + name);
  return i >= 0 && argv[i + 1] ? argv[i + 1] : def;
};
const PORT = Number(flag("port", process.env.PORT || 4173));
const SCENARIO = flag("scenario", process.env.SCENARIO || "busy");

const CSP =
  "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; " +
  "img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";
const GIB = 1073741824;
const DAY = 864e5;
const CENTRAL = "1.4.0";

// ---------- Katalog (Spiegel von internal/catalog builtin) ----------
const std = (name, alias, repo, ram, ctx, vram) => ({
  name, alias, class: vram ? "gross" : "standard", repository: repo, filename: "", quantization: "QAT Q4_0 · GGUF",
  source: "https://huggingface.co/" + repo, license: "Apache-2.0", min_ram_bytes: ram * GIB,
  ...(vram ? { min_vram_bytes: vram * GIB } : {}), recommended_ctx_per_slot: ctx,
});
const CATALOG = [
  { ...std("Gemma 4 26B A4B", "gemma-4-26b-a4b", "google/gemma-4-26B-A4B-it-qat-q4_0-gguf", 19, 32768), filename: "gemma-4-26B_q4_0-it.gguf" },
  std("Gemma 4 E2B", "gemma-4-e2b", "google/gemma-4-E2B-it-qat-q4_0-gguf", 8, 16384),
  std("Gemma 4 E4B", "gemma-4-e4b", "google/gemma-4-E4B-it-qat-q4_0-gguf", 10, 16384),
  std("Gemma 4 12B", "gemma-4-12b", "google/gemma-4-12B-it-qat-q4_0-gguf", 12, 32768),
  std("Gemma 4 31B", "gemma-4-31b", "google/gemma-4-31B-it-qat-q4_0-gguf", 22, 32768, 20),
  { name: "Eigene GGUF-Datei", alias: "local-gguf", class: "standard", repository: "local", filename: "", quantization: "GGUF", source: "local", license: "Betreiber", local: true },
  { name: "Eigene Embedding-GGUF-Datei", alias: "local-embedding-gguf", class: "standard", repository: "local", filename: "", quantization: "GGUF", source: "local", license: "Betreiber", local: true, embedding: true },
];

// ---------- Szenarien ----------
const sha = (c) => c.repeat(64);
const mainReport = (o) => ({
  os: "linux", arch: "amd64", cpus: 24, state: "running", agent_version: CENTRAL, engine_version: "b7312",
  slot_grants: true, received_at: Date.now(), ...o,
});
function busy() {
  const M = "gemma-4-26b-a4b";
  const devices = [
    {
      id: "buero-gpu-01", model: M, revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 2, revoked: false,
      can_add_model: true,
      report: mainReport({
        gpu: "NVIDIA GeForce RTX 4090", vram_bytes: 24 * 1e9, free_bytes: 410 * 1e9, ram_bytes: 128 * GIB, backend: "cuda",
        slots: 2, ctx_per_slot: 32768, gpu_layers: 31, total_layers: 31, vision: true,
        ledger: { ram_used: 21.4e9, ram_free: 96e9, vram_used: 19.8e9, vram_free: 4.2e9 },
      }),
      plan: { generation: "g7", action: "start", gpu: "auto", slots: 2, ctx_per_slot: 32768, model: { alias: M, commit: "a".repeat(40) } },
    },
    {
      id: "buero-gpu-01-s2", model: "gemma-4-e4b", revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 1, revoked: false,
      device_id: "buero-gpu-01", slot: 2, can_add_model: false,
      report: mainReport({ gpu: "NVIDIA GeForce RTX 4090", vram_bytes: 24e9, slots: 1, ctx_per_slot: 16384, backend: "cuda", state: "standby", gpu_layers: 35, total_layers: 35 }),
    },
    {
      id: "buero-gpu-02", model: M, revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 2, revoked: false, can_add_model: true,
      report: mainReport({
        gpu: "NVIDIA GeForce RTX 4090", vram_bytes: 24e9, free_bytes: 380e9, ram_bytes: 64 * GIB, backend: "cuda",
        state: "downloading", downloaded: 7.4e9, total: 17.6e9,
        ledger: { ram_used: 2e9, ram_free: 60e9, vram_used: 0, vram_free: 24e9 },
      }),
      plan: { generation: "g3", action: "start", gpu: "auto", model: { alias: M, commit: "b".repeat(40) } },
    },
    {
      id: "cpu-01", model: "gemma-4-e4b", revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 1, revoked: false, can_add_model: false,
      report: mainReport({
        cpus: 16, ram_bytes: 64 * GIB, free_bytes: 220e9, backend: "cpu", slots: 1, ctx_per_slot: 16384, gpu_layers: 0, total_layers: 35,
        agent_version: "1.3.2", engine_version: "b7100",
      }),
      plan: { generation: "g2", action: "start", gpu: "auto", model: { alias: "gemma-4-e4b", commit: "c".repeat(40) } },
    },
    {
      id: "labor-03", model: M, revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 1, revoked: false, can_add_model: true,
      report: mainReport({ gpu: "NVIDIA GeForce RTX 3060", vram_bytes: 12e9, free_bytes: 90e9, ram_bytes: 32 * GIB, backend: "cuda", state: "error", error: "engine_out_of_memory", cpus: 12 }),
      plan: { generation: "g5", action: "start", gpu: "auto", model: { alias: M, commit: "d".repeat(40) } },
    },
    { id: "lager-05", model: M, revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 1, revoked: false, can_add_model: false, report: {} },
    {
      id: "altgeraet-07", model: "gemma-4-e2b", revision: "catalog-gemma4-q4_0-v1", connection: "outbound", capacity: 1, revoked: true, can_add_model: false,
      report: mainReport({ state: "stopped", cpus: 8, ram_bytes: 16 * GIB, backend: "cpu" }),
    },
  ];
  const node = (id, model, state, o) => ({ id, model, capacity: 2, active: 0, state, queued: 0, running: true, ...o });
  const nodes = [
    node("buero-gpu-01", M, "ready", { active: 1, ctx_per_slot: 32768, tokens_per_second: 48.3 }),
    node("buero-gpu-01-s2", "gemma-4-e4b", "ready", { capacity: 1, ctx_per_slot: 16384, tokens_per_second: 92.1, running: false }),
    node("buero-gpu-02", M, "unavailable", { running: false }),
    node("cpu-01", "gemma-4-e4b", "ready", { capacity: 1, ctx_per_slot: 16384, tokens_per_second: 7.9 }),
    node("labor-03", M, "unavailable", { capacity: 1, running: false, consecutive_failures: 3 }),
    node("lager-05", M, "unavailable", { capacity: 1, running: false }),
  ];
  const users = ["a.becker", "m.schneider", "k.hoffmann", "j.wagner", "svc-claude-code", "admin"];
  const types = ["chat.completed", "chat.completed", "chat.completed", "status.viewed", "admin.overview_viewed", "auth.rejected_summary", "admin.key_created", "admin.node_action", "chat.rejected"];
  const audit = Array.from({ length: 30 }, (_, i) => {
    const type = types[(i * 7) % types.length];
    const e = { type, user_id: users[(i * 5) % users.length], status: type.includes("rejected") ? 401 : 200 };
    if (type.startsWith("chat")) { e.node_id = nodes[i % 4].id; e.model = nodes[i % 4].model; e.outcome = type === "chat.rejected" ? "abgelehnt" : "ok"; e.duration_ms = 800 + i * 137; e.prompt_tokens = 180 + i * 11; e.completion_tokens = 90 + i * 17; }
    if (type === "admin.node_action") { e.actor = "admin"; e.node_id = "buero-gpu-02"; e.outcome = "start"; }
    if (type === "auth.rejected_summary") { e.count = 4; e.source_ips = "192.168.10.44"; delete e.user_id; }
    return { sequence: 3000 - i, time: new Date(Date.now() - i * 17 * 60e3).toISOString(), previous_hash: sha("0"), event: e, hash: sha("1") };
  });
  return {
    devices, nodes, models: [M, "gemma-4-e4b"], audit,
    slot_grants: [{ node_id: "buero-gpu-01-s3", device_id: "buero-gpu-01", slot: 3, model: "gemma-4-e2b", state: "failed", error: "start_failed", issued_at: Math.floor(Date.now() / 1e3) - 3600 }],
    keys: [
      { id: "cfg-main", owner: "betrieb", admin: false, source: "config", created: 0, revoked: false },
      { id: "admin-7f3a9c21", owner: "it-leitung", admin: true, source: "db", created: Math.floor(Date.now() / 1e3) - 90 * 86400, revoked: false },
      { id: "key-4be1d08a", owner: "entwicklung", admin: false, source: "db", created: Math.floor(Date.now() / 1e3) - 30 * 86400, revoked: false },
      { id: "key-91c0aa5e", owner: "praktikant-2025", admin: false, source: "db", created: Math.floor(Date.now() / 1e3) - 200 * 86400, revoked: true },
    ],
    network: {
      mode: "managed", exposed: true, port: 8443, hosts: ["ki.muster-gmbh.local", "192.168.10.20"], suggestions: ["ki.muster-gmbh.local", "192.168.10.20", "10.8.0.4"],
      urls: ["https://ki.muster-gmbh.local:8443", "https://192.168.10.20:8443"],
      ca_pem: "-----BEGIN CERTIFICATE-----\nMIIBmockpreviewonlyAAAA\n-----END CERTIFICATE-----\n", ca_expires_at: new Date(Date.now() + 200 * DAY).toISOString(),
    },
    ollama: { enabled: false, port: 11434, cidrs: [], key_id: "", key_active: false, running: false, keys: [{ id: "cfg-main", owner: "betrieb" }, { id: "key-4be1d08a", owner: "entwicklung" }] },
    update: {
      configured: true, enabled: true, url: "", proxy: "", current: CENTRAL, available: true, stale: false, checked_at: Math.floor(Date.now() / 1e3) - 1800,
      latest: {
        version: "1.5.0", published: new Date(Date.now() - 4 * DAY).toISOString().slice(0, 10), notes_url: "https://example.com/ki-basis/releases/1.5.0",
        assets: {
          "windows-msi": { url: "https://example.com/ki-basis-1.5.0.msi", sha256: sha("a") },
          "macos-pkg": { url: "https://example.com/ki-basis-1.5.0.pkg", sha256: sha("b") },
          "linux-amd64-deb": { url: "https://example.com/ki-basis_1.5.0_amd64.deb", sha256: sha("c") },
        },
      },
    },
  };
}
function empty() {
  const b = busy();
  return {
    ...b, devices: [], nodes: [], models: [], slot_grants: [], audit: b.audit.slice(0, 2),
    keys: [{ id: "admin-first01", owner: "installation", admin: true, source: "db", created: Math.floor(Date.now() / 1e3) - 60, revoked: false }],
    network: { ...b.network, exposed: false, hosts: [], urls: ["https://127.0.0.1:8443"], ca_expires_at: new Date(Date.now() + 3650 * DAY).toISOString() },
    ollama: { ...b.ollama, keys: [] },
    update: { ...b.update, available: false, latest: { ...b.update.latest, version: CENTRAL } },
  };
}
const data = SCENARIO === "empty" ? empty() : busy();

// ---------- HTTP ----------
function send(res, status, body, headers = {}) {
  const json = typeof body !== "string" && !Buffer.isBuffer(body);
  res.writeHead(status, { "Content-Type": json ? "application/json" : "text/plain", "Cache-Control": "no-store", ...headers });
  res.end(json ? JSON.stringify(body) : body);
}
function dashboardHeaders(res) {
  res.setHeader("Cache-Control", "no-store");
  res.setHeader("X-Content-Type-Options", "nosniff");
  res.setHeader("Referrer-Policy", "no-referrer");
  res.setHeader("Content-Security-Policy", CSP);
  res.setHeader("X-Frame-Options", "DENY");
}
const TYPES = { ".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8" };
function asset(url) {
  if (url === "/") return "index.html";
  if (url === "/app.js" || url === "/style.css") return url.slice(1);
  return /^\/ui\/[a-z0-9_-]+\.(js|css)$/.test(url) ? url.slice(1) : "";
}
function readBody(req) {
  return new Promise((resolve) => {
    let raw = "";
    req.on("data", (c) => (raw += c));
    req.on("end", () => { try { resolve(raw ? JSON.parse(raw) : {}); } catch { resolve({}); } });
  });
}
const authorized = (req) => /^Bearer kb_\S+/.test(req.headers.authorization || "");
const unauth = (res) => send(res, 401, { error: "unauthorized" });

async function api(req, res, url) {
  const p = url.pathname, m = req.method;
  if (p === "/healthz") return SCENARIO === "unreachable" ? send(res, 503, { status: "down" }) : send(res, 200, { status: "ok" });
  if (!authorized(req)) return unauth(res);
  if (p === "/v1/status") {
    return send(res, 200, { nodes: data.nodes, models: data.models });
  }
  if (p === "/v1/chat/completions" && m === "POST") return chat(req, res);
  const body = m === "GET" || m === "HEAD" ? {} : await readBody(req);
  if (p === "/admin/overview") return send(res, 200, { devices: data.devices, slot_grants: data.slot_grants, nodes: data.nodes, catalog: CATALOG, central_version: CENTRAL });
  if (p === "/admin/audit") return send(res, 200, data.audit);
  if (p === "/admin/backup") return send(res, 200, Buffer.from("PK\u0005\u0006" + "\0".repeat(18)), { "Content-Type": "application/zip" });
  if (p === "/admin/keys" && m === "GET") return send(res, 200, { keys: data.keys });
  if (p === "/admin/keys" && m === "POST") {
    if (!/^[A-Za-z0-9._:-]{1,128}$/.test(body.owner || "")) return send(res, 400, { error: "invalid_key_request" });
    const rnd = Math.random().toString(16).slice(2, 10).padEnd(8, "0");
    const id = (body.admin ? "admin-" : "key-") + rnd;
    data.keys.push({ id, owner: body.owner, admin: !!body.admin, source: "db", created: Math.floor(Date.now() / 1e3), revoked: false });
    return send(res, 201, { id, key: "kb_" + rnd + "0123456789abcdef0123456789abcdef" });
  }
  let r;
  if ((r = p.match(/^\/admin\/keys\/([^/]+)\/revoke$/)) && m === "POST") {
    const k = data.keys.find((x) => x.id === decodeURIComponent(r[1]));
    if (!k) return send(res, 404, { error: "key_not_found" });
    if (k.source === "config") return send(res, 409, { error: "key_managed_by_config" });
    k.revoked = true;
    return send(res, 200, { id: k.id, revoked: true });
  }
  if (p === "/admin/settings/network") {
    if (m === "POST") {
      Object.assign(data.network, { exposed: !!body.exposed, port: body.port || data.network.port, hosts: body.hosts || [] });
      data.network.urls = data.network.exposed ? data.network.hosts.map((h) => "https://" + h + ":" + data.network.port) : ["https://127.0.0.1:" + data.network.port];
    }
    return send(res, 200, data.network);
  }
  if (p === "/admin/settings/ollama") {
    if (m === "POST") {
      data.ollama = { ...data.ollama, enabled: !!body.enabled, cidrs: body.cidrs || [], key_id: body.key_id || "", running: !!body.enabled, key_active: !!body.key_id };
    }
    return send(res, 200, data.ollama);
  }
  if (p === "/admin/update" && m === "GET") return send(res, 200, data.update);
  if (p === "/admin/update/check") return send(res, 200, { ...data.update, checked_at: Math.floor(Date.now() / 1e3) });
  if (p === "/admin/settings/update") {
    Object.assign(data.update, { enabled: !!body.enabled, url: body.url || "", proxy: body.proxy || "" });
    return send(res, 200, data.update);
  }
  if (p === "/admin/enroll") {
    const id = body.id || "neuer-server";
    if (data.devices.some((d) => d.id === id)) return send(res, 409, { error: "node_or_revision_conflict" });
    return send(res, 200, { node_id: id, gateway: body.gateway, expires_at: new Date(Date.now() + 15 * 60e3).toISOString(), token: "enroll-preview-token", ca_pem: data.network.ca_pem });
  }
  if ((r = p.match(/^\/admin\/nodes\/([^/]+)\/(action|test|revoke|capacity)$/)) && m === "POST") {
    const id = decodeURIComponent(r[1]);
    if (r[2] === "test") return send(res, 200, { message: "Antwort in 1,2 s erhalten: „Hallo, hier ist der Testserver.“" });
    if (r[2] === "revoke") { const d = data.devices.find((x) => x.id === id); if (d) d.revoked = true; }
    return send(res, 200, { ok: true, node_id: id });
  }
  if (p === "/admin/hub/resolve") return send(res, 404, { error: "hub_not_found" });
  if (p === "/admin/hub/approve") return send(res, 400, { error: "hub_approval_required" });
  if (p.startsWith("/admin/hub/") && m === "DELETE") return send(res, 404, { error: "hub_model_not_found" });
  if ((r = p.match(/^\/admin\/models\/([^/]+)\/(deploy|status)$/))) return send(res, 200, r[2] === "status" ? { servers: [{ state: "running" }] } : { ok: true });
  if ((r = p.match(/^\/admin\/devices\/([^/]+)\/models$/)) && m === "POST") return send(res, 200, { node_id: decodeURIComponent(r[1]) + "-s3", slot: 3 });
  if ((r = p.match(/^\/admin\/slot-grants\/([^/]+)\/(retry|discard)$/)) && m === "POST") return send(res, 200, { ok: true });
  if (p.startsWith("/admin/local-agent")) return send(res, 404, { error: "local_agent_unavailable" });
  return send(res, 404, { error: "not_found", path: p });
}

function chat(req, res) {
  return readBody(req).then((body) => {
    const tokens = ["Guten", " Tag", "! ", "Ich", " bin", " das", " lokale", " Sprachmodell", " Ihrer", " Firma", " und", " laufe", " vollständig", " auf", " Ihren", " eigenen", " Servern", "."];
    const model = body.model || "gemma-4-26b-a4b";
    const id = "chatcmpl-preview";
    if (!body.stream) {
      return send(res, 200, {
        id, object: "chat.completion", created: Math.floor(Date.now() / 1e3), model,
        choices: [{ index: 0, message: { role: "assistant", content: tokens.join("") }, finish_reason: "stop" }],
        usage: { prompt_tokens: 12, completion_tokens: tokens.length, total_tokens: 12 + tokens.length },
      });
    }
    res.writeHead(200, { "Content-Type": "text/event-stream; charset=utf-8", "Cache-Control": "no-store" });
    const chunk = (delta, finish) => "data: " + JSON.stringify({ id, object: "chat.completion.chunk", model, choices: [{ index: 0, delta, finish_reason: finish || null }] }) + "\n\n";
    let i = 0;
    res.write(chunk({ role: "assistant" }));
    const timer = setInterval(() => {
      if (i < tokens.length) return void res.write(chunk({ content: tokens[i++] }));
      clearInterval(timer);
      res.write(chunk({}, "stop") + "data: [DONE]\n\n");
      res.end();
    }, 40);
    req.on("close", () => clearInterval(timer));
  });
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, "http://localhost");
  const p = url.pathname;
  if (p.startsWith("/v1/") || p.startsWith("/admin/") || p === "/healthz") {
    return api(req, res, url).catch((e) => send(res, 500, { error: String(e) }));
  }
  dashboardHeaders(res);
  if (req.method !== "GET" && req.method !== "HEAD") return send(res, 405, "method not allowed");
  if (p === "/model-profile") {
    res.setHeader("Content-Type", "application/json");
    return res.end(JSON.stringify(CATALOG[0]));
  }
  const file = p === "/agent" || p === "/agent.html" ? "agent.html" : p === "/agent.js" ? "agent.js" : asset(p);
  if (!file) return send(res, 404, "404 page not found");
  fs.readFile(path.join(ASSETS, file), (err, buf) => {
    if (err) return send(res, 404, "404 page not found");
    res.setHeader("Content-Type", TYPES[path.extname(file)]);
    res.end(req.method === "GET" ? buf : undefined);
  });
});

if (require.main === module) {
  server.listen(PORT, "127.0.0.1", () => console.log(`UI-Vorschau: http://127.0.0.1:${PORT}  (Szenario: ${SCENARIO})`));
}
module.exports = { server, SCENARIO };

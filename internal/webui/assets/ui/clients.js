"use strict";
// Owns everything inside #clients-panel.
// CLIENTS-BEGIN
const shQuote = (v) => "'" + String(v).replace(/'/g, "'\\''") + "'";
const psQuote = (v) => "'" + String(v).replace(/'/g, "''") + "'";
const cmdQuote = (v) => '"' + String(v).replace(/"/g, '""') + '"';
// A leading "~/" is not expanded inside quotes, so home-relative paths become $HOME / $env:USERPROFILE.
const isHomePath = (v) => /^~[\\/]/.test(String(v));
const dq = (v) => String(v).replace(/[\\"`$]/g, "\\$&");
const shPath = (v) => (isHomePath(v) ? '"$HOME/' + dq(String(v).slice(2)) + '"' : shQuote(v));
const psPath = (v) =>
  isHomePath(v) ? '"$env:USERPROFILE\\' + String(v).slice(2).replace(/[\\"`$]/g, "`$&").replace(/\//g, "\\") + '"' : null;
const trimBase =(u) => String(u || "").replace(/\/+$/, "");
// Identity is bound to the key, so only URL, token, model aliases and the CA file are needed.
function claudeCodeVars({ baseURL, key, model, smallModel, caPath }) {
  const small = smallModel || model;
  const vars = [
    ["ANTHROPIC_BASE_URL", trimBase(baseURL)],
    ["ANTHROPIC_AUTH_TOKEN", key],
    ["ANTHROPIC_MODEL", model],
    ["ANTHROPIC_SMALL_FAST_MODEL", small],
    ["ANTHROPIC_DEFAULT_SONNET_MODEL", model],
    ["ANTHROPIC_DEFAULT_OPUS_MODEL", model],
    ["ANTHROPIC_DEFAULT_HAIKU_MODEL", small],
  ];
  if (caPath) vars.push(["NODE_EXTRA_CA_CERTS", caPath]);
  return vars;
}
// Returns {settings, shell, powershell}: settings.json env block, bash/zsh exports, PowerShell.
function claudeCodeSnippet(opts) {
  const vars = claudeCodeVars(opts);
  const settings = JSON.stringify({ env: Object.fromEntries(vars) }, null, 2);
  const isCA = (k) => k === "NODE_EXTRA_CA_CERTS";
  const shell = vars.map(([k, v]) => "export " + k + "=" + (isCA(k) ? shPath(v) : shQuote(v))).join("\n");
  const powershell = vars
    .map(([k, v]) => {
      const home = isCA(k) ? psPath(v) : null;
      return "setx " + k + " " + (home || cmdQuote(v)) + "\n$env:" + k + " = " + (home || psQuote(v));
    })
    .join("\n");
  return { settings, shell, powershell };
}
// Returns {env, curl, batch}: OpenAI-compatible settings for other tools plus a background batch call.
function openAISnippet({ baseURL, key, model, caPath }) {
  const base = trimBase(baseURL) + "/v1";
  const body = (extra) =>
    shQuote(JSON.stringify({ model, messages: [{ role: "user", content: "Hallo" }], ...extra }));
  const ca = caPath ? "--cacert " + shPath(caPath) + " " : "";
  const head = (extraHeader) =>
    "curl " + ca + shQuote(base + "/chat/completions") + " \\\n  -H " + shQuote("Authorization: Bearer " + key) +
    " \\\n  -H 'Content-Type: application/json' \\\n" + extraHeader;
  return {
    env: "OPENAI_BASE_URL=" + shQuote(base) + "\nOPENAI_API_KEY=" + shQuote(key) + "\nMODEL=" + shQuote(model),
    curl: head("") + "  -d " + body({}),
    batch: head("  -H 'X-Priority: background' \\\n") + "  -d " + body({ max_tokens: 512 }),
  };
}
// Returns the first exposed gateway URL, else the loopback API address; never the dashboard origin.
function gatewayBase(net) {
  const url = (net?.urls || []).find((u) => typeof u === "string" && u);
  return trimBase(url || "https://127.0.0.1:" + (net?.port || 8443));
}
// Sends a one-token request with the given key to /v1/messages; returns {ok, status}.
async function probeMessages(fetchFn, baseURL, key, model) {
  const response = await fetchFn(trimBase(baseURL) + "/v1/messages", {
    method: "POST",
    headers: { "x-api-key": key, "anthropic-version": "2023-06-01", "Content-Type": "application/json" },
    body: JSON.stringify({ model, max_tokens: 1, messages: [{ role: "user", content: "Hallo" }] }),
    cache: "no-store",
    signal: AbortSignal.timeout(30000),
  });
  return { ok: response.ok, status: response.status };
}
// CLIENTS-END
KB.register("clients", (ctx) => {
  const { byId, state: S } = ctx;
  const panel = byId("clients-panel");
  const el = (tag, text, attrs = {}) => {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    Object.assign(node, attrs);
    return node;
  };
  const field = (label, control) => {
    const wrap = el("label", label + " ");
    wrap.append(control);
    return wrap;
  };
  let key = "";
  let caPEM = "";
  let ready = new Map();
  const base = el("input", "", { id: "cl-base", value: gatewayBase(null) });
  const tool = el("select", "", { id: "cl-tool" });
  for (const [v, t] of [["claude", "Claude Code"], ["openai", "OpenAI-kompatibel (andere Werkzeuge)"]]) {
    tool.append(el("option", t, { value: v }));
  }
  const os = el("select", "", { id: "cl-os" });
  for (const [v, t] of [["linux", "Linux / macOS (bash)"], ["windows", "Windows (PowerShell)"]]) {
    os.append(el("option", t, { value: v }));
  }
  const model = el("select", "", { id: "cl-model" });
  const small = el("select", "", { id: "cl-small" });
  const keyInput = el("input", "", { id: "cl-key", type: "password", placeholder: "vorhandenen Schlüssel einfügen" });
  const owner = el("input", "", { id: "cl-owner", maxLength: 128, placeholder: "Besitzer, z. B. anna" });
  const create = el("button", "Neuen Schlüssel erstellen", { type: "button", className: "secondary" });
  const caPath = el("input", "", { id: "cl-ca", placeholder: "Pfad der CA-Datei, z. B. ~/ki-basis-ca.pem" });
  const testBtn = el("button", "Verbindung testen", { type: "button", className: "secondary", id: "cl-test" });
  const testNote = el("p", "", { id: "cl-test-note", role: "status" });
  let baseDirty = false;
  let readyModels = new Set();
  let privateCA = false;
  const caBtn = el("button", "CA herunterladen", { type: "button", className: "secondary", hidden: true });
  const note = el("p", "", { id: "cl-note", role: "status" });
  const hint = el("p", "", { id: "cl-hint", className: "muted" });
  const caNote = el("p", "", { id: "cl-ca-note", className: "muted" });
  const out = el("div", "", { id: "cl-out" });
  function block(title, text) {
    const pre = el("pre", text);
    const copy = el("button", "Kopieren", { type: "button", className: "secondary" });
    copy.addEventListener("click", () => {
      navigator.clipboard?.writeText(text).then(
        () => (copy.textContent = "Kopiert"),
        () => (copy.textContent = "Kopieren nicht möglich"),
      );
    });
    const wrap = el("div");
    wrap.append(el("h3", title), pre, copy);
    return wrap;
  }
  function render() {
    const opts = {
      baseURL: base.value,
      key: key || keyInput.value || "<API-Schlüssel>",
      model: model.value,
      smallModel: small.value,
      caPath: caPath.value.trim() || (privateCA ? "~/ki-basis-ca.pem" : ""),
    };
    out.replaceChildren();
    hint.textContent =
      model.value && ready.has(model.value) && !ready.get(model.value)
        ? "Für Claude Code ist ein Server mit mindestens 32k Kontext pro Slot nötig; für dieses Modell ist keiner bereit."
        : "";
    if (!opts.model) return;
    if (tool.value === "claude") {
      const s = claudeCodeSnippet(opts);
      out.append(block("~/.claude/settings.json", s.settings));
      out.append(os.value === "windows" ? block("PowerShell", s.powershell) : block("bash / zsh", s.shell));
    } else {
      const s = openAISnippet(opts);
      out.append(block("Umgebungsvariablen", s.env), block("curl", s.curl), block("Batch (X-Priority: background)", s.batch));
    }
  }
  async function createKey() {
    create.disabled = true;
    try {
      const response = await fetch("/admin/keys", {
        method: "POST",
        headers: { Authorization: "Bearer " + S.apiKey, "X-User-ID": S.userId, "Content-Type": "application/json" },
        body: JSON.stringify({ owner: owner.value.trim(), admin: false }),
        cache: "no-store",
        signal: AbortSignal.timeout(30000),
      });
      const data = await response.json();
      if (!response.ok) throw Error("Schlüssel konnte nicht erstellt werden (Besitzer: Buchstaben, Ziffern, . _ : -).");
      key = data.key;
      note.textContent = "Neuer Schlüssel " + data.id + " – nur in diesem Snippet sichtbar, jetzt speichern.";
      render();
    } catch (error) {
      note.textContent = error.message;
    } finally {
      create.disabled = false;
    }
  }
  async function loadNetwork() {
    try {
      const data = await ctx.adminRequest("/admin/settings/network");
      caPEM = data.ca_pem || "";
      if (!baseDirty) base.value = gatewayBase(data);
    } catch {
      caPEM = "";
    }
    privateCA = !!caPEM;
    caBtn.hidden = !caPEM;
    if (privateCA && !caPath.value) caPath.value = "~/ki-basis-ca.pem";
    caNote.textContent = privateCA
      ? "Privates Zertifikat: CA herunterladen und unter diesem Pfad speichern. In settings.json bitte einen absoluten Pfad eintragen."
      : "";
    render();
  }
  async function testConnection() {
    const apiKey = key || keyInput.value;
    if (!apiKey || !model.value) {
      testNote.textContent = "Bitte zuerst Schlüssel und Modell wählen.";
      return;
    }
    testBtn.disabled = true;
    testNote.textContent = "Teste …";
    try {
      const r = await probeMessages(fetch, base.value, apiKey, model.value);
      testNote.textContent = r.ok ? "Verbindung ok (HTTP " + r.status + ")." : "Zentrale antwortet mit HTTP " + r.status + ".";
    } catch {
      testNote.textContent = await dashboardFallback(apiKey);
    } finally {
      testBtn.disabled = false;
    }
  }
  // Browsers cannot call the gateway port cross-origin; the dashboard route still proves key and model.
  async function dashboardFallback(apiKey) {
    const direct = "Der Browser erreicht den API-Port nicht direkt (Zertifikat/CORS). ";
    try {
      const r = await fetch("/v1/chat/completions", {
        method: "POST",
        headers: { Authorization: "Bearer " + apiKey, "Content-Type": "application/json" },
        body: JSON.stringify({ model: model.value, max_tokens: 1, messages: [{ role: "user", content: "Hallo" }] }),
        cache: "no-store",
        signal: AbortSignal.timeout(30000),
      });
      return direct + (r.ok ? "Schlüssel und Modell sind gültig; Client-Test: curl-Befehl verwenden." : "Prüfung über das Dashboard: HTTP " + r.status + ".");
    } catch {
      return direct + "Auch die Prüfung über das Dashboard schlug fehl.";
    }
  }
  function downloadCA() {
    const url = URL.createObjectURL(new Blob([caPEM], { type: "application/x-pem-file" }));
    const a = el("a", "", { href: url, download: "ki-basis-ca.pem" });
    a.click();
    URL.revokeObjectURL(url);
  }
  function fill(select, models) {
    const chosen = select.value;
    select.replaceChildren(...models.map((m) => el("option", m, { value: m })));
    if (models.includes(chosen)) select.value = chosen;
  }
  model.addEventListener("change", () => {
    if (!small.dataset.touched) small.value = model.value;
  });
  small.addEventListener("change", () => (small.dataset.touched = "1"));
  const clearKey = () => {
    key = "";
    keyInput.value = "";
    out.replaceChildren();
    note.textContent = "";
  };
  create.addEventListener("click", createKey);
  caBtn.addEventListener("click", downloadCA);
  testBtn.addEventListener("click", testConnection);
  base.addEventListener("input", () => (baseDirty = true));
  for (const c of [base, tool, os, model, small, keyInput, caPath]) c.addEventListener("input", render);
  keyInput.addEventListener("input", () => (key = ""));
  const row = (...children) => {
    const d = el("div", "", { className: "actions" });
    d.append(...children);
    return d;
  };
  const heading = el("div", "", { className: "panel-heading" });
  heading.append(el("h2", "Clients verbinden"));
  panel.append(
    heading,
    el("p", "Fertige Einstellungen für Claude Code und andere Werkzeuge. Der Schlüssel bleibt im Browser und geht nur an die Zentrale.", {
      className: "muted",
    }),
    row(field("Werkzeug", tool), field("System", os)),
    row(field("Adresse der Zentrale", base)),
    row(field("Modell", model), field("Kleines Modell", small)),
    row(field("Schlüssel", keyInput), field("Besitzer", owner), create),
    row(field("CA-Datei (nur bei privatem Zertifikat)", caPath), caBtn),
    caNote,
    row(testBtn),
    testNote,
    note,
    hint,
    out,
  );
  ctx.on("status", (data) => {
    panel.hidden = false;
    const models = data.models || [];
    readyModels = new Set((data.nodes || []).filter((n) => n.state === "ready").map((n) => n.model));
    // Ready models first so the preselection is one that can answer now.
    const ordered = [...models.filter((m) => readyModels.has(m)), ...models.filter((m) => !readyModels.has(m))];
    const smallFollows = !small.value || small.value === model.value;
    fill(model, ordered);
    fill(small, ordered);
    if (smallFollows) small.value = model.value;
    ready = claudeCodeReadiness(data.nodes);
    render();
  });
  ctx.on("admin", () => {
    create.disabled = false;
    void loadNetwork();
  });
  ctx.on("network-changed", () => {
    baseDirty = false;
    void loadNetwork();
  });
  ctx.on("admin-denied", () => {
    create.disabled = true;
    caBtn.hidden = true;
  });
  ctx.on("clear", () => {
    panel.hidden = true;
    caPEM = "";
    testNote.textContent = "";
    clearKey();
  });
  window.addEventListener("pagehide", clearKey);
});

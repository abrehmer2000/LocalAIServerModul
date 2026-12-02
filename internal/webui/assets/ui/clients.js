"use strict";
// Owns everything inside #clients-panel.
// CLIENTS-BEGIN
const shQuote = (v) => "'" + String(v).replace(/'/g, "'\\''") + "'";
const psQuote = (v) => "'" + String(v).replace(/'/g, "''") + "'";
const cmdQuote = (v) => '"' + String(v).replace(/"/g, '""') + '"';
const trimBase = (u) => String(u || "").replace(/\/+$/, "");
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
  const shell = vars.map(([k, v]) => "export " + k + "=" + shQuote(v)).join("\n");
  const powershell = vars
    .map(([k, v]) => "setx " + k + " " + cmdQuote(v) + "\n$env:" + k + " = " + psQuote(v))
    .join("\n");
  return { settings, shell, powershell };
}
// Returns {env, curl, batch}: OpenAI-compatible settings for other tools plus a background batch call.
function openAISnippet({ baseURL, key, model, caPath }) {
  const base = trimBase(baseURL) + "/v1";
  const body = (extra) =>
    shQuote(JSON.stringify({ model, messages: [{ role: "user", content: "Hallo" }], ...extra }));
  const ca = caPath ? "--cacert " + shQuote(caPath) + " " : "";
  const head = (extraHeader) =>
    "curl " + ca + shQuote(base + "/chat/completions") + " \\\n  -H " + shQuote("Authorization: Bearer " + key) +
    " \\\n  -H 'Content-Type: application/json' \\\n" + extraHeader;
  return {
    env: "OPENAI_BASE_URL=" + shQuote(base) + "\nOPENAI_API_KEY=" + shQuote(key) + "\nMODEL=" + shQuote(model),
    curl: head("") + "  -d " + body({}),
    batch: head("  -H 'X-Priority: background' \\\n") + "  -d " + body({ max_tokens: 512 }),
  };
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
  const base = el("input", "", { id: "cl-base", value: location.origin });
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
  const caBtn = el("button", "CA herunterladen", { type: "button", className: "secondary", hidden: true });
  const note = el("p", "", { id: "cl-note", role: "status" });
  const hint = el("p", "", { id: "cl-hint", className: "muted" });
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
      caPath: caPath.value.trim(),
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
  async function loadCA() {
    try {
      const data = await ctx.adminRequest("/admin/settings/network");
      caPEM = data.ca_pem || "";
    } catch {
      caPEM = "";
    }
    caBtn.hidden = !caPEM;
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
  const clearKey = () => {
    key = "";
    keyInput.value = "";
    out.replaceChildren();
    note.textContent = "";
  };
  create.addEventListener("click", createKey);
  caBtn.addEventListener("click", downloadCA);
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
    note,
    hint,
    out,
  );
  ctx.on("status", (data) => {
    panel.hidden = false;
    fill(model, data.models);
    fill(small, data.models);
    ready = claudeCodeReadiness(data.nodes);
    render();
  });
  ctx.on("admin", () => {
    create.disabled = false;
    void loadCA();
  });
  ctx.on("admin-denied", () => {
    create.disabled = true;
    caBtn.hidden = true;
  });
  ctx.on("clear", () => {
    panel.hidden = true;
    caPEM = "";
    clearKey();
  });
  window.addEventListener("pagehide", clearKey);
});

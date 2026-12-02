// Run with: node scripts/clients_snippet_test.cjs
const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");
const src = fs.readFileSync(path.join(__dirname, "../internal/webui/assets/ui/clients.js"), "utf8");
const a = src.indexOf("// CLIENTS-BEGIN");
const b = src.indexOf("// CLIENTS-END");
assert.ok(a >= 0 && b > a);
const { claudeCodeSnippet, openAISnippet, gatewayBase } = new Function(
  src.slice(a, b) + "\nreturn {claudeCodeSnippet, openAISnippet, gatewayBase};",
)();
const o = { baseURL: "https://zentrale.local:8443/", key: "kb_abc", model: "gemma", caPath: "" };
let s = claudeCodeSnippet(o);
const env = JSON.parse(s.settings).env;
assert.equal(env.ANTHROPIC_BASE_URL, "https://zentrale.local:8443");
assert.equal(env.ANTHROPIC_AUTH_TOKEN, "kb_abc");
assert.equal(env.ANTHROPIC_MODEL, "gemma");
assert.equal(env.ANTHROPIC_SMALL_FAST_MODEL, "gemma");
assert.ok(!("NODE_EXTRA_CA_CERTS" in env));
assert.ok(!s.shell.includes("NODE_EXTRA_CA_CERTS"));
assert.ok(!/X-User-ID/i.test(s.settings + s.shell + s.powershell));
// CA path and special characters
s = claudeCodeSnippet({ ...o, key: "k'ey$\"x", caPath: "C:\\Users\\A B\\ca's.pem", smallModel: "tiny" });
const e2 = JSON.parse(s.settings).env;
assert.equal(e2.ANTHROPIC_AUTH_TOKEN, "k'ey$\"x");
assert.equal(e2.NODE_EXTRA_CA_CERTS, "C:\\Users\\A B\\ca's.pem");
assert.equal(e2.ANTHROPIC_SMALL_FAST_MODEL, "tiny");
assert.ok(s.shell.includes("export ANTHROPIC_AUTH_TOKEN='k'\\''ey$\"x'"));
assert.ok(s.shell.includes("export NODE_EXTRA_CA_CERTS='C:\\Users\\A B\\ca'\\''s.pem'"));
assert.ok(s.powershell.includes('setx ANTHROPIC_AUTH_TOKEN "k\'ey$""x"'));
assert.ok(s.powershell.includes("$env:ANTHROPIC_AUTH_TOKEN = 'k''ey$\"x'"));
assert.ok(s.powershell.includes("$env:NODE_EXTRA_CA_CERTS = 'C:\\Users\\A B\\ca''s.pem'"));
// OpenAI-compatible
let p = openAISnippet(o);
assert.ok(p.env.includes("OPENAI_BASE_URL='https://zentrale.local:8443/v1'"));
assert.ok(p.curl.includes("'https://zentrale.local:8443/v1/chat/completions'"));
assert.ok(!p.curl.includes("X-Priority"));
assert.ok(p.batch.includes("X-Priority: background"));
assert.ok(!p.curl.includes("--cacert"));
p = openAISnippet({ ...o, caPath: "/tmp/ca.pem", model: "m'x" });
assert.ok(p.curl.includes("--cacert '/tmp/ca.pem'"));
assert.ok(p.batch.includes(`'{"model":"m'\\''x"`));
// Gateway base: first exposed URL, else loopback API port; never the dashboard origin.
assert.equal(gatewayBase({ urls: ["https://192.0.2.2:8443"], port: 8443 }), "https://192.0.2.2:8443");
assert.equal(gatewayBase({ urls: [], port: 9443 }), "https://127.0.0.1:9443");
assert.equal(gatewayBase(null), "https://127.0.0.1:8443");
// Home-relative CA paths must expand in the shell (a tilde stays literal inside quotes)
const h = claudeCodeSnippet({ ...o, caPath: "~/ki-basis-ca.pem" });
assert.ok(h.shell.includes('export NODE_EXTRA_CA_CERTS="$HOME/ki-basis-ca.pem"'));
assert.ok(h.powershell.includes('$env:NODE_EXTRA_CA_CERTS = "$env:USERPROFILE\\ki-basis-ca.pem"'));
assert.ok(openAISnippet({ ...o, caPath: "~/ki-basis-ca.pem" }).curl.includes('--cacert "$HOME/ki-basis-ca.pem"'));
console.log("clients snippet tests passed");

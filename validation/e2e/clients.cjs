'use strict';
// E2E: real client programs against the real stack: the installed `claude -p` (Claude Code) and the OpenAI Python SDK.
// Every case prints "ok - " or "FAIL - <client>: <case>: <reason>"; the exit code is 1 if any case failed.
// E2E_CLAUDE_BIN overrides the CLI; E2E_CLIENTS_STRICT=0 turns failures into warnings.
// KI_TEST_MODEL needs >= 8k context for Claude Code's prompt; a tiny model can be patched with llama.cpp's
// gguf_set_metadata.py (llama.context_length 32768).
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { chromium } = require('playwright');
const { env, startStack } = require('./harness.cjs');
const flows = require('./flows.cjs');

const results = [];
const claudeBin = () => process.env.E2E_CLAUDE_BIN || 'claude';

function record(client, name, ok, detail) {
  results.push({ client, name, ok });
  console.log(`${ok ? 'ok' : 'FAIL'} - ${client}: ${name}: ${String(detail).replace(/\s+/g, ' ').slice(0, 300)}`);
}

// runClaude starts the real CLI with an empty environment, so nothing of the host leaks in.
function runClaude(stack, key, model, prompt) {
  const home = fs.mkdtempSync(path.join(stack.root, 'claude-home-'));
  const childEnv = {
    PATH: process.env.PATH, HOME: home, TMPDIR: home,
    ANTHROPIC_BASE_URL: `https://127.0.0.1:${stack.ports.gateway}`,
    NODE_EXTRA_CA_CERTS: path.join(stack.root, 'central', 'pki', 'ca.crt'),
    ANTHROPIC_API_KEY: key, ANTHROPIC_MODEL: model, ANTHROPIC_SMALL_FAST_MODEL: model,
    CLAUDE_CODE_MAX_OUTPUT_TOKENS: '64', CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1', DISABLE_AUTOUPDATER: '1', DISABLE_TELEMETRY: '1',
  };
  return spawnSync(claudeBin(), ['-p', prompt, '--model', model, '--output-format', 'json'],
    { env: childEnv, encoding: 'utf8', timeout: 180000, cwd: home });
}

// Accepted: an answer, or the explicit 400 context_too_large of a tiny test model. Never invalid_request.
function judgeClaude(r) {
  const out = `${r.stdout || ''}\n${r.stderr || ''}`;
  if (r.error) return [false, `cannot run claude: ${r.error.message}`];
  if (/context_too_large/.test(out)) return [true, 'context_too_large (accepted for a tiny model)'];
  // A tiny model never emits a stop token; hitting the output cap still proves a full round trip.
  if (/output token maximum/.test(out)) return [true, 'answer received (output cap reached)'];
  if (/invalid_request|Unbekanntes Feld|Ungültiger Wert|API Error: 4\d\d/.test(out)) return [false, out.trim().slice(-300)];
  return r.status === 0 ? [true, 'answer received'] : [false, `exit ${r.status}: ${out.trim().slice(-300)}`];
}

function runOpenAI(stack, key, model) {
  const base = `https://127.0.0.1:${stack.ports.gateway}/v1`;
  const ca = path.join(stack.root, 'central', 'pki', 'ca.crt');
  const r = spawnSync('python3', ['-I', path.join(__dirname, 'clients_openai.py'), base, key, model, ca], {
    encoding: 'utf8', timeout: 180000,
    env: { PATH: process.env.PATH, SSL_CERT_FILE: ca, REQUESTS_CA_BUNDLE: ca, E2E_EMBEDDING_MODEL: process.env.E2E_EMBEDDING_MODEL || '' },
  });
  const lines = (r.stdout || '').split('\n').filter((l) => l.startsWith('{')).map((l) => JSON.parse(l));
  if (!lines.length) record('openai-python', 'run', false, r.error ? r.error.message : (r.stderr || '').trim().slice(-300));
  for (const c of lines) record('openai-python', c.name, c.ok, c.detail);
}

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    await flows.login(page, stack);
    await flows.firstAnswer(browser, page, stack, { engine, model, name: 'buero-pc' });
    const key = await flows.createApiKey(page, stack, 'e2e-clients');
    const alias = (await flows.fetchModels(stack, key)).models[0];
    const v = spawnSync(claudeBin(), ['--version'], { encoding: 'utf8' });
    console.log(`claude CLI: ${(v.stdout || 'not found').trim()}`);
    const [ok, detail] = judgeClaude(runClaude(stack, key, alias, 'Say hi'));
    record('claude-code', 'claude -p', ok, detail);
    runOpenAI(stack, key, alias);
  } finally {
    await browser.close();
    await stack.stop();
  }
  const failed = results.filter((r) => !r.ok);
  console.log(`${results.length - failed.length}/${results.length} client cases passed`);
  if (failed.length && process.env.E2E_CLIENTS_STRICT !== '0') process.exit(1);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});

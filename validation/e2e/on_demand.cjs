'use strict';
// E2E: a model set to "on demand" through the admin API falls back to standby (file kept, no engine, no memory),
// loads with the first chat request (cold start) and returns to standby after the idle time.
// Env: KI_BASIS_BIN (ki-basis binary), KI_ENGINE_BIN (llama-server), KI_TEST_MODEL (.gguf); optional E2E_TMP.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const https = require('node:https');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, startStack, waitFor } = require('./harness.cjs');
const flows = require('./flows.cjs');

const step = (name) => console.log(`ok - ${name}`);

async function admin(stack, method, urlPath, payload) {
  const res = await fetch(stack.uiUrl + urlPath, {
    method, headers: { Authorization: `Bearer ${stack.key}`, 'Content-Type': 'application/json' },
    body: payload ? JSON.stringify(payload) : undefined,
  });
  const text = await res.text();
  return { status: res.status, json: text ? JSON.parse(text) : null, text };
}

const chat = (stack) =>
  flows.gatewayJSON(stack, '/v1/chat/completions', stack.key, {
    model: 'local-gguf', max_tokens: 8, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, flows.bearer);

// psModels returns the entries of the gateway's Ollama /api/ps.
function psModels(stack) {
  const ca = fs.readFileSync(path.join(stack.root, 'central', 'pki', 'ca.crt'));
  return new Promise((resolve, reject) => {
    const headers = { Authorization: `Bearer ${stack.key}` };
    https.get({ host: '127.0.0.1', port: stack.ports.gateway, path: '/api/ps', ca, headers }, (res) => {
      let t = '';
      res.on('data', (c) => (t += c));
      res.on('end', () => resolve(JSON.parse(t).models));
    }).on('error', reject);
  });
}
const loaded = async (stack) => (await psModels(stack)).some((m) => m.name.startsWith('local-gguf'));

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    await flows.login(page, stack);
    await flows.firstAnswer(browser, page, stack, { engine, model, name: 'buero-pc' });
    const device = async () => (await admin(stack, 'GET', '/admin/overview')).json.devices.find((d) => d.model === 'local-gguf' && !d.device_id);
    const state = async () => (await device()).report.state;
    const node = await device();

    const set = await admin(stack, 'POST', `/admin/nodes/${node.id}/action`, { action: 'start', gpu: 'cpu', on_demand: true, idle_seconds: 5 });
    assert.equal(set.status, 202, set.text);
    await waitFor(async () => (await state()) === 'standby', 'standby after switching to on demand', 60000);
    step('on-demand plan: model file kept, engine stopped, state standby');

    const first = await chat(stack);
    assert.equal(first.status, 200, first.text);
    step('first request loads the model (cold start) and is answered');

    await new Promise((r) => setTimeout(r, 8000));
    await waitFor(async () => (await state()) === 'standby', 'standby after the idle time', 30000);
    step('idle for 8 s with a 5 s limit: engine stopped, back in standby');
    await waitFor(async () => !(await loaded(stack)), 'standby model gone from /api/ps', 30000);
    step('/api/ps does not list the standby model');

    const again = await chat(stack);
    assert.equal(again.status, 200, again.text);
    step('a later request loads the model again');
    await waitFor(() => loaded(stack), 'running model listed in /api/ps', 30000);
    const entry = (await psModels(stack)).find((m) => m.name.startsWith('local-gguf'));
    // expires_at is as fresh as the last heartbeat, so with a 5 s idle time it may just have passed.
    const exp = Date.parse(entry.expires_at);
    assert.ok(exp > Date.now() - 60e3 && exp < Date.now() + 3600e3, entry.expires_at);
    step('/api/ps lists the running model with its planned unload time');
    await waitFor(async () => (await state()) === 'standby', 'standby again', 30000);

    const kept = await flows.gatewayJSON(stack, '/api/generate', stack.key, {
      model: 'local-gguf', prompt: 'Once upon a time', stream: false, keep_alive: '12s', options: { num_predict: 4 },
    }, flows.bearer);
    assert.equal(kept.status, 200, kept.text);
    await new Promise((r) => setTimeout(r, 8000));
    assert.equal(await state(), 'running', 'keep_alive 1m must hold the engine past the 5 s idle time');
    assert.ok(await loaded(stack));
    step('keep_alive "12s": still loaded and listed after 8 s with a 5 s limit');

    // Ollama clients unload with keep_alive 0 and preload with an empty prompt. An unload must not cut short a
    // keep_alive that is still running: it is answered like Ollama does, but the model stays loaded.
    const gen = (body) => flows.gatewayJSON(stack, '/api/generate', stack.key, { model: 'local-gguf', stream: false, ...body }, flows.bearer);
    const ignored = await gen({ keep_alive: 0 });
    assert.equal(ignored.status, 200, ignored.text);
    assert.equal(ignored.json().done_reason, 'unload');
    await new Promise((r) => setTimeout(r, 1000));
    assert.equal(await state(), 'running', 'keep_alive 0 must respect a running keep_alive');
    step('keep_alive 0 during a running keep_alive is ignored: model stays loaded');
    await waitFor(async () => (await state()) === 'standby', 'standby after the keep_alive ran out', 30000);
    await gen({});
    await waitFor(async () => (await state()) === 'running', 'running after the empty request', 30000);
    const unload = await gen({ keep_alive: 0 });
    assert.equal(unload.status, 200, unload.text);
    assert.equal(unload.json().done_reason, 'unload');
    await waitFor(async () => (await state()) === 'standby', 'standby after keep_alive 0', 30000);
    step('/api/generate without prompt and keep_alive 0 unloads the model (done_reason unload) -> standby');
    const preload = await gen({});
    assert.equal(preload.status, 200, preload.text);
    assert.deepEqual([preload.json().done, preload.json().done_reason, preload.json().response], [true, 'load', '']);
    await waitFor(async () => (await state()) === 'running', 'running after the empty request', 30000);
    step('/api/generate without prompt preloads the model (done_reason load) -> running');
    // Regression: a real chat right after a preload must be inferred, not answered like another empty request.
    const real = await flows.gatewayJSON(stack, '/api/chat', stack.key, {
      model: 'local-gguf', stream: false, messages: [{ role: 'user', content: 'Once upon a time' }], options: { num_predict: 8 },
    }, flows.bearer);
    assert.equal(real.status, 200, real.text);
    assert.ok(real.json().message.content.length > 0, `empty answer after preload: ${real.text}`);
    step('/api/chat with a message after a preload returns a non-empty answer');
    const chatUnload = await flows.gatewayJSON(stack, '/api/chat', stack.key, { model: 'local-gguf', keep_alive: 0 }, flows.bearer);
    assert.equal(chatUnload.json().done_reason, 'unload');
    assert.equal(chatUnload.json().message.role, 'assistant');
    await waitFor(async () => (await state()) === 'standby', 'standby after /api/chat keep_alive 0', 30000);
    const last = await gen({ prompt: 'Once upon a time', keep_alive: 0, options: { num_predict: 4 } });
    assert.equal(last.status, 200, last.text);
    await waitFor(async () => (await state()) === 'standby', 'standby after an answered request with keep_alive 0', 30000);
    step('a normal request with keep_alive 0 is answered, then the model is unloaded');
  } catch (e) {
    for (const f of ['central', 'agent']) console.error(require('node:fs').readFileSync(path.join(stack.root, f + '.log'), 'utf8').slice(-800));
    throw e;
  } finally {
    await browser.close();
    await stack.stop();
  }
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});

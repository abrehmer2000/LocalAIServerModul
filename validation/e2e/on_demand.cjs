'use strict';
// E2E: a model set to "on demand" through the admin API falls back to standby (file kept, no engine, no memory),
// loads with the first chat request (cold start) and returns to standby after the idle time.
// Env: KI_BASIS_BIN (ki-basis binary), KI_ENGINE_BIN (llama-server), KI_TEST_MODEL (.gguf); optional E2E_TMP.
const assert = require('node:assert/strict');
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

    const again = await chat(stack);
    assert.equal(again.status, 200, again.text);
    step('a later request loads the model again');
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

'use strict';
// E2E: scaling and operation of the real stack. Second agent for the same model, fairness with two keys,
// key revocation with queued requests, central restart while the agents run, and a 375 px layout.
// Env: KI_BASIS_BIN, KI_ENGINE_BIN (llama-server), KI_TEST_MODEL (.gguf); optional E2E_TMP.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, freePort, startStack, waitFor, sleep } = require('./harness.cjs');
const flows = require('./flows.cjs');

const MODEL = 'local-gguf';
const chat = (stack, key, max) =>
  flows.gatewayJSON(stack, '/v1/chat/completions', key, {
    model: MODEL, max_tokens: max, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, flows.bearer);

// timed sends one request and reports status, error code and elapsed milliseconds.
async function timed(stack, key, max) {
  const t0 = Date.now();
  const r = await chat(stack, key, max);
  let code = '';
  try { code = r.json().error?.code || ''; } catch { /* non-JSON body */ }
  return { status: r.status, code, ms: Date.now() - t0 };
}

const median = (xs) => [...xs].sort((a, b) => a - b)[Math.floor(xs.length / 2)];
const step = (name) => console.log(`ok - ${name}`);

async function readyNodes(stack) {
  const res = await fetch(`${stack.uiUrl}/v1/status`, { headers: { Authorization: `Bearer ${stack.key}` } });
  return ((await res.json()).nodes || []).filter((n) => n.state === 'ready').length;
}

async function addSecondAgent(browser, page, stack, engine, model, root) {
  const agentUrl = await stack.startAgent2({
    engine: `http://127.0.0.1:${await freePort()}`, binary: engine, models: path.join(root, 'models2'), existing_model: model,
  });
  await flows.serverTab(page, 'buero-pc', 'einstellungen');
  await page.getByRole('button', { name: 'Weiteren Server für dieses Modell hinzufügen' }).click();
  await page.locator('#view-server-neu').waitFor({ state: 'visible' });
  const bundle = await flows.enrollLocal(page, stack, 'zweiter-pc');
  await flows.setupAgent(browser, stack, bundle, { engine, model, name: 'zweiter-pc', agentUrl });
  await flows.finishLocalSetup(page);
  await waitFor(async () => (await readyNodes(stack)) >= 2, 'two ready servers', 120000);
}

async function fairness(stack, keyA, keyB) {
  const a = Array.from({ length: 40 }, () => timed(stack, keyA, 64));
  await sleep(400);
  const b = Array.from({ length: 5 }, () => timed(stack, keyB, 64));
  const [ra, rb] = [await Promise.all(a), await Promise.all(b)];
  for (const r of [...ra, ...rb]) assert.equal(r.status, 200, JSON.stringify(r));
  const maxA = Math.max(...ra.map((r) => r.ms));
  const p50B = median(rb.map((r) => r.ms));
  assert.ok(p50B < 0.5 * maxA, `fairness: p50 key B ${p50B} ms must be < 50% of max key A ${maxA} ms`);
  return `p50 B ${p50B} ms, max A ${maxA} ms`;
}

async function revocation(page, stack, keyC) {
  await flows.goto(page, '#/zugang/schluessel');
  await page.locator('tr', { hasText: 'e2e-revoke' }).getByRole('button', { name: 'widerrufen' }).waitFor();
  const inflight = Array.from({ length: 20 }, () => timed(stack, keyC, 96));
  await sleep(700);
  page.once('dialog', (d) => d.accept());
  await page.locator('tr', { hasText: 'e2e-revoke' }).getByRole('button', { name: 'widerrufen' }).click();
  await page.waitForFunction(() => document.getElementById('keys-note').textContent.includes('widerrufen'));
  const results = await Promise.all(inflight);
  const revoked = results.filter((r) => r.status === 401 && r.code === 'key_revoked');
  const ok = results.filter((r) => r.status === 200);
  assert.ok(revoked.length > 0, `queued requests must fail with 401 key_revoked: ${JSON.stringify(results)}`);
  assert.ok(ok.length > 0, 'running requests must finish');
  assert.equal(ok.length + revoked.length, results.length, 'no other outcome');
  assert.equal((await chat(stack, keyC, 8)).status, 401);
  return `${ok.length} finished, ${revoked.length} key_revoked`;
}

async function centralRestart(stack, key) {
  await stack.restartCentral();
  const t0 = Date.now();
  await waitFor(async () => (await chat(stack, key, 8)).status === 200, 'first 200 after restart', 15000);
  const ms = Date.now() - t0;
  assert.ok(ms < 15000, `first 200 after ${ms} ms`);
  return `${ms} ms`;
}

async function narrowLayout(browser, stack) {
  const page = await browser.newPage({ viewport: { width: 375, height: 800 } });
  await flows.login(page, stack);
  for (const route of ['#/uebersicht', '#/server', '#/zugang/schluessel', '#/zugang/anwendungen', '#/netzwerk', '#/system']) {
    await flows.goto(page, route);
    const [sw, iw] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
    assert.ok(sw <= iw, `horizontal scroll at 375 px on ${route}: ${sw} > ${iw}`);
  }
  await page.close();
}

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const root = fs.mkdtempSync(path.join(process.env.E2E_TMP || os.tmpdir(), 'ki-scale-'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    await flows.login(page, stack);
    await flows.firstAnswer(browser, page, stack, { engine, model, name: 'buero-pc' });
    await addSecondAgent(browser, page, stack, engine, model, root);
    step('second agent for the same model is ready');
    const keyA = await flows.newKey(page, 'e2e-a');
    const keyB = await flows.newKey(page, 'e2e-b');
    assert.notEqual(keyA, keyB);
    step(`fairness with two keys (${await fairness(stack, keyA, keyB)})`);
    const keyC = await flows.newKey(page, 'e2e-revoke');
    step(`revocation with queued requests (${await revocation(page, stack, keyC)})`);
    step(`central restart with running agents, first 200 after ${await centralRestart(stack, keyA)}`);
    await narrowLayout(browser, stack);
    step('375 px layout without horizontal scrolling');
  } catch (e) {
    for (const f of ['central', 'agent', 'agent2']) {
      console.error(fs.readFileSync(path.join(stack.root, f + '.log'), 'utf8').slice(-800));
    }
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

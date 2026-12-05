'use strict';
// E2E: one enrolled agent serves a second chat model that the administrator adds from the central through the admin
// API (no terminal on that machine): the grant travels in the heartbeat answer, the agent enrolls the slot and starts it.
// Revoking the slot device stops it again while the main model keeps answering.
// Env: KI_BASIS_BIN (ki-basis binary), KI_ENGINE_BIN (llama-server), KI_TEST_MODEL (.gguf); optional E2E_TMP.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, startStack, waitFor } = require('./harness.cjs');
const flows = require('./flows.cjs');

const SECOND = 'zweites-modell';
const step = (name) => console.log(`ok - ${name}`);

async function admin(stack, method, urlPath, payload) {
  const res = await fetch(stack.uiUrl + urlPath, {
    method, headers: { Authorization: `Bearer ${stack.key}`, 'Content-Type': 'application/json' },
    body: payload ? JSON.stringify(payload) : undefined,
  });
  const text = await res.text();
  return { status: res.status, json: text ? JSON.parse(text) : null, text };
}

const chat = (stack, model) =>
  flows.gatewayJSON(stack, '/v1/chat/completions', stack.key, {
    model, max_tokens: 8, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, flows.bearer);

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  // The second alias is the same GGUF under another name: an operator catalog entry for a file on the agent.
  const stack = await startStack({
    catalog: [{
      name: 'Zweites Modell', alias: SECOND, class: 'standard', repository: 'local/gguf',
      filename: 'second.gguf', license: 'Betreiber', local: true,
    }],
  });
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    await flows.login(page, stack);
    await flows.firstAnswer(browser, page, stack, { engine, model, name: 'buero-pc' });
    const overview = async () => (await admin(stack, 'GET', '/admin/overview')).json;
    const machine = (await overview()).devices.find((d) => d.model === 'local-gguf' && !d.device_id);
    assert.ok(machine, 'main device in the overview');

    const add = await admin(stack, 'POST', `/admin/devices/${machine.id}/models`, { model: SECOND, existing_model: model });
    assert.equal(add.status, 202, add.text);
    assert.equal(add.json.slot, 2);
    const slotId = add.json.node_id;
    step(`slot 2 granted as ${slotId}`);

    // The agent enrolls the slot and its engine hashes the file; the operator approves exactly that hash.
    const sha = await waitFor(async () => {
      const d = (await overview()).devices.find((x) => x.id === slotId);
      return d && d.device_id === machine.id && d.report.local_sha256;
    }, 'slot enrolled and file hashed', 90000);
    const start = await admin(stack, 'POST', `/admin/nodes/${slotId}/action`, { action: 'start', gpu: 'cpu', approve_sha256: sha });
    assert.equal(start.status, 202, start.text);
    await waitFor(async () => (await flows.fetchModels(stack, stack.key)).models.includes(SECOND), 'second model listed', 120000);
    await waitFor(async () => (await chat(stack, SECOND)).status === 200, 'second model answers', 120000);
    const main = await chat(stack, 'local-gguf');
    assert.equal(main.status, 200, main.text);
    const models = (await flows.fetchModels(stack, stack.key)).models;
    assert.ok(models.includes('local-gguf') && models.includes(SECOND), `both models listed: ${models}`);
    const ledger = (await overview()).devices.find((d) => d.id === machine.id).report.ledger;
    assert.ok(ledger && ledger.ram_used > 0, `machine reports its memory ledger: ${JSON.stringify(ledger)}`);
    step('one agent serves two chat models, both answer, ledger reported');

    const revoke = await admin(stack, 'POST', `/admin/nodes/${slotId}/revoke`, {});
    assert.equal(revoke.status, 200, revoke.text);
    await waitFor(async () => (await chat(stack, SECOND)).status !== 200, 'second model unreachable', 30000);
    await waitFor(async () => (await chat(stack, 'local-gguf')).status === 200, 'main model still answers', 30000);
    step('revoking the second model leaves the main model answering');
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

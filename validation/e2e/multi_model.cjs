'use strict';
// E2E: one enrolled agent serves a second chat model that the administrator adds from the central through the admin
// API (no terminal on that machine): the grant travels in the heartbeat answer, the agent enrolls the slot and starts it.
// Revoking the slot device stops it again while the main model keeps answering.
// Env: KI_BASIS_BIN (ki-basis binary), KI_ENGINE_BIN (llama-server), KI_TEST_MODEL (.gguf); optional E2E_TMP.
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, startStack, waitFor } = require('./harness.cjs');
const flows = require('./flows.cjs');

const SECOND = 'zweites-modell';
const THIRD = 'drittes-modell';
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
    }, {
      name: 'Drittes Modell', alias: THIRD, class: 'standard', repository: 'local/gguf',
      filename: 'third.gguf', license: 'Betreiber', local: true,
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

    // The administrator drives everything through the dashboard: add form, approval of the file, start.
    const card = page.locator('#detail-panel');
    const refresh = () => page.locator('#refresh-top').click();
    await flows.serverTab(page, 'buero-pc', 'modelle');
    await refresh();
    const dialog = page.locator('#model-dialog');
    await card.getByRole('button', { name: 'Modell hinzufügen', exact: true }).click();
    await dialog.waitFor({ state: 'visible' });
    assert.match(await dialog.locator('.ledger-row').first().innerText(), /RAM: .* GB frei · .* GB belegt/);
    await dialog.locator('select[aria-label^="Modell für"]').selectOption(SECOND);
    await dialog.locator('input[aria-label="Pfad einer vorhandenen GGUF-Datei auf diesem Server"]').fill(model);
    // The 10 s refresh must not wipe the open form.
    await page.evaluate(() => document.querySelector('#refresh-top').click());
    await page.waitForTimeout(1500);
    assert.equal(await dialog.locator('input[aria-label="Pfad einer vorhandenen GGUF-Datei auf diesem Server"]').inputValue(), model);
    await dialog.getByRole('button', { name: 'Modell hinzufügen', exact: true }).click();
    await dialog.waitFor({ state: 'hidden' });
    const row = card.locator('.model-item', { hasText: SECOND });
    await row.waitFor({ timeout: 15000 });
    assert.match(await row.innerText(), /Platz 2/);
    const pending = (await overview()).slot_grants.find((g) => g.device_id === machine.id && g.slot === 2);
    const slotId = pending ? pending.node_id : (await overview()).devices.find((d) => d.device_id === machine.id && d.slot === 2).id;
    step(`slot 2 granted as ${slotId}, shown as pending in the dashboard`);

    // The agent enrolls the slot and its engine hashes the file; the operator approves exactly that hash.
    await waitFor(async () => {
      await refresh();
      return row.locator('input[data-fk^="ack:"]').count();
    }, 'approval offered for the hashed file', 90000);
    await row.locator('input[data-fk^="ack:"]').check();
    await row.getByRole('button', { name: 'Starten', exact: true }).click();
    await waitFor(async () => (await flows.fetchModels(stack, stack.key)).models.includes(SECOND), 'second model listed', 120000);
    await waitFor(async () => (await chat(stack, SECOND)).status === 200, 'second model answers', 120000);
    const main = await chat(stack, 'local-gguf');
    assert.equal(main.status, 200, main.text);
    const models = (await flows.fetchModels(stack, stack.key)).models;
    assert.ok(models.includes('local-gguf') && models.includes(SECOND), `both models listed: ${models}`);
    const ledger = (await overview()).devices.find((d) => d.id === machine.id).report.ledger;
    assert.ok(ledger && ledger.ram_used > 0, `machine reports its memory ledger: ${JSON.stringify(ledger)}`);
    step('one agent serves two chat models, both answer, ledger reported');

    // Further models load on demand by default: after the idle time the slot is in standby, the next request loads it.
    const slot = async () => (await overview()).devices.find((d) => d.id === slotId);
    assert.equal((await slot()).plan.on_demand, true, 'a further model defaults to on demand');
    const restart = await admin(stack, 'POST', `/admin/nodes/${slotId}/action`, {
      action: 'start', gpu: 'cpu', on_demand: true, idle_seconds: 5, approve_sha256: (await slot()).plan.model.sha256,
    });
    assert.equal(restart.status, 202, restart.text);
    await waitFor(async () => (await slot()).report.state === 'standby', 'second model in standby', 90000);
    assert.ok((await flows.fetchModels(stack, stack.key)).models.includes(SECOND), 'standby model stays listed');
    await waitFor(async () => (await chat(stack, SECOND)).status === 200, 'standby model loads and answers', 120000);
    await waitFor(async () => (await slot()).report.state === 'standby', 'second model unloaded after the idle time', 60000);
    await waitFor(async () => (await chat(stack, SECOND)).status === 200, 'unloaded model loads again', 120000);
    step('second model: on demand, standby, next request loads and answers');

    await page.setViewportSize({ width: 375, height: 800 });
    await refresh();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    assert.ok(overflow <= 0, `horizontal scroll at 375 px: ${overflow}`);
    page.once('dialog', (d) => d.accept());
    await card.locator('.model-item', { hasText: SECOND }).getByRole('button', { name: 'Modell entfernen' }).click();
    await waitFor(async () => (await chat(stack, SECOND)).status !== 200, 'second model unreachable', 30000);
    await waitFor(async () => (await chat(stack, 'local-gguf')).status === 200, 'main model still answers', 30000);
    step('removing the second model in the dashboard leaves the main model answering');

    // A grant outlives a restart of the central: the agent applies it with its next heartbeat and acknowledges it.
    const again = await admin(stack, 'POST', `/admin/devices/${machine.id}/models`, { model: SECOND, existing_model: model });
    assert.equal(again.status, 202, again.text);
    await stack.restartCentral();
    const back = await waitFor(async () => (await overview()).slot_grants, 'central back after the restart', 30000);
    assert.ok(back.some((g) => g.node_id === again.json.node_id), 'grant kept across the restart');
    await waitFor(async () => {
      const o = await overview();
      return o.devices.some((d) => d.id === again.json.node_id && !d.revoked) && !o.slot_grants.some((g) => g.node_id === again.json.node_id);
    }, 'slot enrolled and grant acknowledged after the central restart', 90000);
    step('a grant issued before a central restart still reaches the agent and is acknowledged');

    // One deploy call brings an approved model onto the only machine: the slot is added and starts by itself.
    const sha = crypto.createHash('sha256').update(fs.readFileSync(model)).digest('hex');
    const deployBody = { existing_model: model, approve_sha256: sha };
    const first = await admin(stack, 'POST', `/admin/models/${THIRD}/deploy`, deployBody);
    assert.equal(first.status, 202, first.text);
    assert.equal(first.json.device, machine.id);
    assert.equal(first.json.on_demand, true);
    const state = async () => ((await admin(stack, 'GET', `/admin/models/${THIRD}/status`)).json.servers[0] || {}).state;
    assert.equal(await state(), 'waiting_for_agent');
    await waitFor(async () => ['running', 'standby'].includes(await state()), 'status reaches running or standby', 120000);
    await waitFor(async () => (await chat(stack, THIRD)).status === 200, 'deployed model answers', 120000);
    const status = (await admin(stack, 'GET', `/admin/models/${THIRD}/status`)).json;
    assert.ok(['running', 'standby'].includes(status.servers[0].state), JSON.stringify(status));
    assert.equal((await admin(stack, 'POST', `/admin/models/${THIRD}/deploy`, deployBody)).json.status, 'planned');
    step('deploy: a single call brings a local model onto the only machine, status follows it, a repeat says planned');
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

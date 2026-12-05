'use strict';
// E2E: first answer on one machine with a local GGUF model, then the API key, network release,
// clients snippet and capacity flows in the same real stack (central + agent + llama-server).
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, startStack } = require('./harness.cjs');
const flows = require('./flows.cjs');

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  const errors = [];
  let page;
  const step = (name) => console.log(`ok - ${name}`);
  try {
    page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    page.on('pageerror', (e) => errors.push(String(e)));
    await flows.login(page, stack);
    step('login with API key only (no user ID)');
    const answer = await flows.firstAnswer(browser, page, stack, { engine, model, name: 'buero-pc' });
    step(`first answer on one machine: ${answer}`);
    const key = await flows.createApiKey(page, stack, 'e2e-app');
    step('API key created and used against /v1/chat/completions');
    step(`Open WebUI payloads replayed: ${await flows.replayOpenWebUI(stack, key, 'local-gguf')}`);
    await flows.checkCapacity(page, stack, 'buero-pc');
    step('capacity change is saved');
    await flows.checkClientsSnippet(page, stack, key);
    step('clients snippet points to the gateway and a ready model');
    await flows.checkNetworkRelease(page, stack);
    step('network release page shows hosts and CA download');
  } catch (e) {
    console.error(await page.locator('[data-server-step="3"]').innerText().catch(() => 'no step 3'));
    console.error(require('node:fs').readFileSync(path.join(stack.root, 'agent.log'), 'utf8').slice(-1500));
    throw e;
  } finally {
    await browser.close();
    await stack.stop();
  }
  assert.deepEqual(errors, []);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});

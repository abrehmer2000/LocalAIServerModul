'use strict';
// E2E: GPU mode "auto" with the official Vulkan llama.cpp build. CI provides a software Vulkan device (lavapipe) and sets
// KI_BASIS_ASSUME_VULKAN=1, because no vendor tool reports it. Passes only if the dashboard shows Vulkan with layers on the GPU.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, startStack, waitFor } = require('./harness.cjs');
const flows = require('./flows.cjs');

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    await flows.login(page, stack);
    const answer = await flows.firstAnswer(browser, page, stack, { engine, model, name: 'gpu-pc', gpu: 'auto' });
    console.log(`ok - first answer with GPU mode auto: ${answer}`);
    const detail = await waitFor(async () => {
      await page.locator('#refresh-top').click();
      const text = await page.locator('#nodes .node-detail').first().innerText();
      return /Backend: Vulkan \(\d+\/\d+ Schichten auf GPU\)/.test(text) ? text : '';
    }, 'Vulkan backend with GPU layers in the dashboard', 60000);
    const [, gpu, total] = detail.match(/Backend: Vulkan \((\d+)\/(\d+) Schichten/);
    assert.ok(Number(gpu) > 0 && Number(gpu) <= Number(total), detail);
    console.log(`ok - dashboard: backend vulkan, ${gpu}/${total} layers offloaded to the GPU`);
    // The gateway routes only to a node it has probed as ready.
    await waitFor(async () => {
      await page.locator('#refresh-top').click();
      return (await page.locator('#nodes .node-state.ready').count()) > 0;
    }, 'node ready in the dashboard', 60000);
    await flows.createApiKey(page, stack, 'gpu-app');
    console.log('ok - chat answer through the gateway with an API key');
  } catch (e) {
    for (const f of ['agent.log', 'central.log']) {
      console.error(f + ':\n' + fs.readFileSync(path.join(stack.root, f), 'utf8').slice(-2500));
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

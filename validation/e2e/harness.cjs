'use strict';
// Shared helpers for the browser E2E suite: start a real central + agent, drive the dashboard.
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');

function env(name, fallback) {
  const v = process.env[name] || fallback;
  if (!v) throw new Error(`${name} must be set`);
  return v;
}

function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer();
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
    s.on('error', reject);
  });
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function waitFor(fn, what, timeoutMs = 30000) {
  const end = Date.now() + timeoutMs;
  let last;
  while (Date.now() < end) {
    try {
      const v = await fn();
      if (v) return v;
    } catch (e) {
      last = e;
    }
    await sleep(150);
  }
  throw new Error(`timeout waiting for ${what}${last ? ': ' + last.message : ''}`);
}

function get(url) {
  return new Promise((resolve, reject) => {
    http.get(url, (res) => {
      res.resume();
      res.on('end', () => resolve(res.statusCode));
    }).on('error', reject);
  });
}

// startStack launches the central (dashboard + gateway) and, unless opts.agent is false, the agent of one machine.
// opts.agentSettings becomes the agent's settings.json; KI_AGENT_DIR tells the central where the agent lives.
async function startStack(opts = {}) {
  const binary = env('KI_BASIS_BIN');
  const root = fs.mkdtempSync(path.join(process.env.E2E_TMP || os.tmpdir(), 'ki-e2e-'));
  const procs = [];
  const ports = { gateway: await freePort(), ui: await freePort(), agent: await freePort() };
  const launch = (name, args) => {
    const log = fs.openSync(path.join(root, name + '.log'), 'w');
    const env = { ...process.env, KI_AGENT_DIR: path.join(root, 'agent') };
    const p = spawn(binary, args, { stdio: ['ignore', log, log], env });
    procs.push(p);
    return p;
  };
  if (opts.agentSettings) {
    fs.mkdirSync(path.join(root, 'agent'), { recursive: true, mode: 0o700 });
    fs.writeFileSync(path.join(root, 'agent', 'settings.json'), JSON.stringify(opts.agentSettings), { mode: 0o600 });
  }
  launch('central', ['quickstart', '--dir', path.join(root, 'central'),
    '--gateway-port', String(ports.gateway), '--port', String(ports.ui)]);
  const agentArgs = ['agent-ui', '--dir', path.join(root, 'agent'), '--port', String(ports.agent), '--open-browser=false'];
  if (opts.agent !== false) launch('agent', agentArgs);
  await waitFor(async () => (await get(`http://127.0.0.1:${ports.ui}/healthz`)) === 200, 'central');
  const agentUrl = opts.agent === false ? '' : await waitFor(() => {
    const t = fs.readFileSync(path.join(root, 'agent.log'), 'utf8');
    return t.includes('/#') ? t.trim().split(/\s+/).pop() : '';
  }, 'agent setup url');
  const key = JSON.parse(fs.readFileSync(path.join(root, 'central', 'access.json'), 'utf8')).key;
  const stop = async () => {
    for (const p of [...procs].reverse()) p.kill('SIGTERM');
    await sleep(500);
    for (const p of procs) if (p.exitCode === null) p.kill('SIGKILL');
  };
  return { root, ports, key, agentUrl, binary, stop, uiUrl: `http://127.0.0.1:${ports.ui}`, launch };
}

module.exports = { env, freePort, sleep, waitFor, get, startStack };

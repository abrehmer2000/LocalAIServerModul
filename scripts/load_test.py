#!/usr/bin/env python3
"""Load test for the KI-Basis gateway (stdlib only), with optional mock upstream and gateway start."""
import argparse
import json
import os
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

SHORT = 'Explain in one sentence what a local language model is.'
LONG = 'Summarise the following text in detail. ' + 'Local inference keeps data on premises and avoids third parties. ' * 60


# ---------------------------------------------------------------- mock upstream
class MockState:
    def __init__(self, slots, delay, tokens):
        self.slots, self.delay, self.tokens = slots, delay, tokens
        self.busy, self.lock = 0, threading.Lock()


def make_handler(state):
    class Handler(BaseHTTPRequestHandler):
        protocol_version = 'HTTP/1.1'

        def log_message(self, *a):
            pass

        def _json(self, code, obj):
            data = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Content-Length', str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            if self.path.startswith('/v1/models'):
                self._json(200, {'object': 'list', 'data': [{'id': 'mock-model', 'object': 'model'}]})
            else:
                self._json(200, {'status': 'ok'})

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers.get('Content-Length') or 0)) or b'{}')
            with state.lock:
                full = state.busy >= state.slots
                if not full:
                    state.busy += 1
            if full:
                return self._json(503, {'error': {'message': 'no slot available', 'type': 'unavailable'}})
            try:
                n = min(int(body.get('max_tokens') or state.tokens), state.tokens)
                pt = len(json.dumps(body.get('messages', []))) // 4
                usage = {'prompt_tokens': pt, 'completion_tokens': n, 'total_tokens': pt + n}
                if body.get('stream'):
                    self.send_response(200)
                    self.send_header('Content-Type', 'text/event-stream')
                    self.send_header('Connection', 'close')
                    self.end_headers()
                    for i in range(n):
                        time.sleep(state.delay)
                        chunk = {'object': 'chat.completion.chunk', 'model': 'mock-model',
                                 'choices': [{'index': 0, 'delta': {'content': f'tok{i} '}, 'finish_reason': None}]}
                        self.wfile.write(f'data: {json.dumps(chunk)}\n\n'.encode())
                        self.wfile.flush()
                    last = {'object': 'chat.completion.chunk', 'model': 'mock-model',
                            'choices': [{'index': 0, 'delta': {}, 'finish_reason': 'stop'}], 'usage': usage}
                    self.wfile.write(f'data: {json.dumps(last)}\n\ndata: [DONE]\n\n'.encode())
                    self.wfile.flush()
                    self.close_connection = True
                else:
                    time.sleep(state.delay * n)
                    self._json(200, {'object': 'chat.completion', 'model': 'mock-model', 'usage': usage, 'choices': [
                        {'index': 0, 'message': {'role': 'assistant', 'content': 'tok ' * n}, 'finish_reason': 'stop'}]})
            finally:
                with state.lock:
                    state.busy -= 1
    return Handler


def start_mock(port, slots, delay, tokens):
    srv = ThreadingHTTPServer(('127.0.0.1', port), make_handler(MockState(slots, delay, tokens)))
    srv.daemon_threads = True
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def free_port():
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        return s.getsockname()[1]


# ---------------------------------------------------------------- client
def one_request(base, key, model, idx, long_prompt, stream, max_tokens, timeout):
    body = json.dumps({'model': model, 'stream': stream, 'max_tokens': max_tokens,
                       'messages': [{'role': 'user', 'content': LONG if long_prompt else SHORT}]}).encode()
    req = urllib.request.Request(base + '/v1/chat/completions', data=body, headers={
        'Authorization': 'Bearer ' + key, 'X-User-ID': f'load-user-{idx % 5}',
        'Content-Type': 'application/json'})
    t0 = time.monotonic()
    res = {'status': 0, 'ttft': None, 'total': None, 'tokens': 0}
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            res['status'] = r.status
            if stream:
                chunks, usage = 0, None
                for raw in r:
                    line = raw.decode('utf-8', 'replace').strip()
                    if not line.startswith('data:') or line == 'data: [DONE]':
                        continue
                    try:
                        obj = json.loads(line[5:])
                    except ValueError:
                        continue
                    if obj.get('usage'):
                        usage = obj['usage'].get('completion_tokens')
                    ch = obj.get('choices') or []
                    if ch and (ch[0].get('delta') or {}).get('content'):
                        if res['ttft'] is None:
                            res['ttft'] = time.monotonic() - t0
                        chunks += 1
                res['tokens'] = usage if usage is not None else chunks
            else:
                data = json.loads(r.read())
                res['tokens'] = (data.get('usage') or {}).get('completion_tokens', 0)
    except urllib.error.HTTPError as e:
        res['status'] = e.code
        e.read()
    except Exception:
        res['status'] = -1  # connection error / timeout
    res['total'] = time.monotonic() - t0
    return res


def pct(vals, p):
    if not vals:
        return None
    v = sorted(vals)
    return v[min(len(v) - 1, int(round(p / 100 * (len(v) - 1))))]


def run_level(args, key, conc, base):
    n = args.requests_per_level
    t0 = time.monotonic()
    with ThreadPoolExecutor(max_workers=conc) as ex:
        futs = [ex.submit(one_request, base, key, args.model, i, (i % 100) < args.mix * 100,
                          (i % 100) < args.stream_share * 100, args.max_tokens, args.timeout) for i in range(n)]
        results = [f.result() for f in futs]
    wall = time.monotonic() - t0
    ok = [r for r in results if r['status'] == 200]
    errors = {}
    for r in results:
        if r['status'] != 200:
            errors[str(r['status'])] = errors.get(str(r['status']), 0) + 1
    tokens = sum(r['tokens'] for r in ok)
    ttft = [r['ttft'] for r in ok if r['ttft'] is not None]
    tot = [r['total'] for r in ok]
    return {'concurrency': conc, 'requests': n, 'success': len(ok), 'errors': errors,
            'ttft_p50': pct(ttft, 50), 'ttft_p95': pct(ttft, 95),
            'total_p50': pct(tot, 50), 'total_p95': pct(tot, 95),
            'output_tokens': tokens, 'tokens_per_s': tokens / wall if wall else 0, 'wall_s': wall}


def fmt(v):
    return '-' if v is None else f'{v:.2f}'


def print_table(rows):
    print(f"{'conc':>5} {'req':>4} {'ok':>4} {'errors':<18} {'ttft50':>7} {'ttft95':>7} {'tot50':>7} {'tot95':>7} {'tok/s':>8}")
    for r in rows:
        err = ','.join(f'{k}:{v}' for k, v in sorted(r['errors'].items())) or '-'
        print(f"{r['concurrency']:>5} {r['requests']:>4} {r['success']:>4} {err:<18} {fmt(r['ttft_p50']):>7} "
              f"{fmt(r['ttft_p95']):>7} {fmt(r['total_p50']):>7} {fmt(r['total_p95']):>7} {r['tokens_per_s']:>8.1f}")


def wait_ready(url, proc, timeout=30):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if proc.poll() is not None:
            raise RuntimeError('gateway exited early')
        try:
            with urllib.request.urlopen(url, timeout=2) as r:
                if r.status == 200:
                    return
        except Exception:
            time.sleep(0.2)
    raise TimeoutError(url)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--gateway-url', default='http://127.0.0.1:8080')
    p.add_argument('--api-key-env', default='KI_BASIS_API_KEY')
    p.add_argument('--model', default='chat-local')
    p.add_argument('--concurrency', default='1,8,32,100')
    p.add_argument('--requests-per-level', type=int, default=50)
    p.add_argument('--mix', type=float, default=0.2, help='share of long prompts (0..1)')
    p.add_argument('--stream-share', type=float, default=0.5, help='share of streaming requests (0..1)')
    p.add_argument('--stream', dest='stream_share', action='store_const', const=1.0, help='all requests streaming')
    p.add_argument('--no-stream', dest='stream_share', action='store_const', const=0.0, help='no streaming requests')
    p.add_argument('--max-tokens', type=int, default=32)
    p.add_argument('--timeout', type=float, default=120)
    p.add_argument('--json-out')
    p.add_argument('--fail-on-error', action='store_true', help='exit 1 if any request failed')
    p.add_argument('--max-p95', type=float, metavar='SECONDS', help='exit 1 if any level has total p95 above SECONDS')
    p.add_argument('--mock-backend', type=int, metavar='PORT', help='run a fake upstream on PORT')
    p.add_argument('--mock-slots', type=int, default=2)
    p.add_argument('--mock-token-delay', type=float, default=0.02, help='seconds per token')
    p.add_argument('--mock-tokens', type=int, default=32)
    p.add_argument('--start-gateway', metavar='BIN', help='start gateway BIN with the mock as static node')
    args = p.parse_args()
    exit_code = 0

    key = os.environ.get(args.api_key_env, '')
    base = args.gateway_url.rstrip('/')
    proc, tmp, mock = None, None, None
    try:
        if args.start_gateway and not args.mock_backend:
            args.mock_backend = free_port()
        if args.mock_backend:
            mock = start_mock(args.mock_backend, args.mock_slots, args.mock_token_delay, args.mock_tokens)
            print(f'mock upstream on 127.0.0.1:{args.mock_backend} slots={args.mock_slots} delay={args.mock_token_delay}s')
        if args.start_gateway:
            tmp = tempfile.TemporaryDirectory(prefix='ki-basis-load-')
            root = Path(tmp.name)
            kd = json.loads(subprocess.check_output([args.start_gateway, 'keygen']))
            key, gport = kd['key'], free_port()
            cfg = {'listen': f'127.0.0.1:{gport}', 'database': str(root / 'audit.db'), 'timeout_seconds': 120,
                   'max_body_bytes': 1048576, 'max_output_tokens': 2048,
                   'keys': [{'id': 'load-test', 'sha256': kd['sha256']}],
                   'nodes': [{'id': 'mock-1', 'url': f'http://127.0.0.1:{args.mock_backend}', 'model': args.model,
                              'upstream_model': 'mock-model', 'revision': 'mock', 'capacity': args.mock_slots}]}
            (root / 'config.json').write_text(json.dumps(cfg), encoding='utf-8')
            log = (root / 'gateway.log').open('wb')
            proc = subprocess.Popen([args.start_gateway, 'serve', '--config', str(root / 'config.json')],
                                    stdout=log, stderr=subprocess.STDOUT)
            base = f'http://127.0.0.1:{gport}'
            wait_ready(base + '/healthz', proc)
        elif not key:
            print(f'warning: env var {args.api_key_env} is empty')
        rows = [run_level(args, key, int(c), base) for c in args.concurrency.split(',') if c.strip()]
        print_table(rows)
        if args.fail_on_error and any(r['success'] < r['requests'] for r in rows):
            print('FAIL: some requests failed', file=sys.stderr)
            exit_code = 1
        if args.max_p95 is not None:
            for r in rows:
                if r['total_p95'] is None or r['total_p95'] > args.max_p95:
                    print(f"FAIL: concurrency {r['concurrency']} total p95 {fmt(r['total_p95'])}s > {args.max_p95}s", file=sys.stderr)
                    exit_code = 1
        if args.json_out:
            Path(args.json_out).write_text(json.dumps({'gateway': base, 'model': args.model, 'levels': rows}, indent=2))
    finally:
        if proc:
            proc.terminate()
            try:
                proc.wait(10)
            except subprocess.TimeoutExpired:
                proc.kill()
        if mock:
            mock.shutdown()
        if tmp:
            tmp.cleanup()
    return exit_code


if __name__ == '__main__':
    sys.exit(main())

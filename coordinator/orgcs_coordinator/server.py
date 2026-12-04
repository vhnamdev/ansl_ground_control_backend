"""HTTP server: POST /v1/interpret, /v2/{session,interpret,event,transcribe,mapmerge}, GET /v2/catalog, /healthz. stdlib only."""
import json
import logging
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

from .agent import Agent
from .config import Config
from . import mapmerge
from .interpreter import Interpreter
from .stt import MAX_BYTES, Stt

MAX_BODY = 64 * 1024
_lock = threading.Lock()


def make_handler(interp, cfg, agent=None, stt=None):
    class H(BaseHTTPRequestHandler):
        def _send(self, code, obj):
            body = json.dumps(obj, ensure_ascii=False).encode()
            self.send_response(code)
            self.send_header('Content-Type', 'application/json; charset=utf-8')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            u = urlparse(self.path)
            if u.path == '/healthz':
                return self._send(200, dict(ok=True, nlu=interp.nlu is not None, llm=interp.llm is not None))
            if u.path == '/v2/catalog' and agent is not None:
                return self._send(200, agent.catalog((parse_qs(u.query).get('lang') or ['en'])[0]))
            self._send(404, dict(error='not found'))

        def _json_body(self, limit=MAX_BODY):
            n = int(self.headers.get('Content-Length', 0))
            if n <= 0 or n > limit:
                raise ValueError('bad body size')
            return json.loads(self.rfile.read(n))

        def _transcribe(self, query):
            if stt is None or stt.off:
                return self._send(503, dict(error='speech recognition is off'))
            n = int(self.headers.get('Content-Length', 0))
            if n <= 0:
                return self._send(400, dict(error='audio body required'))
            if n > MAX_BYTES:
                self.rfile.read(min(n, 4 * MAX_BYTES))      # drain (bounded) so the client sees the 413, not a reset
                return self._send(413, dict(error='audio larger than %d bytes' % MAX_BYTES))
            data = self.rfile.read(n)
            try:
                out = stt.transcribe(data, (query.get('lang') or ['auto'])[0])
            except OverflowError as exc:
                return self._send(413, dict(error=str(exc)))
            except ValueError as exc:
                return self._send(400, dict(error=str(exc)))
            except Exception as exc:         # undecodable audio or the model failed to load
                logging.warning('transcribe failed: %r', exc)
                return self._send(503 if stt.model is None else 400, dict(error='could not transcribe: %s' % type(exc).__name__))
            self._send(200, out)          # text only: the client sends it to /v2/interpret itself

        def _mapmerge(self):
            t0 = time.time()
            try:
                req = self._json_body(mapmerge.MAX_BODY)
                out = mapmerge.handle(req)
            except (ValueError, TypeError) as exc:
                return self._send(400, dict(error=str(exc)))
            logging.info('mapmerge %s: score=%.2f overlap=%.2f accepted=%s in %.2fs', [m['robot_id'] for m in req['maps']],
                         out['score'], out['overlap'], out['accepted'], time.time() - t0)
            if cfg.log:      # maps are huge: log the verdict, not the grids
                with _lock, open(cfg.log, 'a', encoding='utf-8') as f:
                    f.write(json.dumps(dict(ts=time.time(), request=dict(path='/v2/mapmerge', robots=[r['robot_id'] for r in out['robots']]),
                                            response={k: out[k] for k in ('transform', 'score', 'overlap', 'accepted', 'message')}),
                                       ensure_ascii=False) + '\n')
            self._send(200, out)

        def do_POST(self):
            u = urlparse(self.path)
            v2 = {'/v2/session': 'create_session', '/v2/interpret': 'interpret', '/v2/event': 'event'}
            if u.path == '/v2/transcribe':
                return self._transcribe(parse_qs(u.query))
            if u.path == '/v2/mapmerge':
                return self._mapmerge()
            if u.path in v2 and agent is not None:
                fn = getattr(agent, v2[u.path])
            elif u.path == '/v1/interpret':
                fn = interp.interpret
            else:
                return self._send(404, dict(error='not found'))
            try:
                req = self._json_body()
                out = fn(req)
            except KeyError:
                return self._send(404, dict(error='unknown session'))
            except (ValueError, TypeError) as exc:      # JSONDecodeError is a ValueError
                return self._send(400, dict(error=str(exc)))
            if cfg.log:
                with _lock, open(cfg.log, 'a', encoding='utf-8') as f:
                    f.write(json.dumps(dict(ts=time.time(), request=req, response=out), ensure_ascii=False) + '\n')
            self._send(200, out)

        def log_message(self, *a):
            pass
    return H


def serve(cfg=None, interp=None, agent=None, stt=None):
    cfg = cfg or Config.from_env()
    interp = interp or Interpreter(cfg)
    agent = agent or Agent(cfg, interp)
    stt = stt or Stt(cfg)
    host, _, port = cfg.addr.rpartition(':')
    return ThreadingHTTPServer((host, int(port)), make_handler(interp, cfg, agent, stt))


def main():
    logging.basicConfig(level=logging.INFO)
    srv = serve()
    logging.info('orgcs-coordinator listening on %s:%s', *srv.server_address)
    srv.serve_forever()

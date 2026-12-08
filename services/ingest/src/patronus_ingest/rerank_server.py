"""Standalone rerank microservice — serves POST /api/rerank using patronus_ingest.rerank.

BUSINESS PURPOSE: on the Go-native deployment the full worker (LanceDB) is not running, but Stage-2 reranking
(spike 16) still needs a torch-enabled endpoint on the worker port. This is that endpoint, and nothing else:
same JSON contract + shared-secret auth as the worker's /api/rerank, so the gateway (PATRONUS_WORKER_ENDPOINT
-> /api/rerank) uses it identically. Run it with a torch-enabled venv. Threaded + warmed; concurrency safety
lives in rerank.py (the single-device lock + bounded semaphore).
CRITICALITY: MED (retrieval quality when reranking is on). DEPENDS ON: rerank.py + torch/sentence_transformers.
"""

from __future__ import annotations

import hmac
import importlib.util
import json
import os
import pathlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

# Load the self-contained reranker module directly (no package __init__, which pulls LanceDB), so this runs in a
# minimal torch venv that need not carry the ingest worker's dependencies.
_spec = importlib.util.spec_from_file_location(
    "rerank", pathlib.Path(__file__).resolve().parent / "rerank.py"
)
assert _spec is not None and _spec.loader is not None
_rerank = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_rerank)

# Loopback by default (spike_29): the gateway calls this at 127.0.0.1:8899, so the rerank worker must NOT be
# LAN-reachable. Set CHAT_HOST=0.0.0.0 explicitly only if a remote gateway must reach it (then front it with auth).
HOST = os.environ.get("CHAT_HOST", "127.0.0.1")
PORT = int(os.environ.get("CHAT_PORT", "8899"))
TOKEN = os.environ.get("WORKER_AUTH_TOKEN", "")
AUTH_HEADER = "X-Patronus-Worker-Token"


class Handler(BaseHTTPRequestHandler):
    def _send(self, body: bytes, status: int = 200) -> None:
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args) -> None:  # quiet: no per-request stderr spam
        pass

    def do_GET(self) -> None:
        if self.path == "/healthz":
            self._send(b'{"status":"ok","service":"patronus-rerank"}')
        else:
            self.send_error(404, "Not found")

    def do_POST(self) -> None:
        if self.path != "/api/rerank":
            self.send_error(404, "Not found")
            return
        if TOKEN and not hmac.compare_digest(self.headers.get(AUTH_HEADER, ""), TOKEN):
            self.send_error(401, "Unauthorized")
            return
        length = int(self.headers.get("Content-Length", 0))
        try:
            payload = json.loads(self.rfile.read(length).decode("utf-8") or "{}")
        except (ValueError, UnicodeDecodeError):
            self.send_error(400, "bad json")
            return
        query = (
            str(payload.get("query", "")).strip() if isinstance(payload, dict) else ""
        )
        pool = payload.get("pool", []) if isinstance(payload, dict) else []
        if not query or not isinstance(pool, list):
            self.send_error(400, "query and pool[] required")
            return
        pool = [p for p in pool if isinstance(p, dict) and p.get("id")][:200]
        print(
            f"rerank: {len(pool)} candidates", flush=True
        )  # structural only (count, never query/text)
        try:
            ranked = _rerank.rerank_ids(query, pool)
        except Exception as exc:  # noqa: BLE001 - fail closed on ANY reranker fault so the gateway falls back
            self._send(json.dumps({"error": str(exc)}).encode("utf-8"), 503)
            return
        self._send(json.dumps({"ranked": ranked}).encode("utf-8"))


def main() -> None:
    _rerank.load()  # construct + warm the model before accepting traffic (cold start off the request path)
    print(
        f"patronus rerank service → http://{HOST}:{PORT}/api/rerank  (Ctrl-C to stop)",
        flush=True,
    )
    ThreadingHTTPServer((HOST, PORT), Handler).serve_forever()


if __name__ == "__main__":
    main()

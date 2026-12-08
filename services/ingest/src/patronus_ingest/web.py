"""Chat test UI for evaluating LLM responses over the corpus.

BUSINESS PURPOSE: a quick way to poke the RAG assistant (retrieve -> guardrails ->
ornith -> grounded answer) and see the answer, citations, AND what was retrieved, so
response quality over the training data can be judged. Runs inside the ingest container
(has LanceDB + reaches Ollama). This is a TEST harness, NOT the production Chat UI
(React, per Docs/adr/0003 & the two-surface design).
"""

from __future__ import annotations

import hmac
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlparse

from . import store
from .rag import answer, answer_stream, disclose, doc_source_path
from .reingest import ReingestJob

HOST = os.environ.get("CHAT_HOST", "0.0.0.0")
PORT = int(os.environ.get("CHAT_PORT", "8899"))
DB = os.environ.get("LANCE_DB", store.DEFAULT_DB_PATH)
STATIC = Path(__file__).resolve().parent / "static"

# Default retrieval scope when a request omits `deep_search`. Retrieval is case-scoped by default (the
# original fast path), but a document-only corpus has no cases to match — so DEEP_SEARCH_DEFAULT=1 lets a
# deployment whose corpus is documents search them without every request having to opt in.
DEEP_SEARCH_DEFAULT = os.environ.get("DEEP_SEARCH_DEFAULT", "").strip().lower() in (
    "1",
    "true",
    "yes",
)

# Figure image assets (cleaner output) served read-only to render inline with answers. Local-only.
ASSETS_DIR = Path(
    os.environ.get("ASSETS_DIR", "services/mika_cleaner/artifacts/assets")
).resolve()
_IMAGE_TYPES = {
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
    ".gif": "image/gif",
    ".webp": "image/webp",
}

# Original source documents, served read-only so the FSE can view/download a cited document. The file is
# resolved by doc_id (never a client path) and MUST live under DOCS_ROOT — the local, single-user corpus
# source. PDFs render inline; other office formats download.
DOCS_ROOT = Path(os.environ.get("DOCS_ROOT", "Mika/Documents")).resolve()
_DOC_TYPES = {
    ".pdf": "application/pdf",
    ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    ".doc": "application/msword",
    ".rtf": "application/rtf",
    ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    ".xls": "application/vnd.ms-excel",
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
}

# Shared secret authenticating the gateway to this worker (matches the gateway's
# PATRONUS_WORKER_AUTH_TOKEN / X-Patronus-Worker-Token). Empty = no auth (single-host dev); when
# set, unauthenticated /api/ask* calls are rejected so no other local process can drive the worker.
WORKER_AUTH_TOKEN = os.environ.get("WORKER_AUTH_TOKEN", "")
WORKER_AUTH_HEADER = "X-Patronus-Worker-Token"

# Single-slot re-ingest supervisor for the admin Document-Cleaner panel: re-ingests the cleaned Markdown
# in the artifacts dir (ASSETS_DIR.parent) into the corpus DB, so newly-described figures surface. One
# shared instance per process — the whole point is that a second trigger sees the first still running.
REINGEST = ReingestJob(ASSETS_DIR.parent, DB)


class ChatHandler(BaseHTTPRequestHandler):
    def _send(self, body: bytes, content_type: str, status: int = 200) -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self) -> None:
        if self.path in ("/", "/index.html"):
            self._send((STATIC / "chat.html").read_bytes(), "text/html; charset=utf-8")
        elif self.path.startswith("/api/asset?"):
            self._serve_asset(parse_qs(urlparse(self.path).query).get("name", [""])[0])
        elif self.path.startswith("/api/document?"):
            self._serve_document(
                parse_qs(urlparse(self.path).query).get("ref", [""])[0]
            )
        elif self.path == "/api/corpus":
            self._corpus_stats()
        elif self.path == "/api/reingest/status":
            self._send(
                json.dumps(REINGEST.status()).encode("utf-8"), "application/json"
            )
        elif self.path.startswith("/api/reingest/logs"):
            self._reingest_logs(
                parse_qs(urlparse(self.path).query).get("after", ["0"])[0]
            )
        else:
            self.send_error(404, "Not found")

    def _reingest_logs(self, after: str) -> None:
        """Streamed progress lines of the current/last re-ingest with absolute index >= `after`, plus the
        new cursor. The admin console polls this with its last cursor to render live progress."""
        try:
            cursor = max(0, int(after))
        except ValueError:
            cursor = 0
        self._send(
            json.dumps(REINGEST.logs_since(cursor)).encode("utf-8"), "application/json"
        )

    def _corpus_stats(self) -> None:
        """Corpus overview for the admin Document-Cleaner panel: document/chunk/figure/case counts from the
        LanceDB corpus, plus describe progress (unique images the vision pass has described, from the
        cleaner's hash cache). Content-free: counts only, no document text."""
        stats: dict[str, Any] = store.corpus_stats(store.connect(DB))
        described = 0
        try:
            described = len(
                json.loads(
                    (ASSETS_DIR.parent / ".vision_cache.json").read_text(
                        encoding="utf-8"
                    )
                )
            )
        except (OSError, json.JSONDecodeError):
            described = 0
        stats["described"] = described
        self._send(json.dumps(stats).encode("utf-8"), "application/json")

    def _serve_asset(self, name: str) -> None:
        """Serve a figure image by filename from ASSETS_DIR. Path-safe: basename only (no traversal),
        must resolve directly under ASSETS_DIR, and only known raster types — so a crafted `name` can
        never read outside the assets directory."""
        safe = Path(name).name  # strip any directory components
        ctype = _IMAGE_TYPES.get(Path(safe).suffix.lower())
        target = (ASSETS_DIR / safe).resolve()
        if not ctype or target.parent != ASSETS_DIR or not target.is_file():
            self.send_error(404, "Not found")
            return
        self._send(target.read_bytes(), ctype)

    def _serve_document(self, ref: str) -> None:
        """Serve the ORIGINAL source file of a cited document, resolved by doc_id (never a client path):
        doc_id -> corpus uri -> sidecar source_path -> file. Path-safe: the resolved file MUST live under
        DOCS_ROOT and match a known office/pdf type, so nothing outside the corpus source can be read.
        PDFs render inline; other formats download."""
        ref = ref.strip()
        if not ref or len(ref) > 160 or "'" in ref or "\\" in ref:
            self.send_error(404, "Not found")
            return
        rows = store.get_doc(store.connect(DB), ref)
        source = (
            doc_source_path(str(next((r.get("uri") for r in rows if r.get("uri")), "")))
            if rows
            else ""
        )
        if not source:
            self.send_error(404, "Not found")
            return
        target = Path(source).resolve()
        ctype = _DOC_TYPES.get(target.suffix.lower())
        if not ctype or DOCS_ROOT not in target.parents or not target.is_file():
            self.send_error(404, "Not found")
            return
        data = target.read_bytes()
        disposition = "inline" if target.suffix.lower() == ".pdf" else "attachment"
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header(
            "Content-Disposition", f'{disposition}; filename="{target.name}"'
        )
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self) -> None:
        if self.path not in (
            "/api/ask",
            "/api/ask/stream",
            "/api/entity",
            "/api/reingest",
            "/api/rerank",
        ):
            self.send_error(404, "Not found")
            return
        if not self._authorized():
            self.send_error(401, "Unauthorized")
            return
        if self.path == "/api/ask":
            self._ask()
        elif self.path == "/api/ask/stream":
            self._ask_stream()
        elif self.path == "/api/reingest":
            self._reingest()
        elif self.path == "/api/rerank":
            self._rerank()
        else:
            self._entity()

    def _rerank(self) -> None:
        """Stage 2 of hierarchical retrieval (spike 16): score a candidate pool against the query with the
        cross-encoder and return it best-first. Body: {query: str, pool: [{id, text}]}; returns
        {ranked: [{id, score}]}. The reranker (torch + sentence_transformers) is imported LAZILY on the first
        call, so the worker carries the ML dependency only when reranking is actually enabled; if it is
        missing or errors, the endpoint fails closed with 503 and the gateway keeps the un-reranked order."""
        payload = self._read_json()
        query = str(payload.get("query", "")).strip()
        pool = payload.get("pool", [])
        if not query or not isinstance(pool, list):
            self.send_error(400, "query and pool[] required")
            return
        pool = [p for p in pool if isinstance(p, dict) and p.get("id")][
            :200
        ]  # bound the forward pass
        try:
            from . import rerank

            ranked = rerank.rerank_ids(query, pool)
        except Exception as exc:  # noqa: BLE001 - fail CLOSED on ANY reranker fault (missing torch, load or
            self.send_error(
                503, f"reranker unavailable: {exc}"
            )  # inference error) so the gateway falls back
            return
        self._send(
            json.dumps({"ranked": ranked}).encode("utf-8"), "application/json", 200
        )

    def _reingest(self) -> None:
        """Trigger a re-ingest of the cleaned corpus (surfaces newly-described figures). Single-slot: a
        202 means a job started; a 409 means one is already running. The body echoes {started, reason}."""
        started, reason = REINGEST.start()
        self._send(
            json.dumps({"started": started, "reason": reason}).encode("utf-8"),
            "application/json",
            202 if started else 409,
        )

    def _authorized(self) -> bool:
        """CRITICALITY: gateway->worker trust boundary. When a shared secret is configured, only a
        request carrying the matching header may drive retrieval/generation (constant-time compare)."""
        if not WORKER_AUTH_TOKEN:
            return True
        presented = self.headers.get(WORKER_AUTH_HEADER, "")
        return hmac.compare_digest(presented, WORKER_AUTH_TOKEN)

    def _read_json(self) -> dict[str, Any]:
        length = int(self.headers.get("Content-Length", 0))
        parsed = json.loads(self.rfile.read(length).decode("utf-8") or "{}")
        return parsed if isinstance(parsed, dict) else {}

    def _read_query(self) -> tuple[str, int, bool]:
        payload = self._read_json()
        return (
            (payload.get("question") or "").strip(),
            int(payload.get("k") or 5),
            bool(payload.get("deep_search", DEEP_SEARCH_DEFAULT)),
        )

    def _ask(self) -> None:
        """Non-streaming answer (retained for the test UI + non-streaming gateway path)."""
        question, top_k, deep = self._read_query()
        result: dict[str, Any]
        try:
            result = answer(question, DB, top_k, deep_search=deep)
        except Exception as exc:  # noqa: BLE001 — surface any backend error in the UI
            result = {
                "answer": f"Backend error: {exc}",
                "refused": True,
                "reason": "error",
                "citations": [],
                "retrieved": [],
            }
        self._send(json.dumps(result).encode("utf-8"), "application/json")

    def _ask_stream(self) -> None:
        """Server-sent-events stream of scrubbed answer deltas + a final citations event."""
        question, top_k, deep = self._read_query()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.end_headers()
        try:
            for event in answer_stream(question, DB, top_k, deep_search=deep):
                self._sse(event["type"], event)
        except Exception as exc:  # noqa: BLE001 — surface any backend error as an SSE error event
            self._sse("error", {"type": "error", "message": str(exc)})

    def _entity(self) -> None:
        """Right-panel disclosure for a clicked entity (butler UI, Phase 1: cases). Fail-closed:
        an unknown/unsupported entity is a 404, never a fabricated panel; the gateway sanitizes."""
        payload = self._read_json()
        entity_type = str(payload.get("type") or "")
        ref = str(payload.get("ref") or "")
        try:
            data = disclose(entity_type, ref, DB)
        except Exception as exc:  # noqa: BLE001 — fail closed; gateway sanitizes, never leak internals
            self._send(
                json.dumps(
                    {"error": "disclosure_failed", "detail": str(exc)[:200]}
                ).encode(),
                "application/json",
                500,
            )
            return
        if data is None:
            self._send(
                json.dumps({"error": "not_found"}).encode(), "application/json", 404
            )
            return
        self._send(json.dumps(data).encode(), "application/json")

    def _sse(self, event: str, data: dict[str, Any]) -> None:
        self.wfile.write(f"event: {event}\n".encode())
        self.wfile.write(f"data: {json.dumps(data)}\n\n".encode())
        self.wfile.flush()

    def log_message(self, *_args: Any) -> None:
        """Silence request logging (answers can echo query text)."""


def serve() -> None:
    STATIC.mkdir(exist_ok=True)
    print(f"Patronus chat test UI → http://localhost:{PORT}  (Ctrl-C to stop)")
    ThreadingHTTPServer((HOST, PORT), ChatHandler).serve_forever()

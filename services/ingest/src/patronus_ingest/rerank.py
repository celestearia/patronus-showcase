"""Cross-encoder reranker — Stage 2 of hierarchical retrieval (spike 16), optimised + concurrency-safe.

BUSINESS PURPOSE: the Go gateway routes a query to a small candidate pool, then calls this to rerank the
(query, passage) pairs with a cross-encoder — the step that lifts a buried procedure chunk into the top-5
(spike 16: fused top-5 recall 0.82 -> 1.73). Spike 08 established the runtime: torch-MPS ~19ms, ONNX refuted.
CRITICALITY: MED (retrieval quality; on the request path when enabled). DEPENDS ON: sentence_transformers +
torch (MPS on Apple Silicon).

OPTIMISATION
  - Model loaded ONCE (module singleton) and WARMED at startup, so the first real request is not slow.
  - One BATCHED forward pass per request (batch_size), not a call per pair.
  - Passages truncated at the tokenizer (max_length) so a long chunk cannot blow up compute.
  - Scoring runs under no_grad (CrossEncoder.predict) — no autograd graph is built.

CONCURRENCY (the worker is a ThreadingHTTPServer; the clarify prefetch fires N chats at once, so N rerank
calls can land together)
  - MPS is a SINGLE device and torch forward passes are NOT safe to interleave across threads, so inference is
    serialised by a lock. The GPU serialises anyway, so the lock costs nothing in throughput — it only prevents
    kernel interleaving / corruption under the concurrent prefetch.
  - A bounded semaphore caps in-flight requests so a burst cannot pile up threads or exhaust memory; excess
    callers wait rather than over-subscribe the device.
  - Cross-request micro-batching (coalescing several waiting requests into one forward pass) is deliberately
    NOT built: at single-FSE QPS there is nothing to coalesce, and per-request batching already saturates the
    one GPU. The lock/semaphore structure leaves room to add it if load ever justifies it.
"""

from __future__ import annotations

import os
import threading
from collections.abc import Sequence

_MODEL_NAME = os.environ.get("RERANK_MODEL", "cross-encoder/ms-marco-MiniLM-L-6-v2")
_MAX_LEN = int(os.environ.get("RERANK_MAX_LEN", "512"))
_BATCH = int(os.environ.get("RERANK_BATCH", "32"))
_MAX_INFLIGHT = int(os.environ.get("RERANK_MAX_INFLIGHT", "8"))

_infer_lock = (
    threading.Lock()
)  # serialises the GPU forward pass (MPS not concurrent-safe)
_inflight = threading.BoundedSemaphore(
    _MAX_INFLIGHT
)  # bounds queued requests under a burst
_model = None
_load_lock = threading.Lock()  # guards the one-time model construction


def _device() -> str:
    import torch

    if torch.backends.mps.is_available():
        return "mps"
    if torch.cuda.is_available():
        return "cuda"
    return "cpu"


def load():
    """Construct + warm the cross-encoder once (idempotent, thread-safe). Returns the model."""
    global _model
    if _model is not None:
        return _model
    with _load_lock:
        if _model is None:  # re-check inside the lock
            from sentence_transformers import CrossEncoder

            model = CrossEncoder(_MODEL_NAME, max_length=_MAX_LEN, device=_device())
            with (
                _infer_lock
            ):  # warm: trigger lazy graph/kernel init off the request path
                model.predict(
                    [("warm up", "warm up the reranker model")],
                    batch_size=1,
                    show_progress_bar=False,
                )
            _model = model
    return _model


def rerank(query: str, passages: Sequence[str]) -> list[float]:
    """Score each passage against the query with the cross-encoder. Returns scores aligned to `passages`
    (higher = more relevant). Thread-safe and batched; an empty pool returns []."""
    if not passages:
        return []
    model = load()
    pairs = [(query, p or "") for p in passages]
    # Bound concurrent callers (semaphore), then serialise the single MPS device (lock): one forward pass at a
    # time, so the clarify prefetch's concurrent rerank calls queue instead of interleaving kernels.
    with _inflight, _infer_lock:
        scores = model.predict(pairs, batch_size=_BATCH, show_progress_bar=False)
    return [float(s) for s in scores]


def rerank_ids(query: str, pool: Sequence[dict]) -> list[dict]:
    """Convenience: pool is [{'id':..., 'text':...}]; returns [{'id':..., 'score':...}] sorted best-first."""
    scores = rerank(query, [p.get("text", "") for p in pool])
    ranked = [{"id": p["id"], "score": s} for p, s in zip(pool, scores)]
    ranked.sort(key=lambda r: r["score"], reverse=True)
    return ranked

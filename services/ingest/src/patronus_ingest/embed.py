"""Embeddings.

BUSINESS PURPOSE: turn chunk text into vectors via Ollama. The shipped embedder is
qwen3-embedding:0.6b (spike 26); Docs/infrastructure/embeddings-model.md is the SUPERSEDED bge-m3
record, kept as history, not as the current choice. There is deliberately no default model -- see
EMBED_MODEL below. A deterministic hash backend exists ONLY to exercise the pipeline wiring without a
model — it is not semantic and must not be used in production.
CRITICALITY: HIGH. CONFIG via env: OLLAMA_URL, EMBED_MODEL (required), EMBED_BACKEND.
"""

from __future__ import annotations

import concurrent.futures
import hashlib
import json
import math
import os
import urllib.request

OLLAMA_URL = os.environ.get("OLLAMA_URL", "http://localhost:11434")
# EMBED_MODEL has NO fallback ON PURPOSE. bge-m3 used to be the default, and because bge-m3 and
# qwen3-embedding:0.6b are BOTH 1024-dim while LanceDB records no per-row embedder, an unset
# EMBED_MODEL silently wrote vectors from the wrong latent space into a table nothing downstream
# could detect it in -- which is what faked the spike_29 retrieval collapse. Guessing an embedder is
# unrecoverable, so the ollama path refuses instead (the stance export-snapshot already takes).
EMBED_MODEL = os.environ.get("EMBED_MODEL", "")
EMBED_BACKEND = os.environ.get("EMBED_BACKEND", "ollama")  # "ollama" | "hash"
HASH_DIM = 256
# Embedding is I/O-bound (waiting on Ollama), so it parallelizes despite the GIL. /api/embed takes an
# array of inputs (one round-trip per BATCH, not per chunk); a small thread pool runs several batches at
# once so the GPU stays fed. Tunable via env; these match the Go ingest handler.
EMBED_BATCH = int(os.environ.get("EMBED_BATCH", "24"))
EMBED_CONCURRENCY = int(os.environ.get("EMBED_CONCURRENCY", "6"))


def embed_texts(texts: list[str], backend: str | None = None) -> list[list[float]]:
    """Embed a list of texts with the selected backend (order-preserving)."""
    backend = backend or EMBED_BACKEND
    if not texts:
        return []
    if backend == "hash":
        return [_hash_embed(t) for t in texts]
    if backend == "ollama":
        return _ollama_embed_all(texts)
    raise ValueError(f"Unknown embed backend: {backend}")


def _ollama_embed_all(
    texts: list[str], batch_size: int | None = None, workers: int | None = None
) -> list[list[float]]:
    """Embed via Ollama /api/embed in concurrent batches. Order-preserving (each batch writes its own
    result slot); the first failing batch raises so a partial corpus never gets written (fail closed)."""
    batch_size = batch_size or EMBED_BATCH
    workers = workers or EMBED_CONCURRENCY
    batches = [texts[i : i + batch_size] for i in range(0, len(texts), batch_size)]
    results: list[list[list[float]]] = [[] for _ in batches]
    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        future_to_index = {
            pool.submit(_ollama_embed_batch, b): i for i, b in enumerate(batches)
        }
        for future in concurrent.futures.as_completed(future_to_index):
            results[future_to_index[future]] = future.result()
    return [vector for batch in results for vector in batch]


def _ollama_embed_batch(texts: list[str]) -> list[list[float]]:
    """One Ollama /api/embed call for a batch of texts; returns vectors in input order.

    Refuses an unset EMBED_MODEL rather than letting Ollama pick: a wrong embedder writes vectors from
    another latent space into the corpus, and NOTHING downstream can detect it -- LanceDB records no
    per-row embedder and the candidate models are both 1024-dim, so retrieval only degrades quietly
    (spike_29 §9.8). _ollama_embed_all propagates the first failing batch, so this still fails closed.
    """
    if not EMBED_MODEL.strip():
        raise RuntimeError(
            "EMBED_MODEL is not set: refusing to guess an embedder (the corpus is built with "
            "'qwen3-embedding:0.6b'). A wrong embedder corrupts the corpus undetectably: no per-row "
            "embedder is recorded and the candidate models share a dimension."
        )
    payload = json.dumps(
        {"model": EMBED_MODEL, "input": texts, "keep_alive": "30m"}
    ).encode("utf-8")
    request = urllib.request.Request(
        f"{OLLAMA_URL}/api/embed",
        data=payload,
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=300) as response:
        embeddings = json.loads(response.read())["embeddings"]
    if len(embeddings) != len(texts):
        raise RuntimeError(
            f"Ollama returned {len(embeddings)} embeddings for {len(texts)} inputs"
        )
    return embeddings


def _hash_embed(text: str, dim: int = HASH_DIM) -> list[float]:
    """Deterministic bag-of-words stand-in. NOT semantic — wiring tests only."""
    vector = [0.0] * dim
    for position, token in enumerate(text.lower().split()):
        bucket = int(hashlib.md5(token.encode()).hexdigest(), 16) % dim
        vector[bucket] += 1.0 / (1 + position % 32)
    norm = math.sqrt(sum(v * v for v in vector)) or 1.0
    return [v / norm for v in vector]

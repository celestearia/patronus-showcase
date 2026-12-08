"""Concurrent batched embedding: order must survive out-of-order batch completion, and a failed batch
must abort (fail closed) — a mis-ordered or partial vector list would silently corrupt the corpus."""

from __future__ import annotations

import pytest
from patronus_ingest import embed


def test_ollama_embed_all_preserves_order_across_concurrent_batches(monkeypatch):
    # fake batch embedder: return a 1-dim vector encoding each text's integer value.
    def fake_batch(texts: list[str]) -> list[list[float]]:
        return [[float(int(t))] for t in texts]

    monkeypatch.setattr(embed, "_ollama_embed_batch", fake_batch)
    texts = [str(i) for i in range(103)]  # not a multiple of the batch size
    out = embed._ollama_embed_all(texts, batch_size=7, workers=4)
    assert [int(v[0]) for v in out] == list(range(103)), (
        "order must be preserved across batches"
    )


def test_ollama_embed_all_fails_closed_on_batch_error(monkeypatch):
    def fake_batch(texts: list[str]) -> list[list[float]]:
        if "13" in texts:
            raise RuntimeError("ollama down")
        return [[0.0] for _ in texts]

    monkeypatch.setattr(embed, "_ollama_embed_batch", fake_batch)
    with pytest.raises(RuntimeError):
        embed._ollama_embed_all([str(i) for i in range(40)], batch_size=4, workers=3)


def test_embed_texts_empty_is_noop():
    assert embed.embed_texts([], backend="ollama") == []
    assert embed.embed_texts([], backend="hash") == []

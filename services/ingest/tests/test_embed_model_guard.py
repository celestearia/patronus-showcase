"""The embedder refuses to guess a model, and the guard sits at the point of use.

BUSINESS PURPOSE: EMBED_MODEL used to default to "bge-m3" while the corpus is qwen3-embedded. Both
models are 1024-dim and nothing records a per-row embedder, so a wrong one wrote vectors from another
latent space with no downstream check able to notice -- retrieval just degraded (spike_29 s9.8).
CRITICALITY: HIGH -- silent corpus corruption.
"""

from __future__ import annotations

import pytest
from patronus_ingest import embed


@pytest.mark.parametrize("blank", ["", "   ", "\t\n"])
def test_ollama_embed_batch_refuses_a_blank_model_without_calling_ollama(
    monkeypatch, blank
):
    """Both halves matter: the raise, and that no request left the process. Reaching Ollama with no
    model lets IT choose, which is the silent corruption being guarded."""
    calls: list[object] = []

    def exploding_urlopen(*args, **kwargs):  # pragma: no cover - must never run
        calls.append(args)
        raise AssertionError("urlopen must not be reached without a model")

    monkeypatch.setattr(embed, "EMBED_MODEL", blank)
    monkeypatch.setattr(embed.urllib.request, "urlopen", exploding_urlopen)

    with pytest.raises(RuntimeError, match="refusing to guess"):
        embed._ollama_embed_batch(["a chunk of text"])
    assert calls == [], "an unset EMBED_MODEL must never reach Ollama"


def test_hash_backend_still_works_without_a_model(monkeypatch):
    """The hash backend is non-semantic pipeline wiring and needs no model, so the guard must not
    block it -- otherwise every model-free test is forced to invent an embedder."""
    monkeypatch.setattr(embed, "EMBED_MODEL", "")
    vectors = embed.embed_texts(["one", "two"], backend="hash")
    assert len(vectors) == 2
    assert len(vectors[0]) == embed.HASH_DIM


def test_a_configured_model_is_sent_verbatim(monkeypatch):
    """Positive control: a guard that rejected EVERY model would pass the tests above."""
    sent: dict[str, object] = {}

    class FakeResponse:
        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

        def read(self):
            return b'{"embeddings":[[1.0,0.0,0.0]]}'

    def capturing_urlopen(request, timeout=None):
        sent["body"] = request.data.decode("utf-8")
        return FakeResponse()

    monkeypatch.setattr(embed, "EMBED_MODEL", "qwen3-embedding:0.6b")
    monkeypatch.setattr(embed.urllib.request, "urlopen", capturing_urlopen)

    vectors = embed._ollama_embed_batch(["text"])
    assert vectors == [[1.0, 0.0, 0.0]]
    assert '"qwen3-embedding:0.6b"' in str(sent["body"])


def test_ollama_embed_all_still_orders_batches_without_touching_the_model(monkeypatch):
    """The guard belongs at the POINT OF USE, not in the batching helper. Putting it in
    _ollama_embed_all broke this ordering test and made the fail-closed test pass for the WRONG
    reason (the guard raised, not the batch). This pins the guard's placement."""
    monkeypatch.setattr(embed, "EMBED_MODEL", "")
    monkeypatch.setattr(
        embed, "_ollama_embed_batch", lambda texts: [[float(int(t))] for t in texts]
    )
    out = embed._ollama_embed_all([str(i) for i in range(23)], batch_size=5, workers=3)
    assert [int(v[0]) for v in out] == list(range(23))

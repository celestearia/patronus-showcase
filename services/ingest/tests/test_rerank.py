"""Dunk test for the cross-encoder reranker (patronus_ingest.rerank): correctness, boundaries, and — the point
of the module — CONCURRENCY safety. Requires torch + sentence_transformers (skips otherwise), so run it with a
torch-enabled venv, e.g. the spike_08 one:
    PYTHONPATH=services/ingest/src/patronus_ingest \
      Docs/spikes/spike_08_reranker_runtime/.venv-spike/bin/python -m pytest services/ingest/tests/test_rerank.py -q
"""

from __future__ import annotations

import concurrent.futures as cf
import importlib.util
import pathlib

import pytest

_HERE = pathlib.Path(__file__).resolve()
_MOD = _HERE.parents[1] / "src" / "patronus_ingest" / "rerank.py"

# Import rerank.py directly (self-contained leaf module) to avoid the package __init__'s LanceDB imports.
spec = importlib.util.spec_from_file_location("rerank_under_test", _MOD)
rr = importlib.util.module_from_spec(spec)
try:
    spec.loader.exec_module(
        rr
    )  # module import is cheap; torch loads lazily on first load()
    import sentence_transformers  # noqa: F401  (presence check)
    import torch  # noqa: F401

    _HAVE = True
except Exception:  # noqa: BLE001 - any import failure means this venv can't run the reranker; skip the module
    _HAVE = False

pytestmark = pytest.mark.skipif(
    not _HAVE, reason="torch / sentence_transformers not installed in this venv"
)

Q = "how do I change the clock on the instrument"
RELEVANT = "Navigate to System Administration, select Time, and adjust the Windows Date and Time settings."
IRRELEVANT = "Discharge the high-voltage capacitor bank before servicing the electroporation chamber."


def test_ranks_relevant_above_irrelevant():
    scores = rr.rerank(Q, [IRRELEVANT, RELEVANT])
    assert len(scores) == 2
    assert scores[1] > scores[0]  # the clock passage outscores the capacitor one


def test_empty_pool_returns_empty():
    assert rr.rerank(Q, []) == []


def test_scores_align_to_input_order():
    passages = [RELEVANT, IRRELEVANT, RELEVANT]
    scores = rr.rerank(Q, passages)
    assert len(scores) == 3
    assert scores[0] == pytest.approx(
        scores[2], abs=1e-4
    )  # identical passages -> identical scores


def test_rerank_ids_sorts_best_first():
    pool = [{"id": "bad", "text": IRRELEVANT}, {"id": "good", "text": RELEVANT}]
    ranked = rr.rerank_ids(Q, pool)
    assert [r["id"] for r in ranked] == ["good", "bad"]
    assert ranked[0]["score"] >= ranked[1]["score"]


def test_concurrent_calls_match_serial_baseline():
    """The core guarantee: N threads hammering the single MPS model concurrently must produce the SAME scores
    as a serial baseline — proof the lock prevents kernel interleaving / corruption under the clarify prefetch."""
    passages = [
        RELEVANT,
        IRRELEVANT,
        "Power up the instrument and confirm the self-test passes.",
        "Export the run data to a USB drive from the results screen.",
    ]
    serial = rr.rerank(Q, passages)  # baseline (also warms the model)

    def one(_):
        return rr.rerank(Q, passages)

    with cf.ThreadPoolExecutor(max_workers=16) as ex:
        results = list(
            ex.map(one, range(64))
        )  # 64 concurrent rerank calls across 16 threads

    for r in results:
        assert len(r) == len(passages)
        for a, b in zip(r, serial):
            assert a == pytest.approx(
                b, abs=1e-3
            )  # deterministic under concurrency (no corruption)


def test_bounded_inflight_semaphore_is_positive():
    # a sanity guard on the concurrency bound (must admit at least one, never negative)
    assert rr._MAX_INFLIGHT >= 1

"""Brutal tests for the with/without-context benchmark harness (bench.py).

No Ollama / LanceDB: the retrieval, generation, grounding, and judge seams are stubbed, so these probe
the harness's own logic — judge parsing, score clamping, throughput div-by-zero, error isolation,
position-swap de-mapping, aggregation over refused/errored rows, and the content-free report guarantee.
"""

from __future__ import annotations

import urllib.error

import pytest
from patronus_ingest import bench
from patronus_ingest.bench import (
    Stage,
    _aggregate,
    _clamp_score,
    _confidence,
    _demap_judge,
    _parse_judge,
    _side_aggregate,
    answers_dump,
    format_report,
)

# --- judge parsing -------------------------------------------------------------------------------


class TestParseJudge:
    def test_clean_json(self) -> None:
        v = _parse_judge('{"winner":"A","score_a":4,"score_b":2,"reason":"clearer"}')
        assert v == {"winner": "a", "score_a": 4, "score_b": 2, "reason": "clearer"}

    def test_prose_and_fences_around_json(self) -> None:
        text = 'Sure!\n```json\n{"winner":"B","score_a":3,"score_b":5}\n```\nHope that helps.'
        assert _parse_judge(text)["winner"] == "b"

    def test_uppercase_and_whitespace_winner_normalised(self) -> None:
        assert _parse_judge('{"winner":" A "}')["winner"] == "a"

    def test_bogus_winner_becomes_tie(self) -> None:
        assert _parse_judge('{"winner":"ctx"}')["winner"] == "tie"
        assert _parse_judge('{"winner":"neither"}')["winner"] == "tie"

    def test_no_json_at_all(self) -> None:
        assert _parse_judge("the answers are equally good")["winner"] == "tie"

    def test_malformed_json(self) -> None:
        assert _parse_judge('{"winner":"A", oops}')["winner"] == "tie"

    def test_empty_string(self) -> None:
        assert _parse_judge("")["winner"] == "tie"

    def test_scores_out_of_range_are_clamped(self) -> None:
        v = _parse_judge('{"winner":"A","score_a":9,"score_b":-4}')
        assert v["score_a"] == 5 and v["score_b"] == 1

    def test_string_scores_coerced(self) -> None:
        v = _parse_judge('{"winner":"tie","score_a":"4","score_b":"3"}')
        assert v["score_a"] == 4 and v["score_b"] == 3

    def test_nonsense_score_is_zero(self) -> None:
        v = _parse_judge('{"winner":"tie","score_a":"high","score_b":null}')
        assert v["score_a"] == 0 and v["score_b"] == 0


class TestClampScore:
    @pytest.mark.parametrize(
        "raw,expected",
        [
            (1, 1),
            (5, 5),
            (3, 3),
            (0, 1),
            (6, 5),
            (-2, 1),
            (100, 5),
            (4.9, 4),
            ("2", 2),
            ("x", 0),
            (None, 0),
            ([], 0),
        ],
    )
    def test_clamp(self, raw: object, expected: int) -> None:
        assert _clamp_score(raw) == expected


# --- retrieval confidence ------------------------------------------------------------------------


class TestConfidence:
    def test_empty(self) -> None:
        assert _confidence([]) == (None, None)

    def test_single_hit_has_no_margin(self) -> None:
        assert _confidence([{"_distance": 0.2}]) == (0.2, None)

    def test_top_and_margin_are_sorted(self) -> None:
        top, margin = _confidence(
            [{"_distance": 0.5}, {"_distance": 0.1}, {"_distance": 0.3}]
        )
        assert top == 0.1 and margin == pytest.approx(0.2)

    def test_missing_distances_ignored(self) -> None:
        assert _confidence([{"text": "x"}, {"_distance": 0.4}]) == (0.4, None)

    def test_all_missing(self) -> None:
        assert _confidence([{"text": "a"}, {"text": "b"}]) == (None, None)


# --- position-swap de-mapping --------------------------------------------------------------------


class TestDemapJudge:
    def test_ctx_shown_as_a_and_wins(self) -> None:
        out = _demap_judge(
            {"winner": "a", "score_a": 5, "score_b": 3, "reason": "r"}, ctx_is_a=True
        )
        assert (
            out["winner"] == "ctx" and out["score_ctx"] == 5 and out["score_raw"] == 3
        )

    def test_ctx_shown_as_b_and_wins(self) -> None:
        # ctx was position B; judge picked B -> ctx wins, and scores map back to ctx/raw.
        out = _demap_judge(
            {"winner": "b", "score_a": 2, "score_b": 4, "reason": "r"}, ctx_is_a=False
        )
        assert (
            out["winner"] == "ctx" and out["score_ctx"] == 4 and out["score_raw"] == 2
        )

    def test_raw_wins_when_ctx_is_a(self) -> None:
        out = _demap_judge(
            {"winner": "b", "score_a": 1, "score_b": 5, "reason": "r"}, ctx_is_a=True
        )
        assert (
            out["winner"] == "raw" and out["score_ctx"] == 1 and out["score_raw"] == 5
        )

    def test_tie_stays_tie(self) -> None:
        out = _demap_judge(
            {"winner": "tie", "score_a": 3, "score_b": 3, "reason": "r"}, ctx_is_a=False
        )
        assert out["winner"] == "tie"


# --- aggregation ---------------------------------------------------------------------------------


def _ok(**kw: object) -> Stage:
    base: dict[str, object] = {
        "refused": False,
        "retrieve_ms": 10.0,
        "gen_ms": 100.0,
        "out_tokens": 50,
        "tok_per_s": 25.0,
        "grounding": 0.8,
        "n_citations": 2,
        "top_distance": 0.2,
        "answer_chars": 200,
    }
    base.update(kw)
    return Stage(**base)  # type: ignore[arg-type]


class TestSideAggregate:
    def test_empty(self) -> None:
        a = _side_aggregate([])
        assert (
            a["n"] == 0 and a["median_total_ms"] is None and a["mean_grounding"] is None
        )

    def test_all_refused_excluded_from_quality(self) -> None:
        a = _side_aggregate(
            [Stage(refused=True, retrieve_ms=5.0), Stage(refused=True, retrieve_ms=7.0)]
        )
        assert (
            a["refused"] == 2
            and a["median_gen_ms"] is None
            and a["mean_grounding"] is None
        )
        assert (
            a["median_retrieve_ms"] == 6.0
        )  # median([5,7]); retrieval still timed even on refusal

    def test_errors_excluded_from_answered_stats(self) -> None:
        a = _side_aggregate(
            [_ok(), Stage(refused=False, retrieve_ms=9.0, error="boom")]
        )
        assert a["errors"] == 1 and a["n"] == 2 and a["mean_grounding"] == 0.8

    def test_none_tok_per_s_skipped(self) -> None:
        a = _side_aggregate([_ok(tok_per_s=None), _ok(tok_per_s=30.0)])
        assert (
            a["mean_tok_per_s"] == 30.0
        )  # the None one doesn't drag the mean or crash

    def test_mixed_medians(self) -> None:
        a = _side_aggregate([_ok(gen_ms=100.0), _ok(gen_ms=200.0), _ok(gen_ms=300.0)])
        assert a["median_gen_ms"] == 200.0


class TestAggregate:
    def test_without_judge(self) -> None:
        rows = [{"ctx": _ok(), "raw": _ok(grounding=0.5)}]
        agg = _aggregate(rows, judged=False)
        assert "judge" not in agg and agg["ctx"]["mean_grounding"] == 0.8

    def test_with_judge_counts_wins(self) -> None:
        rows = [
            {
                "ctx": _ok(),
                "raw": _ok(),
                "judge": {"winner": "ctx", "score_ctx": 5, "score_raw": 3},
            },
            {
                "ctx": _ok(),
                "raw": _ok(),
                "judge": {"winner": "raw", "score_ctx": 2, "score_raw": 4},
            },
            {
                "ctx": _ok(),
                "raw": _ok(),
                "judge": {"winner": "tie", "score_ctx": 3, "score_raw": 3},
            },
            {
                "ctx": _ok(),
                "raw": _ok(),
                "judge": {"winner": "n/a", "score_ctx": 0, "score_raw": 0},
            },
        ]
        j = _aggregate(rows, judged=True)["judge"]
        assert (
            j["ctx_wins"] == 1
            and j["raw_wins"] == 1
            and j["ties"] == 1
            and j["skipped"] == 1
        )
        assert (
            j["mean_score_ctx"] == 3.333
        )  # (5+2+3)/3, rounded to 3dp; the 0 (skipped) excluded


# --- run_query (stubbed retrieval + generation) --------------------------------------------------


class TestRunQuery:
    def test_success_path(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setattr(
            bench,
            "_retrieve_context",
            lambda *a, **k: (None, [{"_distance": 0.1}, {"_distance": 0.4}], "CTX"),
        )
        monkeypatch.setattr(
            bench,
            "_ollama_generate",
            lambda *a: {
                "reply": "do X then Y",
                "prompt_tokens": 900,
                "out_tokens": 40,
                "tok_per_s": 20.0,
            },
        )
        monkeypatch.setattr(
            bench.retriever, "verify_grounding", lambda *a, **k: (True, 0.77)
        )
        monkeypatch.setattr(
            bench, "_citations", lambda hits: [{"ref": "1"}, {"ref": "2"}]
        )
        s = bench.run_query("q?", "db", "m", None, 5, {})
        assert not s.refused and s.grounding == 0.77 and s.out_tokens == 40
        assert (
            s.top_distance == 0.1
            and s.distance_margin == pytest.approx(0.3)
            and s.n_citations == 2
        )
        assert s.reply == "do X then Y"

    def test_refusal_path_skips_generation(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(
            bench,
            "_retrieve_context",
            lambda *a, **k: ({"reason": "low_confidence"}, [], ""),
        )
        called = {"gen": False}
        monkeypatch.setattr(
            bench, "_ollama_generate", lambda *a: called.__setitem__("gen", True) or {}
        )
        s = bench.run_query("q?", "db", "m", None, 5, {})
        assert s.refused and s.gen_ms == 0.0 and called["gen"] is False
        assert "low_confidence" in s.reply

    def test_generation_error_is_recorded_not_raised(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(
            bench,
            "_retrieve_context",
            lambda *a, **k: (None, [{"_distance": 0.2}], "CTX"),
        )

        def boom(*_a: object) -> dict:
            raise urllib.error.URLError("connection refused")

        monkeypatch.setattr(bench, "_ollama_generate", boom)
        s = bench.run_query("q?", "db", "m", None, 5, {})
        assert not s.refused and s.error is not None and "URLError" in s.error
        assert (
            s.top_distance == 0.2
        )  # confidence still captured before the failed generation


# --- benchmark orchestration + content discipline ------------------------------------------------


class TestBenchmarkContentDiscipline:
    def _wire(
        self, monkeypatch: pytest.MonkeyPatch, reply: str = "answer text SECRET"
    ) -> None:
        monkeypatch.setattr(bench.guardrails, "load_policy", dict)
        monkeypatch.setattr(
            bench,
            "_retrieve_context",
            lambda *a, **k: (None, [{"_distance": 0.1}], "CTX"),
        )
        monkeypatch.setattr(
            bench,
            "_ollama_generate",
            lambda *a: {
                "reply": reply,
                "prompt_tokens": 10,
                "out_tokens": 5,
                "tok_per_s": 9.0,
            },
        )
        monkeypatch.setattr(
            bench.retriever, "verify_grounding", lambda *a, **k: (True, 0.9)
        )
        monkeypatch.setattr(bench, "_citations", lambda hits: [])

    def test_report_never_contains_answer_text(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        self._wire(monkeypatch, reply="TOP-SECRET CUSTOMER CONTENT")
        report = bench.benchmark(["q1", "q2"], "ctx.lance", "raw.lance")
        text = format_report(report)
        assert "TOP-SECRET CUSTOMER CONTENT" not in text  # content-free guarantee
        # ...but the local answers dump DOES carry it (for human review).
        assert "TOP-SECRET CUSTOMER CONTENT" in answers_dump(report)

    def test_judge_parity_swap_and_demap(self, monkeypatch: pytest.MonkeyPatch) -> None:
        self._wire(monkeypatch)
        seen_positions: list[tuple[str, str]] = []

        def fake_judge(_q: str, a: str, b: str, _model: str) -> dict:
            seen_positions.append((a, b))
            return {"winner": "a", "score_a": 5, "score_b": 1, "reason": "r"}

        # Distinct replies per corpus so we can see which was shown as A each round.
        monkeypatch.setattr(
            bench,
            "_ollama_generate",
            lambda q, ctx, m: {
                "reply": f"reply-for-{ctx}",
                "prompt_tokens": 1,
                "out_tokens": 1,
                "tok_per_s": 1.0,
            },
        )
        monkeypatch.setattr(bench, "judge", fake_judge)
        report = bench.benchmark(
            ["q0", "q1"], "ctx.lance", "raw.lance", judge_model="fake"
        )
        # Query 0 (even): ctx is A -> "winner a" demaps to ctx. Query 1 (odd): ctx is B -> "winner a"
        # is the raw side -> demaps to raw. Proves the swap actually alternates and de-maps correctly.
        assert report["rows"][0]["judge"]["winner"] == "ctx"
        assert report["rows"][1]["judge"]["winner"] == "raw"

    def test_judge_skipped_when_a_side_refuses(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(bench.guardrails, "load_policy", dict)
        monkeypatch.setattr(
            bench, "_retrieve_context", lambda *a, **k: ({"reason": "miss"}, [], "")
        )
        monkeypatch.setattr(
            bench,
            "judge",
            lambda *a: pytest.fail("judge must not run when a side refused"),
        )
        report = bench.benchmark(["q"], "ctx.lance", "raw.lance", judge_model="fake")
        assert report["rows"][0]["judge"]["winner"] == "n/a"


def test_format_report_smoke() -> None:
    report = {
        "model": "m",
        "k": 5,
        "judge_model": None,
        "rows": [{"ctx": _ok(), "raw": Stage(refused=True, retrieve_ms=8.0)}],
        "aggregate": _aggregate(
            [{"ctx": _ok(), "raw": Stage(refused=True, retrieve_ms=8.0)}], False
        ),
    }
    out = format_report(report)
    assert "AGGREGATE" in out and "refused" in out

"""Adversarial / degenerate-input tests for the hybrid retriever.

The dunk test: empty and pathological inputs, boundary thresholds, and the exact regressions the
mathematical-RAG review found (guardrail-relevant behaviours, MMR scale, grounding boundaries).
"""

from patronus_ingest.retriever import (
    compute_intent_alpha,
    fuse_rrf_plus,
    select_mmr_context,
    verify_grounding,
)


def test_intent_alpha_degenerate_inputs_never_crash_and_stay_bounded():
    junk = "".join(chr(c) for c in (0x77, 0x2A, 0x26, 0x25, 0x24, 0x40))  # "w*&%$@"
    for q in ["", "   ", "\n\t", "?", "a", "E-402" * 500, junk, "  E-402  "]:
        alpha = compute_intent_alpha(q)
        assert 0.10 <= alpha <= 0.90, f"alpha out of clamp for {q!r}: {alpha}"


def test_intent_alpha_code_beats_conceptual():
    code = compute_intent_alpha("E-402")
    concept = compute_intent_alpha(
        "the touchscreen does not respond when I tap the calibration menu"
    )
    assert code >= 0.70 and concept <= 0.50 and code > concept


def test_fuse_rrf_plus_empty_and_single_leg():
    assert fuse_rrf_plus([], [], 0.5) == []
    dense_only = fuse_rrf_plus([{"id": "a", "text": "x"}], [], 0.5)
    assert [h["id"] for h in dense_only] == ["a"]
    bm25_only = fuse_rrf_plus([], [{"id": "b", "text": "y"}], 0.5)
    assert [h["id"] for h in bm25_only] == ["b"]


def test_fuse_rrf_plus_same_id_in_both_legs_merges_once_and_ranks_top():
    dense = [{"id": "shared", "text": "t"}, {"id": "d2", "text": "t"}]
    bm25 = [{"id": "shared", "text": "t"}, {"id": "b2", "text": "t"}]
    fused = fuse_rrf_plus(dense, bm25, 0.5)
    ids = [h["id"] for h in fused]
    assert ids.count("shared") == 1, "a chunk in both legs must merge to one entry"
    assert fused[0]["id"] == "shared", "rank-1 in both legs must outscore singletons"


def test_fuse_rrf_plus_respects_200_cap_per_leg():
    big = [{"id": f"d{i}", "text": "t"} for i in range(500)]
    assert len(fuse_rrf_plus(big, [], 0.5)) <= 200  # NASA bounded-loop cap


def test_mmr_empty_single_and_over_budget():
    assert select_mmr_context([]) == []
    one = select_mmr_context(
        [{"id": "a", "text": "x", "_rrf_score": 0.5}], max_chunks=5
    )
    assert len(one) == 1
    two = select_mmr_context(
        [
            {"id": "a", "text": "x", "_rrf_score": 0.9},
            {"id": "b", "text": "y", "_rrf_score": 0.8},
        ],
        max_chunks=99,
    )
    assert len(two) == 2  # never returns more candidates than it has


def test_mmr_all_equal_scores_falls_back_to_diversity():
    cands = [
        {"id": "a", "text": "voltage error recalibrate", "_rrf_score": 0.5},
        {"id": "b", "text": "voltage error recalibrate", "_rrf_score": 0.5},  # dup text
        {"id": "c", "text": "touchscreen reset procedure", "_rrf_score": 0.5},
    ]
    picked = [h["id"] for h in select_mmr_context(cands, max_chunks=2)]
    assert "c" in picked, (
        "equal relevance -> diversity should pull in the distinct chunk"
    )


def test_mmr_uses_cosine_on_vectors_and_clamps_opposites():
    # Opposite vectors -> negative cosine -> clamped to 0 ("not redundant") -> should co-select.
    cands = [
        {"id": "a", "text": "one", "_rrf_score": 0.90, "vector": [1.0, 0.0]},
        {
            "id": "b",
            "text": "two",
            "_rrf_score": 0.85,
            "vector": [-1.0, 0.0],
        },  # opposite of a
        {
            "id": "c",
            "text": "three",
            "_rrf_score": 0.80,
            "vector": [1.0, 0.0],
        },  # identical to a
    ]
    picked = [h["id"] for h in select_mmr_context(cands, max_chunks=2)]
    assert picked[0] == "a"
    assert "b" in picked and "c" not in picked, "diverse b must beat redundant c"


def test_mmr_mismatched_vector_dims_fall_back_to_jaccard_without_crash():
    cands = [
        {"id": "a", "text": "alpha beta", "_rrf_score": 0.9, "vector": [1.0, 0.0, 0.0]},
        {
            "id": "b",
            "text": "alpha beta",
            "_rrf_score": 0.8,
            "vector": [1.0, 0.0],
        },  # wrong dim
    ]
    assert len(select_mmr_context(cands, max_chunks=2)) == 2  # must not raise


def test_grounding_boundaries():
    ctx = [{"text": "high voltage cable recalibration required for error e-402"}]
    assert verify_grounding("", ctx) == (True, 1.0)  # empty answer: nothing to ground
    assert verify_grounding("anything", []) == (
        False,
        0.0,
    )  # no context: cannot be grounded
    grounded, score = verify_grounding(
        "the and this", ctx
    )  # no content words -> not penalized
    assert grounded is True and score == 1.0
    off, off_score = verify_grounding(
        "quantum battery teleportation anomaly detected", ctx
    )
    assert off is False and off_score < 0.35


def test_grounding_context_with_only_short_words_cannot_ground():
    grounded, score = verify_grounding(
        "recalibrate the voltage unit", [{"text": "a an it of to"}]
    )
    assert grounded is False and score == 0.0


def test_grounding_tolerates_a_single_synthesis_sentence():
    # Two grounded sentences + one low-overlap next-step aside. The old weakest-sentence rule refused
    # this (min coverage = 0); the fraction rule keeps it (2/3 supported >= 0.4).
    ctx = [
        {
            "text": "Power down the instrument before cleaning the electrode assembly with a dry cloth"
        }
    ]
    answer = (
        "Power down the instrument before cleaning the electrode assembly. "
        "Wipe it with a dry cloth. "
        "Contact field service if you are unsure."
    )
    grounded, fraction = verify_grounding(answer, ctx)
    assert grounded is True
    assert fraction >= 0.4


def test_grounding_still_refuses_a_mostly_unsupported_answer():
    # A blatantly off-context answer (every sentence unsupported) is still refused.
    ctx = [{"text": "Power down the instrument before cleaning the electrode assembly"}]
    answer = "Use isopropyl alcohol generously. Soak the board overnight. Apply thermal paste to the sensor."
    grounded, _ = verify_grounding(answer, ctx)
    assert grounded is False


def test_grounding_counts_words_from_the_context_field():
    # A term only present in the LLM-generated retrieval context (not the chunk text) still grounds.
    hit = {
        "text": "wipe with a dry cloth",
        "context": "Arbor Aspen electrode assembly cleaning",
    }
    grounded, _ = verify_grounding("Clean the electrode assembly by wiping.", [hit])
    assert grounded is True

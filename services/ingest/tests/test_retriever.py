"""Unit tests for mathematical intent-aware RAG retriever."""

from patronus_ingest.retriever import (
    compute_intent_alpha,
    fuse_rrf_plus,
    select_mmr_context,
    verify_entity_grounding,
    verify_grounding,
)


def test_verify_entity_grounding_flags_fabricated_code():
    hits = [
        {"text": "The Ginkgo reports fault E-402 on the display board.", "context": ""}
    ]
    ok, bad = verify_entity_grounding(
        "You are seeing error E-905, which means the SBC failed.",
        "why the black screen",
        hits,
    )
    assert not ok
    assert "E-905" in bad


def test_verify_entity_grounding_allows_grounded_and_variant_codes():
    hits = [
        {
            "text": "Fault E-402 indicates the display board; replace part PA-400.",
            "context": "",
        }
    ]
    ok, bad = verify_entity_grounding(
        "Fault E-402 means replace the PA400 board.", "black screen", hits
    )
    assert ok, bad


def test_verify_entity_grounding_allows_code_from_question():
    hits = [{"text": "Restart the instrument after the board reseat.", "context": ""}]
    ok, _ = verify_entity_grounding(
        "Error 00003398 relates to that reseat.", "what does case 00003398 say", hits
    )
    assert ok


def test_verify_entity_grounding_no_codes_is_grounded():
    hits = [{"text": "Wipe the exterior with a dry cloth.", "context": ""}]
    ok, bad = verify_entity_grounding(
        "Clean the outer case with a dry cloth.", "how to clean", hits
    )
    assert ok, bad


def test_compute_intent_alpha_error_codes():
    alpha_e402 = compute_intent_alpha("What is error code E-402?")
    alpha_hv = compute_intent_alpha("How to resolve HV-102 cable issue?")
    alpha_general = compute_intent_alpha(
        "the display touchscreen does not react to touch inputs when operating the machine"
    )

    assert alpha_e402 > alpha_general
    assert alpha_hv > alpha_general
    assert alpha_e402 >= 0.70


def test_fuse_rrf_plus_merges_and_ranks():
    dense_hits = [
        {"id": "doc1", "text": "voltage error E-402"},
        {"id": "doc2", "text": "cable connection"},
    ]
    bm25_hits = [
        {"id": "doc2", "text": "cable connection"},
        {"id": "doc3", "text": "touchscreen setup"},
    ]

    fused = fuse_rrf_plus(dense_hits, bm25_hits, alpha=0.80)
    assert len(fused) == 3
    assert "_rrf_score" in fused[0]
    assert fused[0]["_rrf_score"] >= fused[1]["_rrf_score"]


def test_select_mmr_context_removes_redundancy():
    candidates = [
        {
            "id": "doc1",
            "text": "voltage cable error E-402 recalibrate high voltage unit",
            "_rrf_score": 0.90,
        },
        {
            "id": "doc2",
            "text": "voltage cable error E-402 recalibrate high voltage unit",
            "_rrf_score": 0.88,
        },  # Dup
        {
            "id": "doc3",
            "text": "touchscreen display Settings reset procedure",
            "_rrf_score": 0.70,
        },
    ]

    selected = select_mmr_context(candidates, max_chunks=2)
    assert len(selected) == 2
    selected_ids = [s["id"] for s in selected]
    assert "doc1" in selected_ids
    assert "doc3" in selected_ids  # Diversity selected over duplicate doc2


def test_verify_grounding():
    context = [{"text": "High voltage cable recalibration required for error E-402"}]

    grounded, score = verify_grounding(
        "Recalibration required for high voltage cable E-402", context
    )
    assert grounded is True
    assert score > 0.50

    grounded_fake, _score_fake = verify_grounding(
        "Unrelated quantum battery failure detected", context
    )
    assert grounded_fake is False

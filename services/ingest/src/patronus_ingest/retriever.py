"""Mathematical Intent-Aware Hybrid RAG Retriever.

1. BUSINESS PURPOSE:
   Implements intent classification, intent-aware Reciprocal Rank Fusion (RRF+),
   Maximal Marginal Relevance (MMR) context selection, and sentence-level
   grounding verification for Acme Field Service Engineer (FSE) queries.

2. CRITICALITY LEVEL:
   CRITICAL - Direct impact on troubleshooting precision, citation accuracy,
   and hallucination safety bounds for FSE equipment queries.

3. INTERCONNECTIONS & DEPENDENCIES:
   - Upstream: Called by patronus_ingest.rag during answer generation.
   - Downstream: Consumes vector search and BM25 search results from store.py.

NOT THE PRODUCT ANSWER PATH — READ THIS BEFORE DEBUGGING AN ANSWER HERE.
The gateway answers with pkg/rag (Go), against the exported SQLite snapshot. This module and
retriever.py/citations.py/ward.py/guardrails.py are the ingest worker's OWN query CLI over the
canonical LanceDB, and they are NOT at parity: fourteen pkg/rag modules have no counterpart here
(adjacency, bm25, clarify, condense, corpus, decompose, deduced, entity, hierarchical, injection,
lexical, ollama, primer, tables). An answer produced here can differ from what an FSE sees, so use
`make ask` (the Go engine) to reproduce a shipped answer and `make ask-lance` to ask about the
canonical corpus.
"""

from __future__ import annotations

import math
import re
from typing import Any


def compute_intent_alpha(query: str) -> float:
    """Computes dynamic weighting factor alpha for lexical vs dense fusion.

    Higher alpha (-> 0.90) prioritizes BM25 lexical matching for exact error codes,
    while lower alpha (-> 0.10) prioritizes dense semantic embeddings for concept queries.
    Target: <60 lines, no recursion, explicit bounds.
    """
    if not query or not query.strip():
        return 0.50

    # Acme error codes (E-402, HV-102, CS-00003398)
    code_pattern = re.compile(r"\b(E-\d{3,4}|HV-\d+|CS-\d+|SN\d+)\b", re.IGNORECASE)
    has_code = 1.0 if code_pattern.search(query) else 0.0

    # Alphanumeric part or catalog numbers (e.g., ASP-613)
    part_pattern = re.compile(r"\b[A-Za-z]{2,4}-\d{3,6}\b")
    has_part = 1.0 if part_pattern.search(query) else 0.0

    words = query.split()
    query_len = len(words)
    inv_len = 1.0 / math.log(query_len + 1.0) if query_len > 0 else 1.0

    w_code = 3.5
    w_part = 2.5
    w_short = 1.0
    b_alpha = -1.5

    logit = (w_code * has_code) + (w_part * has_part) + (w_short * inv_len) + b_alpha
    sigmoid = 1.0 / (1.0 + math.exp(-logit))

    # Clamp alpha within bounds [0.10, 0.90]
    return max(0.10, min(0.90, sigmoid))


def fuse_rrf_plus(
    dense_hits: list[dict[str, Any]],
    bm25_hits: list[dict[str, Any]],
    alpha: float,
    k0: int = 60,
) -> list[dict[str, Any]]:
    """Fuses dense and lexical search candidates using Intent-Aware RRF+.

    Bounded loop over candidate hits. Returns combined hits sorted by RRF+ score.
    """
    dense_ranks: dict[str, int] = {}
    dense_by_id: dict[str, dict[str, Any]] = {}

    max_dense_bound = min(len(dense_hits), 200)
    for idx in range(max_dense_bound):
        hit = dense_hits[idx]
        hit_id = str(hit.get("id") or f"dense_{idx}")
        dense_ranks[hit_id] = idx + 1
        dense_by_id[hit_id] = hit

    bm25_ranks: dict[str, int] = {}
    bm25_by_id: dict[str, dict[str, Any]] = {}

    max_bm25_bound = min(len(bm25_hits), 200)
    for idx in range(max_bm25_bound):
        hit = bm25_hits[idx]
        hit_id = str(hit.get("id") or f"bm25_{idx}")
        bm25_ranks[hit_id] = idx + 1
        bm25_by_id[hit_id] = hit

    all_ids = set(dense_ranks.keys()).union(set(bm25_ranks.keys()))
    scored_hits: list[tuple[dict[str, Any], float]] = []

    max_fuse_bound = min(len(all_ids), 400)
    for hit_id in list(all_ids)[:max_fuse_bound]:
        r_dense = dense_ranks.get(hit_id, 999)
        r_bm25 = bm25_ranks.get(hit_id, 999)

        score = (alpha * (1.0 / (k0 + r_bm25))) + (
            (1.0 - alpha) * (1.0 / (k0 + r_dense))
        )
        hit_obj = dense_by_id.get(hit_id) or bm25_by_id.get(hit_id) or {"id": hit_id}

        merged = dict(hit_obj)
        merged["_rrf_score"] = score
        scored_hits.append((merged, score))

    scored_hits.sort(key=lambda x: x[1], reverse=True)
    return [h[0] for h in scored_hits]


def _cosine(vec_a: list[float], vec_b: list[float]) -> float:
    """Cosine similarity in [-1, 1]; explicit norm so it holds even if vectors aren't L2-normed."""
    if not vec_a or not vec_b or len(vec_a) != len(vec_b):
        return 0.0
    dot = 0.0
    norm_a = 0.0
    norm_b = 0.0
    for a, b in zip(vec_a, vec_b):
        dot += a * b
        norm_a += a * a
        norm_b += b * b
    if norm_a <= 0.0 or norm_b <= 0.0:
        return 0.0
    return dot / math.sqrt(norm_a * norm_b)


def _pair_similarity(a: dict[str, Any], b: dict[str, Any]) -> float:
    """Redundancy similarity between two chunks: dense cosine (matches the spec's S_dense(c,c'))
    when both carry a vector, else a Jaccard token-overlap fallback for vector-less (e.g. BM25-only)
    hits. Returned in [0, 1] so it composes with the normalized relevance term."""
    vec_a = a.get("vector")
    vec_b = b.get("vector")
    if isinstance(vec_a, list) and isinstance(vec_b, list) and vec_a and vec_b:
        return max(
            0.0, _cosine(vec_a, vec_b)
        )  # clamp: negative cosine means "not redundant"
    tokens_a = set(str(a.get("text", "")).lower().split())
    tokens_b = set(str(b.get("text", "")).lower().split())
    if not tokens_a or not tokens_b:
        return 0.0
    union = len(tokens_a | tokens_b)
    return len(tokens_a & tokens_b) / union if union > 0 else 0.0


def select_mmr_context(
    candidates: list[dict[str, Any]], lambda_param: float = 0.75, max_chunks: int = 5
) -> list[dict[str, Any]]:
    """Selects non-redundant context chunks using Maximal Marginal Relevance.

    Relevance is min-max normalized to [0, 1] up front so it shares the diversity term's scale —
    otherwise raw RRF+ scores (~0.02) are dwarfed by the [0, 1] similarity term and diversity
    dominates selection. All loops carry explicit iteration upper bounds per NASA Rule 2.
    """
    if not candidates:
        return []

    # Normalize relevance to the top candidate (max-norm), once. Max-norm — not min-max — because
    # RRF+ scores cluster in a narrow band; min-max would stretch that band to [0,1] and zero out the
    # weakest candidate's relevance, letting a near-duplicate with marginally higher score beat a
    # genuinely diverse chunk (defeating MMR). Max-norm keeps the relative magnitudes intact.
    rels = [float(c.get("_rrf_score", 0.0)) for c in candidates]
    r_max = max(rels)
    for cand, rel in zip(candidates, rels):
        cand["_mmr_rel"] = rel / r_max if r_max > 1e-12 else 1.0

    selected: list[dict[str, Any]] = []
    remaining = list(candidates)

    max_loops = min(max_chunks, len(candidates), 50)

    for _ in range(max_loops):
        if not remaining:
            break

        best_score = -1e9
        best_cand_idx = -1

        for i, cand in enumerate(remaining):
            rel_score = float(cand.get("_mmr_rel", 0.0))

            max_sim = 0.0
            for sel in selected:
                sim = _pair_similarity(cand, sel)
                max_sim = max(max_sim, sim)

            mmr_score = (lambda_param * rel_score) - ((1.0 - lambda_param) * max_sim)
            if mmr_score > best_score:
                best_score = mmr_score
                best_cand_idx = i

        if best_cand_idx >= 0:
            selected.append(remaining.pop(best_cand_idx))

    return selected


# A single sentence counts as "supported" when at least this fraction of its content words appear in
# the retrieved context. The answer is judged by the FRACTION of supported sentences (see below).
_SENTENCE_SUPPORT_BAR = 0.15


def verify_grounding(
    answer_text: str, context_hits: list[dict[str, Any]], threshold: float = 0.4
) -> tuple[bool, float]:
    """Lexical grounding check. A sentence is "supported" when ≥ _SENTENCE_SUPPORT_BAR of its content
    words appear in the retrieved context (chunk text + its LLM-generated retrieval context). The answer
    is grounded when the FRACTION of supported sentences ≥ `threshold`.

    This fraction rule is robust to the occasional synthesis / transition / next-step sentence (which
    legitimately has low lexical overlap) — unlike the old weakest-sentence rule, where one such aside
    refused an otherwise well-grounded answer. It is still a cheap LEXICAL proxy for entailment (no NLI
    model in the local stack): it catches blatant off-context hallucination, where MOST sentences are
    unsupported, not subtle unsupported inference. Returns (is_grounded, fraction_supported).
    """
    if not answer_text or not answer_text.strip():
        return True, 1.0

    if not context_hits:
        return False, 0.0

    sentences = [s.strip() for s in re.split(r"[.!?]\s+", answer_text) if s.strip()]
    if not sentences:
        return True, 1.0

    context_words: set[str] = set()
    for hit in context_hits:
        blob = f"{hit.get('text', '')} {hit.get('context', '')}".lower()
        context_words.update(w for w in blob.split() if len(w) > 2)

    if not context_words:
        return False, 0.0

    supported = 0
    scored = 0
    for sent in sentences[:50]:
        sent_words = [
            w
            for w in sent.lower().split()
            if len(w) > 2 and w not in {"the", "and", "this", "that", "with"}
        ]
        if not sent_words:
            continue
        scored += 1
        coverage = sum(1 for w in sent_words if w in context_words) / len(sent_words)
        if coverage >= _SENTENCE_SUPPORT_BAR:
            supported += 1

    if scored == 0:
        return True, 1.0

    fraction = supported / scored
    return (fraction >= threshold), round(fraction, 3)


# _ENTITY_CODE_RE matches the high-confidence CODES an Acme answer can state and must not invent:
# letter-prefixed error/fault/part/serial codes (E-402, HV-102, PA-400, OC400, SN613) and 8-digit case
# numbers. Bare small numbers (step counts, seconds) and free-text button names are excluded — not
# verbatim-verifiable without false positives. Parity with Go rag.entityCodeRe.
_ENTITY_CODE_RE = re.compile(r"\b([A-Za-z]{1,3}-?\d{2,4}|\d{8})\b")
_ENTITY_DIGITS = re.compile(r"\D+")


def verify_entity_grounding(
    answer_text: str, question: str, context_hits: list[dict[str, Any]]
) -> tuple[bool, list[str]]:
    """Precision companion to verify_grounding: check that every high-confidence code the answer states
    appears in the retrieved context OR in the engineer's own question (a code the engineer supplied is
    legitimately echoed back). A code found in NEITHER is a fabrication — the FSE must never be sent chasing
    an error/part number that does not exist. Deliberately LENIENT to avoid false refusals: a code is
    accepted verbatim, hyphen-normalised, OR when its (>=3-digit) number appears anywhere in the
    context/question. Returns (is_grounded, ungrounded_codes). Parity with Go rag.VerifyEntityGrounding."""
    codes = _ENTITY_CODE_RE.findall(answer_text or "")
    if not codes:
        return True, []
    blob = (question or "").lower()
    for hit in context_hits:
        blob += (
            f" {str(hit.get('text', '')).lower()} {str(hit.get('context', '')).lower()}"
        )
    blob_no_hyphen = blob.replace("-", "")
    seen: set[str] = set()
    ungrounded: list[str] = []
    for raw in codes:
        lc = raw.lower()
        if lc in seen:
            continue
        seen.add(lc)
        no_hyphen = lc.replace("-", "")
        digits = _ENTITY_DIGITS.sub("", lc)
        if (
            lc in blob
            or no_hyphen in blob_no_hyphen
            or (len(digits) >= 3 and digits in blob)
        ):
            continue
        ungrounded.append(raw)
    return (len(ungrounded) == 0), ungrounded

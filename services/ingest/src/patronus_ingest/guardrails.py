"""Guardrails for the RAG answer step.

BUSINESS PURPOSE: keep answers safe and grounded — refuse when the input is invalid or
retrieval clearly missed (so the model can't hallucinate on a weak match), and scrub
the output. Policy lives in guardrails.toml (data); this module is the enforcement.
CRITICALITY: HIGH. Parsed once; not on any hot path.
"""

from __future__ import annotations

import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import tomllib

from . import deployment

DEFAULT_POLICY = Path(__file__).resolve().parent / "guardrails.toml"
EMAIL_RE = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")

# OUT_OF_DOMAIN_RE matches ONLY queries unambiguously outside an Acme field engineer's remit — creative
# writing, general trivia, jokes, homework math. Every term is one that does not occur in Acme service /
# product language, so the gate cannot refuse a genuine service question. Programming-language names are
# DELIBERATELY excluded (an instrument API question could legitimately mention them). Parity with Go
# rag.CheckDomain (pkg/rag/guardrails.go).
OUT_OF_DOMAIN_RE = re.compile(
    r"\b(poem|haiku|limerick|sonnet|screenplay)\b"
    r"|\bsong lyrics\b"
    r"|\bwrite (me )?(a|an) ([a-z]+ ){0,3}(story|poem|song|joke|essay|novel)\b"
    r"|\btell me a joke\b"
    r"|\b(capital of|recipe for|how to cook|boil an egg|meaning of life|tallest mountain|largest planet|who won the)\b"
    r"|\b(solve for x|quadratic formula|integral of|derivative of)\b",
    re.IGNORECASE,
)


@dataclass
class Decision:
    """A guard's verdict. `allowed=False` carries the reason + user-facing message."""

    allowed: bool
    reason: str | None = None
    message: str | None = None


def load_policy(path: str | Path | None = None) -> dict[str, Any]:
    """Load the policy, rendering the deployment's words into its user-facing messages.

    The messages carry {{organisation}}-style placeholders (deployment.py), so the TOML names no organisation
    and the Go refusal (rag.msgOutOfDomain) and this one render from the same vocabulary.
    """
    with open(path or DEFAULT_POLICY, "rb") as handle:
        policy = tomllib.load(handle)
    vocab = deployment.load()
    messages = policy.get("messages", {})
    policy["messages"] = {key: vocab.render(text) for key, text in messages.items()}
    return policy


def check_input(question: str, policy: dict[str, Any]) -> Decision:
    """Validate the raw question before spending any retrieval / model time.

    LENGTH IS NOT A REFUSAL. A max_query_chars = 500 gate used to live here and refused the most useful
    questions an engineer asks — paste the log, paste the customer's mail, then ask. Those are servable:
    generation sizes its own context window and retrieval bounds its own query (cap_retrieval_query), so
    the only invalid input left is an empty / near-empty one. Parity with Go rag.CheckInput.
    """
    text = (question or "").strip()
    if len(text) < policy["input"]["min_query_chars"]:
        return Decision(False, "too_short", policy["messages"]["too_short"])
    return Decision(True)


def cap_retrieval_query(question: str, policy: dict[str, Any]) -> str:
    """Bound a question to what the query embedder can represent, keeping BOTH ENDS of a longer one.

    Head-and-tail, not head-only, because of where the question sits in a long prompt: paste-then-ask puts
    it at the very end, ask-then-paste at the very start, and a head cut loses the first kind entirely. The
    elision marker stands in for what was dropped. Only retrieval sees this; generation gets the full text.
    Parity with Go rag.CapRetrievalQuery.
    """
    limit = policy["input"]["max_retrieval_query_chars"]
    if len(question) <= limit:
        return question
    marker = " … "
    budget = limit - len(marker)
    head, tail = budget // 2, budget - budget // 2
    return (
        _cut_at_word_end(question[:head])
        + marker
        + _cut_at_word_start(question[-tail:])
    )


def _cut_at_word_end(text: str) -> str:
    """Drop a trailing partial word; keep `text` when it holds no whitespace to cut at (an unbroken blob —
    minified JSON, base64, a CJK sentence — has no word boundary, and its characters beat an empty query)."""
    parts = text.rsplit(None, 1)
    return parts[0].rstrip() if len(parts) == 2 and parts[0].strip() else text


def _cut_at_word_start(text: str) -> str:
    """Drop a leading partial word, with the same no-whitespace fallback as _cut_at_word_end."""
    parts = text.split(None, 1)
    return parts[1].lstrip() if len(parts) == 2 and parts[1].strip() else text


def check_domain(question: str, policy: dict[str, Any]) -> Decision:
    """Fast, conservative out-of-domain gate run right after check_input: refuse only questions that are
    UNAMBIGUOUSLY outside an Acme field engineer's remit (creative writing, trivia, jokes, homework math),
    so retrieval + model time is skipped and the engineer gets a clean, on-brand refusal. Deliberately narrow
    (see OUT_OF_DOMAIN_RE): it must never refuse a real service question — a genuine in-domain no-match is
    left to check_retrieval. Parity with Go rag.CheckDomain."""
    if OUT_OF_DOMAIN_RE.search(question or ""):
        return Decision(False, "out_of_domain", policy["messages"]["out_of_domain"])
    return Decision(True)


def check_retrieval(hits: list[dict[str, Any]], policy: dict[str, Any]) -> Decision:
    """Refuse if nothing was retrieved, or the closest chunk is too far to be relevant."""
    if not hits:
        return Decision(False, "no_hits", policy["messages"]["refusal"])
    top_distance = hits[0].get("_distance")
    if (
        top_distance is not None
        and top_distance > policy["retrieval"]["max_top_distance"]
    ):
        return Decision(False, "low_confidence", policy["messages"]["refusal"])
    return Decision(True)


def scrub_output(text: str, policy: dict[str, Any]) -> str:
    """Redact anything that must never appear in a reply (defence in depth)."""
    if policy["output"].get("redact_emails"):
        text = EMAIL_RE.sub("[email]", text)
    return text


def _last_safe_cut(text: str) -> int:
    """Index just past the last whitespace — everything before it is whitespace-complete words."""
    cut = max(text.rfind(" "), text.rfind("\n"), text.rfind("\t"))
    return cut + 1  # -1 (no whitespace) -> 0 (hold everything back)


def stream_scrubbed(tokens: Any, policy: dict[str, Any]) -> Any:
    """Apply scrub_output to a stream of tokens without leaking partial PII.

    Emails contain no whitespace, so it is always safe to scrub and emit whole (whitespace-
    delimited) words while holding back the trailing partial word until more arrives. This keeps
    the redaction guarantee token-by-token: a naive stream could emit 'john@exa...' before the
    full pattern is seen (Docs/security/threat-model.md T7, content-security.md).
    """
    buffer = ""
    for token in tokens:
        buffer += token
        cut = _last_safe_cut(buffer)
        if cut > 0:
            yield scrub_output(buffer[:cut], policy)
            buffer = buffer[cut:]
    if buffer:
        yield scrub_output(buffer, policy)

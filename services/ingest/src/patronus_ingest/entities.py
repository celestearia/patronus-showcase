"""Entity extraction + case-fact parsing for the butler-UI disclosure (Docs/plans/design/
entity-disclosure-build.md).

BUSINESS PURPOSE: turn retrieval results into the typed entities the Chat UI makes interactive,
and parse a case's curated facts back out of its ingested header. Pure functions only (no LanceDB /
Ollama), so the injection-defense and parsing logic is unit-testable in isolation.
CRITICALITY: MEDIUM. Entities gate what the UI links; facts feed the disclosure panel — both must
stay grounded in retrieval, never fabricated.
"""

from __future__ import annotations

from typing import Any

# Curated header facts to surface, in display order. They come from the normalized case header
# (normalize.py), which was PII-scrubbed at ingest, so values are safe to return as-is.
CASE_FACT_LABELS = (
    "Subject",
    "Account",
    "Instrument",
    "Created",
    "Type",
    "Category",
    "FAS",
    "Case manager",
)


def case_entities(hits: list[dict[str, Any]]) -> list[dict[str, str]]:
    """Typed entities the UI may make interactive, derived from RETRIEVAL METADATA (not model
    markup): the distinct cases actually retrieved for this answer. The client links a "Case NNNN"
    in the prose only if it appears here — the injection defense (content-security.md §2). Phase 1
    emits cases only; instruments/parts follow in Phase 2."""
    seen: set[str] = set()
    entities: list[dict[str, str]] = []
    for hit in hits:
        case_number = str(hit.get("case_number") or "")
        if case_number and case_number not in seen:
            seen.add(case_number)
            entities.append(
                {"type": "case", "ref": case_number, "label": f"Case {case_number}"}
            )
    return entities


def parse_case_facts(header_text: str) -> list[dict[str, str]]:
    """Parse the curated facts from a case's ingested header block.

    The header is normalize.py's output: a "# Case NNNN: <subject>" title followed by
    "Label: value | Label: value" lines, up to the first "## " section.
    """
    facts: list[dict[str, str]] = []
    lines = header_text.splitlines()
    if lines and lines[0].startswith("# Case"):
        subject = lines[0].partition(":")[2].strip()
        if subject and subject.strip("- ") != "":
            facts.append({"label": "Subject", "value": subject})
    for line in lines[1:]:
        if line.startswith("## "):
            break
        for part in line.split(" | "):
            label, sep, value = part.partition(":")
            label, value = label.strip(), value.strip()
            if sep and label in CASE_FACT_LABELS and value:
                facts.append({"label": label, "value": value})
    return facts

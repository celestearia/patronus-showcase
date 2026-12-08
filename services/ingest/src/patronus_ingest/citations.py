"""Citation + provenance-label construction for RAG answers.

BUSINESS PURPOSE: turn retrieved chunks into (a) the per-chunk provenance tag the LLM sees so it can
attribute correctly, and (b) structured citations for the UI — a case cites as a Salesforce source
(openable), a document cites by its title as a manual source. Dependency-free (no LanceDB/Ollama) so
the mapping is unit-testable directly.
CRITICALITY: MED. INTERCONNECTIONS: consumed by rag._retrieve_context (labels) and rag.answer /
answer_stream (citations); the structured shape is the worker→gateway contract (pkg/llm/worker.go).
"""

from __future__ import annotations

from typing import Any


def source_label(hit: dict[str, Any]) -> str:
    """The provenance tag prefixed to a chunk in the LLM context: `[Case N]` for a case, `[Doc: Title]`
    for a document, `""` when a hit carries neither (defensive)."""
    if case := str(hit.get("case_number") or "").strip():
        return f"[Case {case}] "
    if title := (hit.get("title") or "").strip():
        return f"[Doc: {title}] "
    return ""


def build_citations(hits: list[dict[str, Any]]) -> list[dict[str, str]]:
    """Structured citations across cases AND documents, de-duplicated and order-stable. A case cites as
    a Salesforce source (its ref is the case number, openable in the UI); a document cites by title as
    a manual source. Hits with neither a case number nor a title are skipped (nothing to cite)."""
    out: dict[str, dict[str, str]] = {}
    for hit in hits:
        case = str(hit.get("case_number") or "").strip()
        if case:
            out.setdefault(
                f"case:{case}",
                {"ref": case, "label": f"Case {case}", "source_type": "salesforce"},
            )
            continue
        title = (hit.get("title") or "").strip()
        if title:
            ref = str(hit.get("doc_id") or title)
            out.setdefault(
                f"doc:{ref}", {"ref": ref, "label": title, "source_type": "manual"}
            )
    return list(out.values())

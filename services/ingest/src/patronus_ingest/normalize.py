"""Salesforce case thread -> NormalizedDoc.

BUSINESS PURPOSE: extract the CURATED training fields for a case (metadata + narrative
+ Chatter feed) into one document. Name policy: internal staff (FAS, Case manager) are
kept full; the customer contact name is abbreviated to "First L."; emails are removed;
phone numbers are kept.
CRITICALITY: HIGH (defines exactly what the LLM trains on). INPUT: a case_thread payload
from the salesforce_explorer scraper (`case` + `related` + `thread`).
"""

from __future__ import annotations

import re
from typing import Any

from .models import NormalizedDoc
from .scrub import abbreviate_name, scrub_text

# The cleaner's "## Document Overview" block (doc type / source path / processed date) up to the next
# H2 or end-of-doc — stripped on ingest so internal file paths + processing boilerplate never enter
# the corpus (they are not answer content).
_DOC_OVERVIEW_RE = re.compile(
    r"^##\s+Document Overview\s*$.*?(?=^##\s|\Z)", re.MULTILINE | re.DOTALL
)

# The cleaner's "## Visual Assets ..." block is image FILENAMES + refs (and, later, per-image vision
# descriptions). Image content belongs in its own retrievable units — provenance + caption + description
# keyed to the image — NOT smeared into the document body, where the filenames are noise and would churn
# every image-bearing doc's fingerprint. Strip it here; image-as-unit ingestion is handled separately.
_VISUAL_ASSETS_RE = re.compile(
    r"^##\s+Visual Assets.*?(?=^##\s|\Z)", re.MULTILINE | re.DOTALL
)

# The cleaner's "## Metadata & Document Attributes" block is INTERNAL processing notes only (measured:
# image_extraction_note, extraction_note — e.g. "pdfimages: kept 7 content images") — zero answer value,
# pure noise that dilutes every chunk's embedding. Strip it like the overview/visual-assets boilerplate.
_METADATA_RE = re.compile(
    r"^##\s+Metadata & Document Attributes.*?(?=^##\s|\Z)", re.MULTILINE | re.DOTALL
)


def normalize_document(
    markdown: str, source_path: str, clean: bool = True
) -> NormalizedDoc:
    """Collapse a cleaned Markdown document (from services/mika_cleaner) into a NormalizedDoc.

    Title is the leading `# ` heading (else the filename). The overview boilerplate is stripped, and
    emails are scrubbed per the PII policy. source is "document" (not a case) so the retrieval/citation
    path labels and cites it as a document, never as a Salesforce case.
    """
    title = _doc_title(markdown, source_path)
    body = _strip_overview(markdown)
    text = scrub_text(body, []) if clean else body
    # doc_id is derived from the SOURCE FILE name — stable across re-ingests even when the title or
    # content changes — so an idempotent re-ingest REPLACES the doc's chunks instead of orphaning them
    # under a new title-derived id. The title slug is kept only as display metadata.
    stem = source_path.rsplit("/", 1)[-1]
    stem = stem.rsplit(".", 1)[0] if "." in stem else stem
    return NormalizedDoc(
        id=f"doc:{_slug(stem)}",
        source="document",
        title=title,
        text=f"# {title}\n{text}".strip(),
        metadata={"doc_title": title, "doc_slug": _slug(title), "pii_cleaned": clean},
        uri=source_path,
    )


def _doc_title(markdown: str, source_path: str) -> str:
    for line in markdown.splitlines():
        stripped = line.strip()
        if stripped.startswith("# "):
            return stripped[2:].strip()
    stem = source_path.rsplit("/", 1)[-1]
    return stem.rsplit(".", 1)[0] if "." in stem else stem


def _strip_overview(markdown: str) -> str:
    without_overview = _DOC_OVERVIEW_RE.sub("", markdown)
    without_overview = _VISUAL_ASSETS_RE.sub("", without_overview)
    without_overview = _METADATA_RE.sub("", without_overview)
    # Drop the leading H1 (re-added by the caller as the title); keep H2+ section headers.
    kept = [
        ln for ln in without_overview.splitlines() if not ln.strip().startswith("# ")
    ]
    return "\n".join(kept).strip()


def _slug(title: str) -> str:
    slug = re.sub(r"[^a-z0-9]+", "-", title.lower()).strip("-")
    return slug or "document"


# The curated training fields: label -> Case field API name.
CASE_FIELDS = {
    "case_number": "CaseNumber",
    "created_date": "CreatedDate",
    "subject": "Subject",
    "description": "Description",
    "case_summary": "Case_Summary__c",
    "case_type": "Type",
    "case_category": "Case_Category__c",
    "instrument_type": "Instrument_Type__c",
    "instrument_sw_version": "Instrument_SW_Version__c",
    "fas": "FAS__c",  # staff  — kept full
    "case_manager": "Sales_Manager__c",  # staff  — kept full
    "contact_name": "Case_Contact_Name__c",  # customer — abbreviated
}


def normalize_case_thread(
    payload: dict[str, Any], instance_url: str | None = None, clean: bool = True
) -> NormalizedDoc:
    """Collapse a scraped case thread into a NormalizedDoc using the curated fields.

    account_name and instrument_serial_number come from the scraper's `related` block
    (Account.Name / Asset.SerialNumber), which the Case object does not carry directly.

    Two producers feed this: the salesforce_explorer scraper emits the nested
    ``{case, related, thread}`` shape directly, while the salesforce_case_cleaner (.mhtml)
    emits a FLAT convenience schema that carries the ingestable nested shape under
    ``explorer_compatibility`` (and names the thread ``timeline``). Unwrap that here so
    ``run cleaner -> ingest`` works without a manual adapter — a leftover from the cleaner
    and the (Python) ingester evolving apart. Explorer payloads already have a top-level
    ``case`` and are untouched.
    """
    if "case" not in payload and isinstance(
        payload.get("explorer_compatibility"), dict
    ):
        ec = payload["explorer_compatibility"]
        payload = {
            "case": ec.get("case") or {},
            "related": ec.get("related") or {},
            "thread": ec.get("timeline") or ec.get("thread") or [],
        }
    case = payload.get("case") or {}
    related = payload.get("related") or {}
    f = {label: case.get(api) for label, api in CASE_FIELDS.items()}
    f["account_name"] = related.get("account_name")
    # Asset.SerialNumber is empty in this org; the serial is stored as the Asset Name
    # (e.g. "613", referenced as "SN613" in the Subject). Fall back to it.
    f["instrument_serial_number"] = related.get("asset_serial_number") or related.get(
        "asset_name"
    )

    # Name policy: only the customer contact name is abbreviated (in fields and free
    # text); staff names (FAS / Case manager) stay full.
    contact_raw = (f.get("contact_name") or "").strip()
    contact = abbreviate_name(contact_raw) if (clean and contact_raw) else contact_raw
    customer_names = [contact_raw] if contact_raw else []

    def ft(
        text: str | None,
    ) -> str:  # scrub free text: remove emails, abbreviate contact
        text = text or ""
        return scrub_text(text, customer_names) if clean else text

    number = f.get("case_number") or case.get("Id") or "unknown"
    subject = ft((f.get("subject") or "").strip())
    title = f"Case {number}: {subject}".strip()

    lines = [f"# {title}"]
    for line in (
        _join([("Account", f.get("account_name")), ("Instrument", _instrument(f))]),
        _join(
            [
                ("Created", f.get("created_date")),
                ("Type", f.get("case_type")),
                ("Category", f.get("case_category")),
            ]
        ),
        _join(
            [
                ("FAS", f.get("fas")),
                ("Case manager", f.get("case_manager")),
                ("Contact", contact),
            ]
        ),
    ):
        if line:
            lines.append(line)
    if desc := f.get("description"):
        lines.append(f"\n## Description\n{ft(desc.strip())}")
    if summary := f.get("case_summary"):
        lines.append(f"\n## Case summary\n{ft(summary.strip())}")

    thread = payload.get("thread") or []
    if thread:
        lines.append("\n## Thread")
        lines.extend(_format_entry(entry, ft) for entry in thread)

    uri = case.get("Community_Case_URL__c") or case.get("Portal_Case_Link__c")
    if not uri and instance_url and case.get("Id"):
        uri = f"{instance_url.rstrip('/')}/lightning/r/Case/{case['Id']}/view"

    metadata = {
        "case_number": number,
        "account_name": f.get("account_name"),
        "instrument_type": f.get("instrument_type"),
        "instrument_serial_number": f.get("instrument_serial_number"),
        "instrument_sw_version": f.get("instrument_sw_version"),
        "case_type": f.get("case_type"),
        "case_category": f.get("case_category"),
        "fas": f.get("fas"),
        "case_manager": f.get("case_manager"),
        "contact_name": contact or None,
        "created": f.get("created_date"),
        "source_counts": payload.get("sources"),
        "pii_cleaned": clean,
    }
    return NormalizedDoc(
        id=f"sfcase:{number}",
        source="salesforce.case",
        title=title,
        text="\n".join(lines).strip(),
        metadata=metadata,
        uri=uri,
    )


def _instrument(f: dict[str, Any]) -> str | None:
    parts = []
    if f.get("instrument_type"):
        parts.append(str(f["instrument_type"]))
    if f.get("instrument_serial_number"):
        parts.append(f"SN {f['instrument_serial_number']}")
    if f.get("instrument_sw_version"):
        parts.append(f"SW {f['instrument_sw_version']}")
    return " ".join(parts) or None


def _join(pairs: list[tuple[str, Any]]) -> str:
    return " | ".join(f"{label}: {value}" for label, value in pairs if value)


def _format_entry(entry: dict[str, Any], ft) -> str:
    label = entry.get("source", "?")
    if entry.get("direction"):
        label = f"{label}/{entry['direction']}"
    subject = f" — {ft(entry['subject'])}" if entry.get("subject") else ""
    body = ft((entry.get("body") or "").strip())
    return f"\n[{label} · {entry.get('at', '')}]{subject}\n{body}"

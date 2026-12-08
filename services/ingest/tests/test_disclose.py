"""Entity-disclosure pure logic (no LanceDB): header fact parsing + entity derivation."""

from patronus_ingest.entities import case_entities, parse_case_facts

HEADER = (
    "# Case 00003398: Customer reporting Aspen (SN613) could not boot up correctly\n"
    "Account: Sinobay biotech | Instrument: Arbor Aspen SN 613 SW Arbor 3.1.5\n"
    "Created: 2026-07-21T12:18:13.000+0000 | Type: Problem | Category: Hardware\n"
    "FAS: Leo He | Case manager: Brown Hao\n"
    "\n## Description\nThe customer barely uses this unit...\n"
)


def test_parse_case_facts_extracts_curated_header_fields():
    facts = parse_case_facts(HEADER)
    got = {f["label"]: f["value"] for f in facts}
    assert (
        got["Subject"] == "Customer reporting Aspen (SN613) could not boot up correctly"
    )
    assert got["Account"] == "Sinobay biotech"
    assert got["Instrument"] == "Arbor Aspen SN 613 SW Arbor 3.1.5"
    assert got["FAS"] == "Leo He"
    assert got["Case manager"] == "Brown Hao"
    # Stops at the first "## " section — Description body is NOT a fact.
    assert "Description" not in got


def test_parse_case_facts_tolerates_missing_header():
    assert parse_case_facts("") == []
    assert parse_case_facts("no case header here") == []


def test_entities_are_unique_cases_from_retrieval():
    hits = [
        {"case_number": "00003398", "text": "x"},
        {"case_number": "00003398", "text": "y"},  # dup -> collapsed
        {"case_number": "00003401", "text": "z"},
        {"case_number": "", "text": "no case"},  # skipped
    ]
    ents = case_entities(hits)
    assert ents == [
        {"type": "case", "ref": "00003398", "label": "Case 00003398"},
        {"type": "case", "ref": "00003401", "label": "Case 00003401"},
    ]


# --- document disclosure (pure helpers + the safety guard) ---


def test_doc_type_label_infers_from_title() -> None:
    from patronus_ingest.rag import _doc_type_label

    assert _doc_type_label("Maple Manual") == "Reference manual"
    assert _doc_type_label("BIO 50038 Electroloading Procedure") == "Procedure / SOP"
    assert _doc_type_label("SW3.1 Upgrade Instructions") == "Work instruction"
    assert _doc_type_label("Arbor Software 4.2 Release Notes") == "Release notes"
    assert _doc_type_label("Some Untitled File") == "Document"


def test_doc_covers_drops_heading_and_truncates() -> None:
    from patronus_ingest.rag import _doc_covers

    rows = [
        {
            "text": "# Aspen Manual\nThis manual covers installation, calibration and routine maintenance of the Aspen system in the field."
        }
    ]
    covers = _doc_covers(rows, limit=40)
    assert not covers.startswith("#")
    assert covers.startswith("This manual covers")
    assert covers.endswith("…") and len(covers) <= 41
    assert _doc_covers([]) == ""


def test_get_doc_rejects_unsafe_ids_without_db() -> None:
    from patronus_ingest import store

    # The guard returns [] before touching the table, so db can be None for these.
    assert store.get_doc(None, "doc:x' OR '1'='1") == []
    assert store.get_doc(None, "doc:x\\y") == []
    assert store.get_doc(None, "") == []
    assert store.get_doc(None, "d" * 200) == []


def test_doc_status_and_confidentiality_from_source_path() -> None:
    from patronus_ingest.rag import _doc_confidentiality, _doc_status

    assert (
        _doc_status(
            "Mika/Documents/Level III (Work instructions)/Biological/DRAFT/BIO 50070.docx"
        )
        == "Draft"
    )
    assert (
        _doc_status("Mika/Documents/Level III/QC/APPROVED/Field Resources/MAN.pdf")
        == "Approved"
    )
    assert (
        _doc_status("Mika/Documents/Level III/Biological/ARCHIVED/Maple Manual.pdf")
        == "Archived"
    )
    assert _doc_status("Mika/Documents/Troubleshoot/Arbor.pdf") == ""
    assert (
        _doc_confidentiality(
            "Mika/Documents/.../MAN 30019 REV 4.0-REDACTED-CONFIDENTIAL.pdf"
        )
        == "Confidential"
    )
    assert (
        _doc_confidentiality("Mika/Documents/Troubleshoot/Arbor.pdf") == "Proprietary"
    )

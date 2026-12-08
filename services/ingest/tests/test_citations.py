"""Tests for structured citation + provenance-label construction (stdlib unittest — no LLM/LanceDB)."""

import unittest

from patronus_ingest.citations import build_citations, source_label


class SourceLabelTest(unittest.TestCase):
    def test_case_label(self) -> None:
        self.assertEqual(source_label({"case_number": "00003398"}), "[Case 00003398] ")

    def test_document_label(self) -> None:
        self.assertEqual(
            source_label({"title": "Arbor Cleaning Guidelines"}),
            "[Doc: Arbor Cleaning Guidelines] ",
        )

    def test_case_wins_over_title(self) -> None:
        self.assertEqual(source_label({"case_number": "1", "title": "X"}), "[Case 1] ")

    def test_empty_or_blank(self) -> None:
        self.assertEqual(source_label({}), "")
        self.assertEqual(source_label({"case_number": "", "title": ""}), "")
        self.assertEqual(source_label({"case_number": None, "title": None}), "")


class BuildCitationsTest(unittest.TestCase):
    def test_case_cites_as_salesforce(self) -> None:
        self.assertEqual(
            build_citations([{"case_number": "00003398"}]),
            [
                {
                    "ref": "00003398",
                    "label": "Case 00003398",
                    "source_type": "salesforce",
                }
            ],
        )

    def test_document_cites_as_manual_by_title(self) -> None:
        self.assertEqual(
            build_citations(
                [
                    {
                        "title": "Arbor Cleaning Guidelines",
                        "doc_id": "doc:arbor-cleaning-guidelines",
                    }
                ]
            ),
            [
                {
                    "ref": "doc:arbor-cleaning-guidelines",
                    "label": "Arbor Cleaning Guidelines",
                    "source_type": "manual",
                }
            ],
        )

    def test_document_without_doc_id_uses_title_as_ref(self) -> None:
        self.assertEqual(build_citations([{"title": "SOP-12"}])[0]["ref"], "SOP-12")

    def test_dedupe_preserves_first_seen_order(self) -> None:
        hits = [
            {"case_number": "1"},
            {"title": "Doc A"},
            {"case_number": "1"},
            {"title": "Doc A"},
            {"case_number": "2"},
        ]
        self.assertEqual([c["ref"] for c in build_citations(hits)], ["1", "Doc A", "2"])

    def test_mixed_case_and_document(self) -> None:
        cites = build_citations([{"case_number": "9"}, {"title": "Manual"}])
        self.assertEqual({c["source_type"] for c in cites}, {"salesforce", "manual"})

    def test_hits_with_neither_are_skipped(self) -> None:
        self.assertEqual(build_citations([{"text": "orphan"}, {}]), [])

    def test_empty(self) -> None:
        self.assertEqual(build_citations([]), [])


if __name__ == "__main__":
    unittest.main()

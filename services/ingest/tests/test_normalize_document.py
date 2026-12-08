"""Tests for normalize_document — cleaned Markdown -> NormalizedDoc (stdlib unittest, no LanceDB)."""

import unittest

from patronus_ingest.normalize import normalize_document

CLEANED_MD = """# Arbor Cleaning Guidelines

## Document Overview
- **Document Type:** PDF
- **Source Path:** Mika/Documents/Level III/Arbor Cleaning.pdf
- **Processed Date:** 2026-08-15T10:00:00+02:00

## Metadata & Document Attributes
- **image_extraction_note:** pdfimages: kept 7 content images (dropped smasks/tiny from 31 assets)
- **extraction_note:** converted via textutil

## Content & Text Body

Power down the instrument before cleaning the electrode assembly.
Contact support@example.com if the fault persists.
"""


class NormalizeDocumentTest(unittest.TestCase):
    def test_title_from_h1(self) -> None:
        self.assertEqual(
            normalize_document(CLEANED_MD, "x.md").title, "Arbor Cleaning Guidelines"
        )

    def test_source_is_document_not_case(self) -> None:
        doc = normalize_document(CLEANED_MD, "x.md")
        self.assertEqual(doc.source, "document")
        self.assertTrue(doc.id.startswith("doc:"))

    def test_strips_overview_boilerplate_and_internal_path(self) -> None:
        # The cleaner's overview block (type/path/date) must NOT enter the corpus — no internal paths.
        text = normalize_document(CLEANED_MD, "x.md").text
        self.assertNotIn("Source Path", text)
        self.assertNotIn("Mika/Documents", text)
        self.assertNotIn("Processed Date", text)

    def test_strips_internal_metadata_notes(self) -> None:
        # The "Metadata & Document Attributes" block is internal processing noise — must not pollute chunks.
        text = normalize_document(CLEANED_MD, "x.md").text
        self.assertNotIn("image_extraction_note", text)
        self.assertNotIn("pdfimages", text)
        self.assertNotIn("extraction_note", text)

    def test_keeps_content_body(self) -> None:
        self.assertIn(
            "Power down the instrument", normalize_document(CLEANED_MD, "x.md").text
        )

    def test_scrubs_emails(self) -> None:
        self.assertNotIn(
            "support@example.com", normalize_document(CLEANED_MD, "x.md").text
        )

    def test_title_fallback_to_filename(self) -> None:
        self.assertEqual(
            normalize_document("no heading here", "/path/to/My_SOP.md").title, "My_SOP"
        )

    def test_id_comes_from_the_file_not_the_title(self) -> None:
        # id is stable per source file (so a title/content edit upserts, not orphans); the title slug
        # is metadata only.
        doc = normalize_document("# A/B Test (v2)!", "/path/My_SOP-v3.md")
        self.assertEqual(doc.id, "doc:my-sop-v3")
        self.assertEqual(doc.metadata["doc_slug"], "a-b-test-v2")

    def test_id_stable_when_title_changes(self) -> None:
        a = normalize_document("# Manual", "/docs/cfl-2.md")
        b = normalize_document("# Manual (revised)", "/docs/cfl-2.md")
        self.assertEqual(
            a.id, b.id
        )  # same file -> same doc_id -> re-ingest replaces cleanly

    def test_uri_is_source_path(self) -> None:
        self.assertEqual(normalize_document(CLEANED_MD, "Mika/x.md").uri, "Mika/x.md")

    def test_empty_markdown_falls_back_to_filename(self) -> None:
        self.assertEqual(normalize_document("", "/p/empty.md").title, "empty")


if __name__ == "__main__":
    unittest.main()


class StripVisualAssetsTest(unittest.TestCase):
    def test_strips_image_filename_section(self) -> None:
        md = (
            "# Arbor Manual\n\n## Content & Text Body\n\nReseat the SBC board.\n\n"
            "## Visual Assets & Ollama Vision Analysis\n\n"
            "### Image Asset 1: `manual-pdfimg-001-000.jpg`\n\n"
            "![manual-pdfimg-001-000.jpg](assets/manual-pdfimg-001-000.jpg)\n"
        )
        text = normalize_document(md, "x.md").text
        self.assertIn("Reseat the SBC board", text)  # body kept
        self.assertNotIn("Visual Assets", text)  # section header stripped
        self.assertNotIn(
            "pdfimg-001-000", text
        )  # image filenames must not enter the corpus
        self.assertNotIn("assets/", text)

"""Tests for the Salesforce case normalizer (stdlib unittest — no external deps)."""

import json
import unittest
from pathlib import Path

from patronus_ingest.normalize import normalize_case_thread

FIXTURE = Path(__file__).parent / "fixtures" / "sample_case_thread.json"


class NormalizeCaseThreadTest(unittest.TestCase):
    def setUp(self) -> None:
        self.payload = json.loads(FIXTURE.read_text(encoding="utf-8"))
        self.doc = normalize_case_thread(
            self.payload, instance_url="https://acme.my.salesforce.com"
        )
        self.meta = self.doc.metadata

    def test_identity_and_title(self) -> None:
        self.assertEqual(self.doc.id, "sfcase:00099999")
        self.assertEqual(self.doc.source, "salesforce.case")
        self.assertIn("00099999", self.doc.title)

    def test_curated_fields_extracted(self) -> None:
        self.assertEqual(self.meta["account_name"], "Acme Bio, Inc.")
        self.assertEqual(self.meta["instrument_type"], "Arbor Aspen")
        self.assertEqual(
            self.meta["instrument_serial_number"], "613"
        )  # from Asset.Name fallback
        self.assertEqual(self.meta["instrument_sw_version"], "Arbor 3.1.5")
        self.assertEqual(self.meta["case_type"], "Instrument Issue")
        self.assertEqual(self.meta["case_category"], "Hardware")
        self.assertEqual(self.meta["fas"], "Leo He")
        self.assertEqual(self.meta["case_manager"], "Brown Hao")

    def test_curated_fields_rendered_in_text(self) -> None:
        for expected in (
            "Acme Bio, Inc.",
            "Arbor Aspen",
            "SN 613",
            "Arbor 3.1.5",
            "Instrument Issue",
            "Hardware",
            "## Description",
            "## Case summary",
            "## Thread",
            "Replaced fuse F3",
        ):
            self.assertIn(expected, self.doc.text)

    def test_staff_names_kept_full(self) -> None:
        # FAS and Case manager are internal staff — not abbreviated, in fields or text
        self.assertIn("Leo He", self.doc.text)  # incl. inside a feed comment
        self.assertIn("Brown Hao", self.doc.text)
        self.assertNotIn("Leo H.", self.doc.text)
        self.assertNotIn("Brown H.", self.doc.text)

    def test_customer_contact_abbreviated(self) -> None:
        self.assertEqual(self.meta["contact_name"], "Alicia R.")
        self.assertNotIn("Alicia Roig", self.doc.text)  # incl. Subject + feed post
        self.assertNotIn("Alicia Roig", self.doc.title)
        self.assertIn("Alicia R.", self.doc.text)

    def test_emails_removed_phones_kept(self) -> None:
        self.assertNotIn("alicia.roig@example.com", self.doc.text)
        self.assertIn("[email]", self.doc.text)
        self.assertIn("555-123-4567", self.doc.text)
        self.assertTrue(self.meta["pii_cleaned"])

    def test_uri_falls_back_to_instance_url(self) -> None:
        self.assertTrue(self.doc.uri.endswith("/Case/5000000000ABCDEAA1/view"))


if __name__ == "__main__":
    unittest.main()


class CleanerFlatSchemaUnwrapTest(unittest.TestCase):
    """Regression for the flat-schema collision: the .mhtml cleaner emits a FLAT payload with the ingestable
    nested shape under ``explorer_compatibility`` (thread named ``timeline``). Before the fix, normalize read
    the missing top-level ``case``, so every case became ``sfcase:unknown`` and 30 cases collapsed to 1 on
    upsert. The normalizer now unwraps ``explorer_compatibility`` when there is no top-level ``case``."""

    def _flat(self, number: str) -> dict:
        return {
            "case_number": number,  # flat leftover top-level fields (ignored by the normalizer)
            "subject": "Boot failure",
            "explorer_compatibility": {
                "case": {
                    "CaseNumber": number,
                    "Subject": "Boot failure",
                    "Description": "No display after a CMOS swap.",
                },
                "related": {"account_name": "Acme Bio", "asset_name": "SN613"},
                "timeline": [
                    {
                        "source": "Email",
                        "author": "FSE",
                        "at": "01JUL2026",
                        "body": "Error 190 on boot.",
                    }
                ],
            },
        }

    def test_flat_cleaner_payload_yields_distinct_case_id(self) -> None:
        doc = normalize_case_thread(self._flat("00003374"))
        self.assertEqual(doc.id, "sfcase:00003374")  # NOT sfcase:unknown
        self.assertEqual(doc.source, "salesforce.case")
        self.assertIn("00003374", doc.title)

    def test_timeline_mapped_into_thread(self) -> None:
        doc = normalize_case_thread(self._flat("00003392"))
        self.assertIn("## Thread", doc.text)
        self.assertIn("Error 190 on boot.", doc.text)

    def test_two_flat_cases_do_not_collide(self) -> None:
        a = normalize_case_thread(self._flat("00003300"))
        b = normalize_case_thread(self._flat("00003301"))
        self.assertNotEqual(a.id, b.id)  # the original bug: both were sfcase:unknown

    def test_explorer_nested_payload_left_untouched(self) -> None:
        doc = normalize_case_thread(
            {
                "case": {"CaseNumber": "00001111", "Subject": "X"},
                "related": {},
                "thread": [],
            }
        )
        self.assertEqual(doc.id, "sfcase:00001111")

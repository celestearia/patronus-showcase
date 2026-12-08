"""Tests for free-text PII scrubbing (stdlib unittest)."""

import unittest

from patronus_ingest.scrub import abbreviate_name, scrub_text


class ScrubTest(unittest.TestCase):
    def test_email_removed(self) -> None:
        out = scrub_text("reach me at alicia.roig@example.com today")
        self.assertNotIn("alicia.roig@example.com", out)
        self.assertIn("[email]", out)

    def test_phone_kept(self) -> None:
        text = "call +1 555-123-4567 or 5551234567"
        self.assertEqual(scrub_text(text), text)  # phones untouched

    def test_name_abbreviated(self) -> None:
        out = scrub_text("Alicia Roig opened the case", known_names=["Alicia Roig"])
        self.assertIn("Alicia R.", out)
        self.assertNotIn("Alicia Roig", out)

    def test_name_reversed_order(self) -> None:
        out = scrub_text("Contact: Roig, Alicia", known_names=["Alicia Roig"])
        self.assertIn("Alicia R.", out)
        self.assertNotIn("Roig, Alicia", out)

    def test_abbreviate_helper(self) -> None:
        self.assertEqual(abbreviate_name("Alicia Roig"), "Alicia R.")
        self.assertEqual(abbreviate_name("Cher"), "Cher")  # single token unchanged

    def test_non_name_terms_untouched(self) -> None:
        # known-name approach must not mangle product/company terms
        out = scrub_text(
            "High Voltage unit on the Processing Assembly", known_names=["Alicia Roig"]
        )
        self.assertEqual(out, "High Voltage unit on the Processing Assembly")


if __name__ == "__main__":
    unittest.main()

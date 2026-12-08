"""Tests for contextual-retrieval enrichment (stdlib unittest — no real Ollama; fail-open verified)."""

import unittest

from patronus_ingest.enrich import enrich_for_embedding, generate_context


class EnrichForEmbeddingTest(unittest.TestCase):
    def test_prepends_context_to_the_chunk(self) -> None:
        self.assertEqual(
            enrich_for_embedding(
                "A manual about electrode cleaning",
                "wipe the electrode with a dry cloth",
            ),
            "A manual about electrode cleaning\n\nwipe the electrode with a dry cloth",
        )

    def test_no_context_leaves_the_chunk_unchanged(self) -> None:
        self.assertEqual(
            enrich_for_embedding("", "wipe the electrode"), "wipe the electrode"
        )
        self.assertEqual(
            enrich_for_embedding("   \n ", "wipe the electrode"), "wipe the electrode"
        )


class GenerateContextFailOpenTest(unittest.TestCase):
    def test_unreachable_ollama_returns_empty_not_raise(self) -> None:
        # A dead endpoint must fail OPEN (return "") so a context miss never aborts an ingest batch.
        self.assertEqual(
            generate_context(
                "Arbor Aspen Manual", "cleaning procedures", url="http://127.0.0.1:1"
            ),
            "",
        )

    def test_empty_inputs_are_safe(self) -> None:
        self.assertEqual(generate_context("", "", url="http://127.0.0.1:1"), "")


if __name__ == "__main__":
    unittest.main()

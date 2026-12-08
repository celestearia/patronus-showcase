"""Tests for the chunker (stdlib unittest — no external deps)."""

import unittest

from patronus_ingest.chunk import chunk_document
from patronus_ingest.models import NormalizedDoc


def _doc(text: str) -> NormalizedDoc:
    return NormalizedDoc(
        id="sfcase:1",
        source="salesforce.case",
        title="Case 1: x",
        text=text,
        metadata={"case_number": "1"},
    )


class ChunkTest(unittest.TestCase):
    def test_small_case_is_one_chunk(self) -> None:
        chunks = chunk_document(_doc("# Case 1: x\nStatus: Closed\n\nShort body."))
        self.assertEqual(len(chunks), 1)
        self.assertEqual(chunks[0].id, "sfcase:1#0")
        self.assertEqual(chunks[0].metadata["title"], "Case 1: x")

    def test_large_case_splits_and_each_chunk_keeps_header(self) -> None:
        header = "# Case 1: x\nStatus: Closed"
        paras = "\n\n".join(f"Paragraph {i} " + "word " * 80 for i in range(12))
        chunks = chunk_document(_doc(f"{header}\n\n{paras}"), max_chars=800)
        self.assertGreater(len(chunks), 1)
        for c in chunks:
            self.assertLessEqual(len(c.text), 1000)
            self.assertTrue(c.text.startswith("# Case 1: x"))  # self-contained

    def test_chunk_indices_are_sequential(self) -> None:
        paras = "\n\n".join("word " * 100 for _ in range(10))
        chunks = chunk_document(
            _doc(f"# Case 1: x\nStatus: Open\n\n{paras}"), max_chars=700
        )
        self.assertEqual([c.index for c in chunks], list(range(len(chunks))))


if __name__ == "__main__":
    unittest.main()

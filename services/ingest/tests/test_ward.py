"""Brutal tests for the panic-button ward detection (stdlib unittest — no LLM or corpus needed).

The buffering in ward.classify_stream is the subtle part: the sentinel can arrive split across
tokens or behind leading whitespace, and a normal answer that merely quotes the sentinel must NOT
ward. These probe those edges, not just the happy path.
"""

import unittest

from patronus_ingest import ward


def _events(pieces: list[str]) -> list[tuple[str, str]]:
    return list(ward.classify_stream(pieces))


class IsWardedTest(unittest.TestCase):
    def test_bare_sentinel_is_warded(self) -> None:
        self.assertTrue(ward.is_warded("[[PROTEGO]]"))

    def test_leading_whitespace_and_newlines_still_warded(self) -> None:
        self.assertTrue(ward.is_warded("  \n\t [[PROTEGO]]"))

    def test_trailing_content_after_sentinel_still_warded(self) -> None:
        # Model appended chatter after the sentinel; the leading token still wards.
        self.assertTrue(ward.is_warded("[[PROTEGO]] nice try"))

    def test_normal_answer_is_not_warded(self) -> None:
        self.assertFalse(ward.is_warded("Reseat the SBC board (Case 00003398)."))

    def test_sentinel_mid_sentence_is_not_warded(self) -> None:
        # Echoing the token mid-answer must not trip the ward — only a leading sentinel counts.
        self.assertFalse(ward.is_warded("The marker is [[PROTEGO]] apparently."))

    def test_empty_and_whitespace_only_are_not_warded(self) -> None:
        self.assertFalse(ward.is_warded(""))
        self.assertFalse(ward.is_warded("   \n  "))


class ClassifyStreamTest(unittest.TestCase):
    def test_single_token_sentinel_wards_and_emits_no_delta(self) -> None:
        self.assertEqual(_events(["[[PROTEGO]]"]), [("warded", "")])

    def test_sentinel_split_across_tokens_wards(self) -> None:
        # Ollama streams token-by-token; the sentinel commonly arrives in pieces.
        self.assertEqual(_events(["[[", "PRO", "TEGO", "]]"]), [("warded", "")])

    def test_leading_newline_before_sentinel_still_wards(self) -> None:
        # Regression: a premature decision on the leading "\n" would misclassify this as a real
        # answer and stream the sentinel as prose. The non-whitespace-length gate prevents that.
        self.assertEqual(_events(["\n\n", "[[PROTEGO]]"]), [("warded", "")])

    def test_normal_answer_streams_all_deltas_no_ward(self) -> None:
        events = _events(["Reseat ", "the SBC ", "board."])
        self.assertNotIn("warded", [kind for kind, _ in events])
        self.assertEqual("".join(text for _, text in events), "Reseat the SBC board.")

    def test_short_answer_shorter_than_sentinel_flushes_as_delta(self) -> None:
        # "Hi." never reaches sentinel length; it must still flush on stream end, not vanish.
        self.assertEqual(_events(["Hi."]), [("delta", "Hi.")])

    def test_answer_quoting_sentinel_midstream_is_not_warded(self) -> None:
        events = _events(["Reseat the ", "[[PROTEGO]]", " board"])
        self.assertNotIn("warded", [kind for kind, _ in events])
        self.assertEqual(
            "".join(text for _, text in events), "Reseat the [[PROTEGO]] board"
        )

    def test_empty_pieces_are_skipped_not_streamed(self) -> None:
        events = _events(["", "Reseat ", "", "board."])
        self.assertTrue(all(text != "" for _, text in events))
        self.assertEqual("".join(text for _, text in events), "Reseat board.")

    def test_empty_stream_yields_nothing(self) -> None:
        self.assertEqual(_events([]), [])

    def test_only_empty_pieces_yields_nothing(self) -> None:
        self.assertEqual(_events(["", "", ""]), [])

    def test_leading_whitespace_then_real_answer_preserves_whitespace(self) -> None:
        # The buffered opening (including its leading whitespace) must flush verbatim once decided.
        events = _events(["  Reseat the SBC board."])
        self.assertEqual("".join(text for _, text in events), "  Reseat the SBC board.")

    def test_wards_at_first_opportunity_and_stops_consuming(self) -> None:
        # A generator that would explode if drawn past the sentinel proves classify_stream stops.
        def pieces():
            yield "[[PROTEGO]]"
            raise AssertionError("classify_stream kept consuming after a ward")

        self.assertEqual(list(ward.classify_stream(pieces())), [("warded", "")])


if __name__ == "__main__":
    unittest.main()

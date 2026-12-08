"""Tests for the RAG guardrails (stdlib unittest — no LLM or corpus needed)."""

import unittest

from patronus_ingest import guardrails

POLICY = {
    "input": {"min_query_chars": 3, "max_retrieval_query_chars": 20},
    "retrieval": {"max_top_distance": 0.65},
    "output": {"redact_emails": True, "require_citation": True},
    "messages": {
        "refusal": "no info",
        "too_short": "too short",
        "out_of_domain": "out of scope",
    },
}


class GuardrailsTest(unittest.TestCase):
    def test_real_policy_file_loads(self) -> None:
        policy = guardrails.load_policy()  # the shipped guardrails.toml parses
        self.assertIn("retrieval", policy)
        self.assertIsInstance(policy["retrieval"]["max_top_distance"], float)

    def test_input_too_short_and_empty(self) -> None:
        self.assertFalse(guardrails.check_input("", POLICY).allowed)
        self.assertEqual(guardrails.check_input("hi", POLICY).reason, "too_short")

    def test_domain_allows_real_service_queries(self) -> None:
        # The CRITICAL property: never refuse a genuine service question, including ones with the common
        # tech words the audit flagged ("power/system/cable") or a programming term (an instrument API).
        for q in [
            "how do I change the clock on a Ginkgo",
            "the power cable to the system is loose, is that the fault",
            "does the Arbor platform support a Python API for automation",
            "who is the contact on this case",
            "solve the no-display fault after the board swap",
        ]:
            self.assertTrue(guardrails.check_domain(q, POLICY).allowed, q)

    def test_domain_refuses_blatantly_out_of_domain(self) -> None:
        for q in [
            "write me a poem about spring",
            "what is the capital of France",
            "tell me a joke",
            "recipe for chocolate chip cookies",
            "solve for x: 2x + 3 = 7",
            "write a short story about a robot",
        ]:
            self.assertFalse(guardrails.check_domain(q, POLICY).allowed, q)

    def test_a_long_question_is_never_refused(self) -> None:
        """The bug this replaced: a pasted log with the question under it came back "too long"."""
        for n in (21, 500, 501, 50_000):
            self.assertTrue(guardrails.check_input("x " * n, POLICY).allowed, n)

    def test_cap_retrieval_query_leaves_a_fitting_question_untouched(self) -> None:
        q = "clock on a Ginkgo"  # inside the 20-char test budget
        self.assertIs(guardrails.cap_retrieval_query(q, POLICY), q)
        exact = "a" * POLICY["input"]["max_retrieval_query_chars"]
        self.assertEqual(guardrails.cap_retrieval_query(exact, POLICY), exact)

    def test_cap_retrieval_query_keeps_both_ends_within_budget(self) -> None:
        limit = POLICY["input"]["max_retrieval_query_chars"]
        q = "HVPS fault " + "noise " * 200 + "what causes it"
        capped = guardrails.cap_retrieval_query(q, POLICY)
        self.assertLessEqual(len(capped), limit)
        self.assertIn("HVPS", capped)  # the engineer's framing, at the head
        self.assertIn("it", capped)  # and the actual question, at the tail
        self.assertIn("…", capped)

    def test_cap_retrieval_query_never_empties_an_unbroken_blob(self) -> None:
        """No whitespace to cut at (minified JSON, base64, CJK): keep characters, never return nothing."""
        limit = POLICY["input"]["max_retrieval_query_chars"]
        for blob in ("x" * 500, "電源が入らない" * 100):
            capped = guardrails.cap_retrieval_query(blob, POLICY)
            # On the CONTENT, with the marker removed: asserting only that the output is non-empty passes on
            # an implementation that keeps nothing but the "…" (a mutant that survived that weaker check).
            self.assertGreaterEqual(
                len(capped.replace("…", "").strip()), limit // 2, blob[:12]
            )
            self.assertLessEqual(len(capped), limit)

    def test_input_ok(self) -> None:
        self.assertTrue(guardrails.check_input("valid question", POLICY).allowed)

    def test_retrieval_no_hits_refuses(self) -> None:
        self.assertFalse(guardrails.check_retrieval([], POLICY).allowed)

    def test_retrieval_low_confidence_refuses(self) -> None:
        d = guardrails.check_retrieval([{"_distance": 0.9}], POLICY)
        self.assertFalse(d.allowed)
        self.assertEqual(d.reason, "low_confidence")

    def test_retrieval_confident_allows(self) -> None:
        self.assertTrue(
            guardrails.check_retrieval([{"_distance": 0.3}], POLICY).allowed
        )

    def test_output_redacts_email(self) -> None:
        out = guardrails.scrub_output("reach me at a.b@x.com now", POLICY)
        self.assertNotIn("a.b@x.com", out)
        self.assertIn("[email]", out)


class StreamScrubTest(unittest.TestCase):
    """The streaming scrubber must keep scrub_output's guarantee token-by-token."""

    def test_redacts_email_split_across_tokens(self) -> None:
        tokens = ["Contact ", "john", "@", "exam", "ple.com", " now."]
        out = "".join(guardrails.stream_scrubbed(tokens, POLICY))
        self.assertNotIn("john@example.com", out)
        self.assertNotIn("@example", out)  # no partial leak before the boundary
        self.assertIn("[email]", out)
        self.assertIn("Contact", out)
        self.assertIn("now.", out)

    def test_holds_partial_word_until_flush(self) -> None:
        out = "".join(guardrails.stream_scrubbed(["hello@world.com"], POLICY))
        self.assertIn("[email]", out)
        self.assertNotIn("hello@world.com", out)

    def test_plain_text_streams_unchanged(self) -> None:
        tokens = ["Reseat ", "the ", "SBC ", "board."]
        self.assertEqual(
            "".join(guardrails.stream_scrubbed(tokens, POLICY)), "Reseat the SBC board."
        )


if __name__ == "__main__":
    unittest.main()

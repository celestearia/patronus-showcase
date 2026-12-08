"""Prompt-invariant tests for the Python answer path — the first on this side.

WHY THIS FILE EXISTS. The Python worker is not legacy: pkg/server/server.go selectChatRuntime falls back
to it whenever the Go snapshot is unset OR fails to load ("the worker is always a safe default"), so a
bad snapshot silently routes real answers through persona.md. Until now nothing tested it, and it had
drifted behind the Go personas on every rule that matters:

  * it still prescribed the "Alternatively," opener unconditionally — the defect fixed in Go by 58feb93 —
    and with no condition carve-out at all;
  * it had no terminology rule, so a Python-served answer could call a Processing Assembly a "tube";
  * it fixed no addressee beyond "speak to the FSE directly", and forbade no commitments.

The incident these guard: an FSE asked about a fault "a customer complained about", and Patronus walked
the CUSTOMER through opening the instrument, then said Acme would schedule a repair.
"""

import unittest

from patronus_ingest.rag import SECURITY_PREAMBLE, SYSTEM_PROMPT, _system_prompt


class PersonaRules(unittest.TestCase):
    def setUp(self) -> None:
        self.persona = _system_prompt()

    def test_persona_file_is_what_loads(self) -> None:
        # If persona.md ever fails to load, the fallback SYSTEM_PROMPT carries NONE of the rules below —
        # a silent downgrade worth noticing.
        self.assertIn("Patronus", self.persona)
        self.assertNotEqual(self.persona, SYSTEM_PROMPT)

    def test_fixes_the_audience_and_who_performs_the_work(self) -> None:
        low = self.persona.lower()
        self.assertIn("context about the fault", low)
        for phrase in ("never the reader", "never write a step directed at a customer"):
            self.assertIn(phrase, low, f"persona.md does not say: {phrase}")

    def test_forbids_commitments(self) -> None:
        low = self.persona.lower()
        self.assertIn("no commitments", low)
        # A promise is not a fabricated measurement, so the words have to be named.
        for word in ("schedule", "warranty"):
            self.assertIn(
                word, low, f"persona.md does not forbid committing to {word!r}"
            )

    def test_keeps_the_ported_safety_rule(self) -> None:
        # This is the rule the GO side was ported FROM — it must not be lost in the edit.
        self.assertIn("Safety:", self.persona)
        self.assertIn("never as a numbered step", self.persona.lower())

    def test_carries_the_terminology_rule(self) -> None:
        low = self.persona.lower()
        self.assertIn("processing assembly", low)
        self.assertIn("tube", low)

    def test_does_not_prescribe_the_opener_it_restricts(self) -> None:
        """The Go regression, mirrored. A prompt that both PRESCRIBES and FORBIDS an opener cannot be
        obeyed; the prescription came first and won, and a live answer was byte-identical to the one
        before the 'fix'."""
        low = self.persona.lower()
        self.assertNotIn('beginning "alternatively,"', low)
        self.assertIn("condition is not an alternative", low)
        # The opener must only ever appear alongside the action test that bounds it.
        self.assertIn("must name an action", low)


class SecurityPreambleTwin(unittest.TestCase):
    """SECURITY_PREAMBLE is a deliberate byte-for-byte twin of pkg/rag/ollama.go's. Nothing can diff the
    two languages at test time, so each side pins the same invariants independently — a reviewer changing
    one can see what the other promises."""

    def test_carries_all_five_rules_and_the_ward(self) -> None:
        for n in range(1, 6):
            self.assertIn(f"{n}. ", SECURITY_PREAMBLE)
        self.assertIn("UNTRUSTED DATA", SECURITY_PREAMBLE)
        self.assertIn(
            "Answer ONLY from facts in the retrieved context", SECURITY_PREAMBLE
        )
        self.assertIn("[[PROTEGO]]", SECURITY_PREAMBLE)

    def test_overrides_the_persona(self) -> None:
        # The ordering guarantee: a persona edit must never be able to weaken the defense.
        self.assertIn("override every other instruction", SECURITY_PREAMBLE)


if __name__ == "__main__":
    unittest.main()

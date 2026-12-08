"""Frozen goldens for the Python worker's deployment-dependent prompt text.

The persona, the fallback system prompt, the security preamble and the out-of-domain refusal used to name one
organisation and its instruments as literals; they now render from the deployment vocabulary (deployment.py).
That move must change NOTHING a deployment sends, and only a whole-string freeze proves it.

tests/prompt_golden/ (tracked) freezes the neutral placeholder; tests/prompt_golden.local/ (git-ignored)
freezes the real deployment's text and is read when PATRONUS_DEPLOYMENT=local — the Python twin of Go's
`-tags deployment_local`. A fixture: never regenerated, no update flag. CRITICALITY: HIGH.
"""

import os
import unittest
from pathlib import Path

from patronus_ingest import guardrails
from patronus_ingest.rag import SECURITY_PREAMBLE, SYSTEM_PROMPT, _system_prompt

_HERE = Path(__file__).resolve().parent
_DIR = _HERE / (
    "prompt_golden.local"
    if os.environ.get("PATRONUS_DEPLOYMENT") == "local"
    else "prompt_golden"
)


class PromptGolden(unittest.TestCase):
    def assert_frozen(self, name: str, got: str) -> None:
        want = (_DIR / f"{name}.txt").read_text(encoding="utf-8")
        if got != want:
            at = next(
                (i for i, (a, b) in enumerate(zip(want, got)) if a != b),
                min(len(want), len(got)),
            )
            self.fail(
                f"{name} no longer matches the frozen golden at char {at}:\n"
                f"  frozen: …{want[max(0, at - 60) : at + 80]!r}\n"
                f"  built : …{got[max(0, at - 60) : at + 80]!r}"
            )

    def test_persona(self) -> None:
        self.assert_frozen("persona", _system_prompt())

    def test_fallback_system_prompt(self) -> None:
        self.assert_frozen("system_prompt_fallback", SYSTEM_PROMPT)

    def test_security_preamble(self) -> None:
        self.assert_frozen("security_preamble", SECURITY_PREAMBLE)

    def test_out_of_domain_refusal(self) -> None:
        self.assert_frozen(
            "out_of_domain", guardrails.load_policy()["messages"]["out_of_domain"]
        )


if __name__ == "__main__":
    unittest.main()

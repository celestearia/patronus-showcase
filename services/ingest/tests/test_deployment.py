"""Adversarial tests for the deployment vocabulary loader (deployment.py)."""

import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from patronus_ingest import deployment


def _write_pkg(root: Path, vocab: dict, taxonomy: dict, suffix: str = ".json") -> None:
    (root / "deployment" / "data").mkdir(parents=True)
    (root / "taxonomy" / "data").mkdir(parents=True)
    (root / "deployment" / "data" / f"vocabulary{suffix}").write_text(json.dumps(vocab))
    (root / "taxonomy" / "data" / f"instruments{suffix}").write_text(
        json.dumps(taxonomy)
    )


VOCAB = {
    "organisation": {"name": "Orbit", "possessive": "Orbit's", "article": "an"},
    "product_family": {"name": "Halo"},
    "ticket_system": {"record_noun_plural": "tickets"},
}
TAXONOMY = {
    "families": [{"id": "halo", "members": ["one", "two", "solo"]}],
    "instruments": [
        {"id": "two", "name": "Two", "flow_line": True},
        {"id": "one", "name": "One", "flow_line": True},
        {"id": "solo", "name": "Solo", "flow_line": False},
    ],
}


class LoaderTests(unittest.TestCase):
    def setUp(self) -> None:
        deployment.load.cache_clear()
        self.addCleanup(deployment.load.cache_clear)
        self.tmp = Path(tempfile.mkdtemp())

    def load_with(self, env: dict) -> deployment.Vocabulary:
        with mock.patch.dict(os.environ, env, clear=False):
            deployment.load.cache_clear()
            return deployment.load()

    def test_the_tracked_placeholder_is_what_loads_by_default(self) -> None:
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("PATRONUS_DEPLOYMENT", None)
            os.environ.pop("PATRONUS_PKG_DIR", None)
            deployment.load.cache_clear()
            v = deployment.load()
        self.assertEqual(v.organisation, "Acme")
        self.assertEqual(v.organisation_with_article, "an Acme")

    def test_flow_instruments_follow_family_order_not_file_order(self) -> None:
        _write_pkg(self.tmp, VOCAB, TAXONOMY)
        v = self.load_with(
            {"PATRONUS_PKG_DIR": str(self.tmp), "PATRONUS_DEPLOYMENT": ""}
        )
        self.assertEqual(v.flow_instruments, ("One", "Two"))
        self.assertEqual(v.example_manual, "Halo One Operating Manual")

    def test_local_opt_in_reads_the_local_files_only(self) -> None:
        local = dict(
            VOCAB, organisation={"name": "Real", "possessive": "Real's", "article": "a"}
        )
        _write_pkg(self.tmp, VOCAB, TAXONOMY)
        (self.tmp / "deployment" / "data" / "vocabulary.local.json").write_text(
            json.dumps(local)
        )
        (self.tmp / "taxonomy" / "data" / "instruments.local.json").write_text(
            json.dumps(TAXONOMY)
        )
        self.assertEqual(
            self.load_with(
                {"PATRONUS_PKG_DIR": str(self.tmp), "PATRONUS_DEPLOYMENT": "local"}
            ).organisation,
            "Real",
        )
        self.assertEqual(
            self.load_with(
                {"PATRONUS_PKG_DIR": str(self.tmp), "PATRONUS_DEPLOYMENT": ""}
            ).organisation,
            "Orbit",
        )

    def test_local_opt_in_without_the_overlay_fails_loudly(self) -> None:
        _write_pkg(self.tmp, VOCAB, TAXONOMY)
        with self.assertRaises(FileNotFoundError):
            self.load_with(
                {"PATRONUS_PKG_DIR": str(self.tmp), "PATRONUS_DEPLOYMENT": "local"}
            )

    def test_invalid_vocabularies_are_refused(self) -> None:
        cases = {
            "bad article": dict(
                VOCAB, organisation={"name": "X", "possessive": "X's", "article": "the"}
            ),
            "blank name": dict(
                VOCAB, organisation={"name": "  ", "possessive": "X's", "article": "a"}
            ),
            "missing family": {k: v for k, v in VOCAB.items() if k != "product_family"},
        }
        for name, vocab in cases.items():
            with self.subTest(name):
                root = self.tmp / name.replace(" ", "_")
                _write_pkg(root, vocab, TAXONOMY)
                with self.assertRaises(ValueError):
                    self.load_with(
                        {"PATRONUS_PKG_DIR": str(root), "PATRONUS_DEPLOYMENT": ""}
                    )

    def test_fewer_than_two_flow_instruments_is_refused(self) -> None:
        solo = {
            "families": TAXONOMY["families"],
            "instruments": [TAXONOMY["instruments"][0]],
        }
        _write_pkg(self.tmp, VOCAB, solo)
        with self.assertRaises(ValueError):
            self.load_with(
                {"PATRONUS_PKG_DIR": str(self.tmp), "PATRONUS_DEPLOYMENT": ""}
            )


class RenderTests(unittest.TestCase):
    V = deployment.Vocabulary(
        "Orbit", "Orbit's", "an", "tickets", "Halo", ("One", "Two")
    )

    def test_every_token_renders(self) -> None:
        out = self.V.render(
            "{{organisation_with_article}} / {{organisation_possessive}} / {{organisation}} / "
            "{{record_noun_plural}} / {{example_manual}}"
        )
        self.assertEqual(
            out, "an Orbit / Orbit's / Orbit / tickets / Halo One Operating Manual"
        )

    def test_an_unknown_placeholder_is_an_error_not_a_hole(self) -> None:
        with self.assertRaises(ValueError):
            self.V.render(
                "for {{organization}} engineers"
            )  # US spelling: a typo, not a token

    def test_text_without_placeholders_is_unchanged(self) -> None:
        for text in ("", "plain", "{single} braces", "unicode — ✓"):
            self.assertEqual(self.V.render(text), text)


if __name__ == "__main__":
    unittest.main()

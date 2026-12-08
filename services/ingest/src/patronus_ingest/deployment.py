"""The deployment's vocabulary, read from the same JSON the Go gateway embeds.

BUSINESS PURPOSE: the Python worker answers when the Go snapshot is unavailable (pkg/server selectChatRuntime),
and its persona, fallback prompt, security preamble and out-of-domain refusal named one organisation and its
instruments as literals. They now render from pkg/deployment/data/vocabulary.json and
pkg/taxonomy/data/instruments.json — one authored source for both languages, so the two answer paths cannot
disagree about whose instruments these are.

WHICH VOCABULARY: the tracked files are a neutral placeholder (Acme / Arbor). A real deployment keeps its own
beside them as *.local.json (git-ignored) and opts in with PATRONUS_DEPLOYMENT=local — the Python twin of the
Go build tag `deployment_local`; the Makefile sets both when the overlay exists. An opt-in rather than
"use the local file if present" keeps tests deterministic: they exercise the tracked placeholder, exactly as CI.

WHERE: the repository's pkg/ by default; PATRONUS_PKG_DIR overrides it (the container mounts pkg/ data there).

CRITICALITY: HIGH — these strings land in the answer persona and the refusal message.
DEPENDENCIES: stdlib only.
"""

from __future__ import annotations

import json
import os
from dataclasses import dataclass
from functools import lru_cache
from pathlib import Path
from typing import Any

_REPO_PKG = Path(__file__).resolve().parents[4] / "pkg"


@dataclass(frozen=True)
class Vocabulary:
    organisation: str
    possessive: str
    article: str
    record_noun_plural: str
    family: str
    flow_instruments: tuple[str, ...]

    @property
    def organisation_with_article(self) -> str:
        return f"{self.article} {self.organisation}"

    @property
    def example_manual(self) -> str:
        """How a citation names a document: '<family> <first flow-line instrument> Operating Manual'."""
        return f"{self.family} {self.flow_instruments[0]} Operating Manual"

    def render(self, template: str) -> str:
        """Substitute {{token}} placeholders; refuse to leave one behind (a hole in a prompt is a defect)."""
        out = template
        for token, value in {
            "organisation": self.organisation,
            "organisation_possessive": self.possessive,
            "organisation_with_article": self.organisation_with_article,
            "record_noun_plural": self.record_noun_plural,
            "example_manual": self.example_manual,
        }.items():
            out = out.replace("{{" + token + "}}", value)
        if "{{" in out:
            start = out.index("{{")
            raise ValueError(
                f"unknown deployment placeholder near: {out[start : start + 40]!r}"
            )
        return out


def _data_file(subdir: str, name: str) -> Path:
    root = Path(os.environ.get("PATRONUS_PKG_DIR") or _REPO_PKG)
    suffix = (
        ".local.json" if os.environ.get("PATRONUS_DEPLOYMENT") == "local" else ".json"
    )
    return root / subdir / "data" / (name + suffix)


def _required(obj: dict[str, Any], *path: str) -> str:
    value: Any = obj
    for key in path:
        value = value.get(key) if isinstance(value, dict) else None
    if not isinstance(value, str) or not value.strip():
        raise ValueError(f"vocabulary: {'.'.join(path)} is missing or empty")
    return value


def _flow_instruments(taxonomy: dict[str, Any]) -> tuple[str, ...]:
    """Flow-line instruments in declared family order — the same walk as Go taxonomy.FlowLineNames."""
    by_id = {inst["id"]: inst for inst in taxonomy.get("instruments", [])}
    names = tuple(
        by_id[member]["name"]
        for family in taxonomy.get("families", [])
        for member in family.get("members", [])
        if member in by_id and by_id[member].get("flow_line")
    )
    if len(names) < 2:
        raise ValueError(
            "taxonomy: fewer than two flow-line instruments; the prompts need two"
        )
    return names


@lru_cache(maxsize=1)
def load() -> Vocabulary:
    """The active vocabulary, read once. Raises on a missing or invalid file rather than degrading."""
    with open(_data_file("deployment", "vocabulary"), encoding="utf-8") as handle:
        vocab = json.load(handle)
    with open(_data_file("taxonomy", "instruments"), encoding="utf-8") as handle:
        taxonomy = json.load(handle)
    article = _required(vocab, "organisation", "article")
    if article not in ("a", "an"):
        raise ValueError(
            f'vocabulary: organisation.article must be "a" or "an", got {article!r}'
        )
    return Vocabulary(
        organisation=_required(vocab, "organisation", "name"),
        possessive=_required(vocab, "organisation", "possessive"),
        article=article,
        record_noun_plural=_required(vocab, "ticket_system", "record_noun_plural"),
        family=_required(vocab, "product_family", "name"),
        flow_instruments=_flow_instruments(taxonomy),
    )

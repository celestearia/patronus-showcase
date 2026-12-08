"""Free-text PII cleaning for the corpus.

BUSINESS PURPOSE: customer PII leaks into free text (Subject, feed bodies), not just
structured contact fields. This scrubs it before text enters the corpus, per the
agreed rules:
  - names  -> first name + last initial   ("Alicia Roig" -> "Alicia R.")
  - emails -> removed                      ("a@b.com"     -> "[email]")
  - phones -> kept as-is
CRITICALITY: HIGH (governance — Docs/adr/0008). Used by normalize.py.

Names use *known-name* redaction: we abbreviate the actual contact names carried on the
record (reliable), rather than guessing names by pattern (which mangles product/company
terms). Names not present in any structured field are a residual gap — see README; broad
coverage would need NER.
"""

from __future__ import annotations

import re
from collections.abc import Iterable

EMAIL_RE = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")
EMAIL_PLACEHOLDER = "[email]"


def abbreviate_name(full_name: str) -> str:
    """ "Alicia Roig" -> "Alicia R.". Single-token names are left unchanged."""
    parts = [p for p in re.split(r"\s+", full_name.strip()) if p]
    if len(parts) < 2:
        return full_name
    return f"{parts[0]} {parts[-1][0]}."


def _name_patterns(full_name: str) -> list[str]:
    """Regexes matching a known name as "First Last" and "Last, First"."""
    parts = [p for p in re.split(r"\s+", full_name.strip()) if p]
    if len(parts) < 2:
        return []
    first, last = re.escape(parts[0]), re.escape(parts[-1])
    return [re.escape(full_name.strip()), rf"{last},\s*{first}"]


def scrub_text(text: str, known_names: Iterable[str] = ()) -> str:
    """Remove emails and abbreviate known personal names. Phone numbers are kept."""
    if not text:
        return text
    text = EMAIL_RE.sub(EMAIL_PLACEHOLDER, text)
    # Longest names first so multi-part names are handled before any sub-part.
    names = sorted(
        {n.strip() for n in known_names if n and len(n.split()) >= 2},
        key=len,
        reverse=True,
    )
    for name in names:
        replacement = abbreviate_name(name)
        for pattern in _name_patterns(name):
            text = re.sub(pattern, replacement, text, flags=re.IGNORECASE)
    return text

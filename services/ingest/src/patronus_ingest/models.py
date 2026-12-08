"""Core data types for the ingest pipeline.

BUSINESS PURPOSE: the normalized-document schema is the seam between connectors and
everything downstream (chunking, embedding, storage) — see Docs/plans/plan.md.
CRITICALITY: HIGH. INTERCONNECTIONS: produced by normalize.py; consumed by chunk.py.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any


@dataclass
class NormalizedDoc:
    """A source record collapsed to a uniform shape, regardless of connector."""

    id: str
    source: str  # e.g. "salesforce.case"
    title: str
    text: str
    metadata: dict[str, Any] = field(default_factory=dict)
    uri: str | None = None


@dataclass
class Chunk:
    """A retrievable slice of a NormalizedDoc, self-contained with its case context."""

    id: str
    doc_id: str
    index: int
    text: str
    metadata: dict[str, Any] = field(default_factory=dict)

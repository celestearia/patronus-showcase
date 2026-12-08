"""Integration tests for incremental ingest — the LanceDB-backed upsert / skip / schema-evolution paths.

These need LanceDB (the local run has it; the lancedb-free quality-gate venv skips them via importorskip).
The `hash` embedding backend keeps them deterministic and Ollama-free.
"""

from __future__ import annotations

import pathlib

import pytest

lancedb = pytest.importorskip(
    "lancedb"
)  # skips the whole module where LanceDB isn't installed
import pyarrow as pa
from patronus_ingest import store
from patronus_ingest.pipeline import ingest_documents


def _write(docs_dir: pathlib.Path, name: str, body: str) -> None:
    (docs_dir / name).write_text(
        f"# {name.removesuffix('.md')}\n\n## Content & Text Body\n{body}\n",
        encoding="utf-8",
    )


def test_ingest_is_incremental_and_upserts_without_orphans(
    tmp_path: pathlib.Path,
) -> None:
    docs = tmp_path / "docs"
    docs.mkdir()
    db = str(tmp_path / "corpus.lance")
    _write(
        docs,
        "alpha.md",
        "Power down the instrument before cleaning the electrode assembly.",
    )
    _write(docs, "beta.md", "Reseat the SBC board if there is no display after boot.")
    glob = [str(docs / "*.md")]

    first = ingest_documents(glob, db, backend="hash")
    assert first["docs"] == 2 and first["skipped"] == 0

    # Re-run identical inputs → everything is skipped (nothing re-embedded).
    again = ingest_documents(glob, db, backend="hash")
    assert again["docs"] == 0 and again["skipped"] == 2

    # Edit ONE doc (content + implicit title) → only it is re-processed; the other is skipped.
    _write(
        docs,
        "beta.md",
        "Completely different: calibrate the pressure sensor and re-run the self test.",
    )
    changed = ingest_documents(glob, db, backend="hash")
    assert changed["docs"] == 1 and changed["skipped"] == 1

    # No duplicates and no orphans: still exactly two documents' worth of chunks, beta on its new text.
    table = store.connect(db).open_table("chunks")
    beta = table.search().where("doc_id = 'doc:beta'").limit(50).to_list()
    assert (
        len(
            {
                r["doc_id"]
                for r in table.search()
                .where("source = 'document'")
                .limit(999)
                .to_list()
            }
        )
        == 2
    )
    assert len(beta) >= 1 and all(
        "calibrate the pressure sensor" in r["text"] for r in beta
    )


def test_schema_evolves_on_reingest_into_an_older_table(tmp_path: pathlib.Path) -> None:
    db = str(tmp_path / "legacy.lance")
    conn = lancedb.connect(db)
    # A table from a PREVIOUS schema version: no `context`, no `fingerprint`.
    old = pa.schema(
        [
            pa.field("id", pa.string()),
            pa.field("doc_id", pa.string()),
            pa.field("index", pa.int32()),
            pa.field("text", pa.string()),
            pa.field("case_number", pa.string()),
            pa.field("title", pa.string()),
            pa.field("source", pa.string()),
            pa.field("uri", pa.string()),
            pa.field("vector", pa.list_(pa.float32(), 256)),
        ]
    )
    conn.create_table(
        "chunks",
        schema=old,
        data=[
            {
                "id": "legacy#0",
                "doc_id": "doc:legacy",
                "index": 0,
                "text": "legacy row",
                "case_number": "",
                "title": "Legacy",
                "source": "document",
                "uri": "legacy.md",
                "vector": [0.0] * 256,
            }
        ],
    )

    docs = tmp_path / "docs"
    docs.mkdir()
    _write(docs, "new.md", "A newly ingested document about instrument maintenance.")
    # Must NOT raise "field 'context' does not exist" — the schema is evolved in place.
    ingest_documents([str(docs / "*.md")], db, backend="hash")

    cols = store.connect(db).open_table("chunks").schema.names
    assert "context" in cols and "fingerprint" in cols

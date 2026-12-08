"""Export the LanceDB corpus to a Go-readable SQLite snapshot.

BUSINESS PURPOSE: the Go query-time RAG (Docs/plans/infra/go-rag-rewrite.md) reads the corpus from a
SQLite snapshot rather than LanceDB (lancedb-go / "Lane B" is a dead end today — no native FTS + it
panics on our lance encoding). Ingestion stays in Python and writes this snapshot; Go loads every row
into memory for exact cosine + BM25. SQLite is the transport + metadata store, NOT the search index.
CRITICALITY: HIGH — this is the Python↔Go corpus contract. Pure-stdlib (sqlite3 + struct), no numpy.
"""

from __future__ import annotations

import os
import sqlite3
import struct
from collections.abc import Iterable, Sequence
from pathlib import Path
from typing import Any

from . import store

# Bump when the schema/column set changes so the Go loader can refuse a snapshot it doesn't understand.
SCHEMA_VERSION = 1

# Columns copied verbatim from a LanceDB chunk row (everything the Go retriever needs), in insert order.
# `surface` is written empty for now — the facet classifier is Phase 3 of the rewrite plan; the column
# exists so the snapshot format is forward-compatible and Go can read it without a later migration.
TEXT_COLUMNS = (
    "id",
    "doc_id",
    "source",
    "case_number",
    "title",
    "uri",
    "image",
    "text",
    "context",
)

_SCHEMA = """
CREATE TABLE chunks (
    id          TEXT PRIMARY KEY,
    doc_id      TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL DEFAULT '',
    case_number TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    uri         TEXT NOT NULL DEFAULT '',
    image       TEXT NOT NULL DEFAULT '',
    text        TEXT NOT NULL DEFAULT '',
    context     TEXT NOT NULL DEFAULT '',
    surface     TEXT NOT NULL DEFAULT '',
    vector      BLOB NOT NULL,
    dim         INTEGER NOT NULL
);
CREATE INDEX idx_chunks_source ON chunks(source);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);

-- Structured-table container. Declared HERE, in the schema literal, because this exporter builds a fresh
-- temp DB and os.replace()s it over the target: a container created by any later step would be destroyed
-- by the next export. Declaring it means a re-export always yields the table, so the only open question is
-- whether it was repopulated -- see TABLES_NOTE below.
--
-- This exporter does NOT populate it (it reads LanceDB chunks, which carry no table structure). The
-- producer is pkg/ingest.IngestDocuments; `tables --sync <cleaned-dir>` repopulates an existing snapshot.
CREATE TABLE doc_tables (
    id           TEXT PRIMARY KEY,
    doc_id       TEXT NOT NULL DEFAULT '',
    title        TEXT NOT NULL DEFAULT '',
    uri          TEXT NOT NULL DEFAULT '',
    page         TEXT NOT NULL DEFAULT '',
    source_kind  TEXT NOT NULL DEFAULT '',
    asset        TEXT NOT NULL DEFAULT '',
    heading      TEXT NOT NULL DEFAULT '',
    header       TEXT NOT NULL DEFAULT '[]',
    n_rows       INTEGER NOT NULL DEFAULT 0,
    n_cols       INTEGER NOT NULL DEFAULT 0,
    quality      TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    updated_at   TEXT NOT NULL DEFAULT ''
);
CREATE TABLE doc_table_rows (
    table_id  TEXT NOT NULL REFERENCES doc_tables(id) ON DELETE CASCADE,
    row_index INTEGER NOT NULL,
    cells     TEXT NOT NULL DEFAULT '[]',
    row_text  TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (table_id, row_index)
);
CREATE INDEX idx_doc_tables_doc ON doc_tables(doc_id);
"""

# TABLES_SCHEMA_VERSION tracks the container independently of SCHEMA_VERSION. SCHEMA_VERSION must stay 1:
# pkg/rag/corpus.go requires exact equality and would refuse to boot otherwise. That is correct here --
# the reader's contract is the `chunks` SELECT, which is unchanged, and it never enumerates sqlite_master.
TABLES_SCHEMA_VERSION = 1

# TABLES_NOTE is written to meta so an operator can tell an empty container from an unpopulated one. A
# snapshot exported by this path has the schema but no rows until the Go producer or `tables --sync` runs.
TABLES_NOTE = "unpopulated-by-python-exporter"


def encode_vector(vector: Sequence[float]) -> bytes:
    """Pack a vector as little-endian float32 bytes — the exact wire format the Go loader decodes.
    float32 matches how LanceDB stores it, so no precision is added or lost in transit."""
    return struct.pack(f"<{len(vector)}f", *vector)


def write_snapshot(
    rows: Iterable[dict[str, Any]], out_path: str | Path, embedding_model: str = ""
) -> dict[str, int]:
    """Write chunk `rows` to a fresh SQLite snapshot at out_path. Returns {rows, dim}.

    `embedding_model` names the model whose vectors these are, and is written to meta. The Go loader
    compares it against its configured embedder and REFUSES a mismatch. Leaving it unset is not harmless:
    the loader refuses an unstamped snapshot outright and tells the operator to re-export with
    --embed-model. It used to GUESS bge-m3 instead, which was worse than refusing -- the guess was
    unfalsifiable, because the candidate embedders share a dimension and no row records which produced
    it, so a qwen-embedded snapshot was rejected at boot while naming a model it never claimed. This key
    is also what stops a snapshot embedded by one model being searched with another, which silently
    produces cross-latent-space distances (the phantom recall@5 of 0.60 that spike_29 chased).

    Pure over its `rows` input (no LanceDB) so it is unit-testable directly. A row missing its vector,
    or with a vector whose length disagrees with the first row's, is a hard error — a dropped or
    ragged chunk would silently corrupt retrieval parity, so we fail closed rather than skip.
    """
    out = Path(out_path)
    out.parent.mkdir(parents=True, exist_ok=True)
    # Write to a temp DB and atomically rename into place: the snapshot IS the refresh signal for the Go
    # loader (it reloads on the file changing), so a reader must never observe a half-written database.
    tmp = out.with_name(out.name + ".tmp")
    if tmp.exists():
        tmp.unlink()

    try:
        conn = sqlite3.connect(str(tmp))
        try:
            conn.executescript(_SCHEMA)
            dim = -1
            count = 0
            insert = (
                "INSERT INTO chunks (id, doc_id, source, case_number, title, uri, image, text, context, "
                "surface, vector, dim) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)"
            )
            for row in rows:
                vector = row.get("vector")
                if not vector:
                    raise ValueError(
                        f"chunk {row.get('id')!r} has no vector — refusing to export a partial corpus"
                    )
                if dim == -1:
                    dim = len(vector)
                elif len(vector) != dim:
                    raise ValueError(
                        f"chunk {row.get('id')!r} vector dim {len(vector)} != {dim} — ragged corpus, refusing"
                    )
                values: list[Any] = [str(row.get(col) or "") for col in TEXT_COLUMNS]
                values.append("")  # surface — populated in Phase 3
                values.append(encode_vector(vector))
                values.append(dim)
                conn.execute(insert, values)
                count += 1

            if count == 0:
                raise ValueError(
                    "no chunks to export — is the corpus empty / the db path wrong?"
                )

            conn.executemany(
                "INSERT INTO meta (key, value) VALUES (?, ?)",
                [
                    ("schema_version", str(SCHEMA_VERSION)),
                    ("dim", str(dim)),
                    ("row_count", str(count)),
                    ("tables_schema_version", str(TABLES_SCHEMA_VERSION)),
                    ("tables_populated", TABLES_NOTE),
                ]
                + ([("embedding_model", embedding_model)] if embedding_model else []),
            )
            conn.commit()
        finally:
            conn.close()
        os.replace(
            tmp, out
        )  # atomic on POSIX: the Go loader sees either the old snapshot or the new one
        return {"rows": count, "dim": dim}
    except BaseException:
        tmp.unlink(missing_ok=True)  # never leave a half-written temp DB behind
        raise


def export_snapshot(
    db_path: str, out_path: str, table: str = "chunks", embedding_model: str = ""
) -> dict[str, int]:
    """Read every chunk row (text + metadata + vector) from the LanceDB corpus and write the snapshot.

    `embedding_model` is passed through to meta; see write_snapshot for why omitting it breaks boot."""
    db = store.connect(db_path)
    tbl = db.open_table(table)
    total = tbl.count_rows()
    rows = tbl.search().limit(max(total, 1)).to_list()
    result = write_snapshot(rows, out_path, embedding_model)
    result["out"] = out_path  # type: ignore[assignment]
    return result

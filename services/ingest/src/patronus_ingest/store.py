"""LanceDB chunk store: vector + full-text (BM25) hybrid.

BUSINESS PURPOSE: persist chunks with their embeddings for hybrid retrieval (ADR-0005).
CRITICALITY: HIGH. INPUT: chunk rows + vectors from pipeline.py. OUTPUT: a queryable
LanceDB table.
"""

from __future__ import annotations

import logging
import pathlib
from typing import Any

import lancedb
import pyarrow as pa
from lancedb.index import FTS

LOGGER = logging.getLogger(__name__)
TABLE = "chunks"

# DEFAULT_DB_PATH is ABSOLUTE and derived from this package's own location, not from the process's
# working directory. Both alternatives are traps: "/data/patronus.lance" is the CONTAINER path (the
# Dockerfile and compose set LANCE_DB explicitly, so the code default only ever applies on a host, where
# /data does not exist), and a CWD-relative path is worse still -- lancedb.connect CREATES a missing
# directory, so running the module from the wrong directory would silently build a second, empty corpus
# instead of failing. Resolving from __file__ makes the default the same store from anywhere.
DEFAULT_DB_PATH = str(
    pathlib.Path(__file__).resolve().parents[2] / "data" / "patronus.lance"
)


def _table_exists(db, name: str = TABLE) -> bool:
    """True when `name` is a table in this database.

    Pages through `list_tables()` rather than calling the deprecated `table_names()`, which
    silently caps its result at 10 entries (`limit: int = 10`). That cap is a correctness trap,
    not just a deprecation: past ten tables the corpus table falls off the end of the list and
    every existence check here flips to False — `delete_doc` would no-op (re-ingest duplicates
    chunks instead of replacing them) and `write_chunks` would take the create-table branch on a
    table that already exists.
    """
    token = None
    while True:
        response = db.list_tables(page_token=token) if token else db.list_tables()
        if name in response.tables:
            return True
        token = response.page_token
        if not token:
            return False


def connect(path: str):
    """Open (or create) a LanceDB database at path."""
    return lancedb.connect(path)


def _schema(dim: int) -> pa.Schema:
    return pa.schema(
        [
            pa.field("id", pa.string()),
            pa.field("doc_id", pa.string()),
            pa.field("index", pa.int32()),
            pa.field("text", pa.string()),
            pa.field("case_number", pa.string()),
            pa.field(
                "title", pa.string()
            ),  # human label for citations (case subject or document title)
            pa.field(
                "context", pa.string()
            ),  # LLM-generated retrieval context (contextual retrieval)
            pa.field(
                "fingerprint", pa.string()
            ),  # content+mode hash for idempotent, skip-unchanged ingest
            pa.field("source", pa.string()),
            pa.field("uri", pa.string()),
            pa.field(
                "image", pa.string()
            ),  # asset filename for document.figure rows (else "") — figure rendering
            pa.field("vector", pa.list_(pa.float32(), dim)),
        ]
    )


def write_chunks(db, rows: list[dict[str, Any]], dim: int) -> None:
    """Append chunk rows, creating the table (and a BM25 index) on first write."""
    if not rows:
        return
    if _table_exists(db):
        table = db.open_table(TABLE)
        _evolve_schema(
            table, dim
        )  # tolerate re-ingest into an older table (schema drift)
        table.add(rows)
    else:
        table = db.create_table(TABLE, data=rows, schema=_schema(dim))
    try:
        table.create_index("text", config=FTS(), replace=True)
    except Exception:
        # Best-effort: the BM25/FTS index is a hybrid-retrieval enhancement, not required
        # for vector search. Log and continue rather than fail the whole write.
        LOGGER.warning(
            "BM25/FTS index creation failed; continuing without it", exc_info=True
        )


def delete_doc(db, doc_id: str) -> None:
    """Remove every chunk of one document/case. Called before a re-ingest of that doc so re-ingesting
    REPLACES its chunks instead of duplicating them (idempotent, incremental upsert). No-op if the
    table doesn't exist yet. doc_id is our own id (`doc:slug` / `sfcase:num`); quotes are escaped."""
    if not _table_exists(db):
        return
    safe = doc_id.replace("'", "''")
    db.open_table(TABLE).delete(f"doc_id = '{safe}'")


def has_fingerprint(db, doc_id: str, fingerprint: str) -> bool:
    """True when this exact document version is already in the corpus (same doc_id AND fingerprint), so
    an unchanged input can be skipped on re-ingest. False for a table without the fingerprint column
    (an older corpus) — those docs re-ingest once to gain fingerprints."""
    if not _table_exists(db):
        return False
    table = db.open_table(TABLE)
    if "fingerprint" not in table.schema.names:
        return False
    safe_id = doc_id.replace("'", "''")
    safe_fp = fingerprint.replace("'", "''")
    rows = (
        table.search()
        .where(f"doc_id = '{safe_id}' AND fingerprint = '{safe_fp}'")
        .limit(1)
        .to_list()
    )
    return len(rows) > 0


def _evolve_schema(table, dim: int) -> None:
    """Add any newly-introduced STRING column (e.g. `title`, `context`) that an older table is missing,
    backfilling '' on existing rows — so re-ingesting into a table from a previous schema version does
    NOT fail with "field does not exist". Only string columns are auto-added (vector/int are structural
    and present from creation)."""
    existing = set(table.schema.names)
    for field in _schema(dim):
        if field.name not in existing and pa.types.is_string(field.type):
            table.add_columns({field.name: "''"})


def search(
    db, query_vector: list[float], k: int = 5, where: str | None = None
) -> list[dict[str, Any]]:
    """Vector search (cosine) returning the top-k chunk rows, each with `_distance`.

    `where` is an optional SQL filter applied as a PRE-filter (so k is drawn from the matching subset,
    not truncated after) — used to scope retrieval by source (e.g. cases-only vs. deep search).
    """
    table = db.open_table(TABLE)
    query = table.search(query_vector).distance_type("cosine")
    if where:
        query = query.where(where, prefilter=True)
    return query.limit(k).to_list()


def search_bm25(
    db, query_text: str, k: int = 5, where: str | None = None
) -> list[dict[str, Any]]:
    """Full-text (BM25) search returning top-k matching chunk rows. Best-effort: if the FTS index is
    missing/unsupported, log and degrade to dense-only fusion rather than crash — but never swallow
    silently (conventions: no hidden failures). `where` scopes retrieval by source (see `search`)."""
    if not query_text.strip():
        return []
    try:
        table = db.open_table(TABLE)
        query = table.search(query_text, query_type="fts")
        if where:
            query = query.where(where)
        return query.limit(k).to_list()
    except Exception:
        LOGGER.warning(
            "BM25/FTS search unavailable; degrading to dense-only retrieval",
            exc_info=True,
        )
        return []


def corpus_stats(db) -> dict[str, int]:
    """Corpus overview counts for the admin panel: distinct documents, total chunks, figure units, and
    distinct cases. Reads only the light id/source columns (never the vectors), so it stays cheap. Returns
    zeros when the corpus table does not exist yet."""
    if not _table_exists(db):
        return {"docs": 0, "chunks": 0, "figures": 0, "cases": 0}
    table = db.open_table(TABLE)
    total = table.count_rows()
    rows = (
        table.search()
        .select(["doc_id", "source", "case_number"])
        .limit(max(total, 1))
        .to_list()
    )
    docs = {
        r.get("doc_id")
        for r in rows
        if str(r.get("source") or "").startswith("document") and r.get("doc_id")
    }
    figures = sum(1 for r in rows if r.get("source") == "document.figure")
    cases = {
        str(r.get("case_number"))
        for r in rows
        if r.get("source") == "salesforce.case" and r.get("case_number")
    }
    return {"docs": len(docs), "chunks": total, "figures": figures, "cases": len(cases)}


def get_doc(db, doc_id: str, limit: int = 200) -> list[dict[str, Any]]:
    """All chunks for one document (by doc_id), ordered by index (index 0 is the doc header/body start;
    document.figure rows carry the figures). doc_id is interpolated into a LanceDB filter, so it MUST be a
    validated ref — the gateway allowlists it; we defensively reject a quote/backslash/oversize id here too
    rather than build an unsafe filter, returning [] instead."""
    if not doc_id or len(doc_id) > 160 or "'" in doc_id or "\\" in doc_id:
        return []
    table = db.open_table(TABLE)
    rows = table.search().where(f"doc_id = '{doc_id}'").limit(limit).to_list()
    rows.sort(key=lambda r: r.get("index", 0))
    return rows


def get_case(db, case_number: str, limit: int = 50) -> list[dict[str, Any]]:
    """All chunks for one case, ordered by index (index 0 carries the header + curated facts).

    case_number is interpolated into a LanceDB filter, so callers MUST pass a validated ref
    (digits only) — see the allowlist in web.py / the gateway. We defensively reject anything
    non-numeric here too, returning [] rather than building an unsafe filter.
    """
    if not case_number.isdigit():
        return []
    table = db.open_table(TABLE)
    rows = table.search().where(f"case_number = '{case_number}'").limit(limit).to_list()
    rows.sort(key=lambda r: r.get("index", 0))
    return rows

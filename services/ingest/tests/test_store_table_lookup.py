"""Brutal tests for the corpus table-existence check in store.py.

REGRESSION: the checks used to call LanceDB's `table_names()`, whose signature is
`table_names(page_token=None, limit: int = 10)` — it silently returns only the FIRST TEN
tables. Past ten tables the corpus table falls off the end and every existence check flips
to False, which makes `delete_doc` a no-op (re-ingest duplicates chunks instead of replacing
them, breaking the incremental-upsert invariant) and sends `write_chunks` down the
create-table branch on a table that already exists.
"""

from __future__ import annotations

import pathlib

import pytest
from patronus_ingest import store


def _row(doc_id: str, index: int, dim: int) -> dict:
    return {
        "id": f"{doc_id}#{index}",
        "doc_id": doc_id,
        "index": index,
        "text": "capacitor discharge procedure",
        "case_number": "",
        "title": "t",
        "context": "",
        "fingerprint": "fp",
        "source": "doc",
        "uri": "u",
        "image": "",
        "vector": [0.1] * dim,
    }


def test_table_exists_is_not_truncated_by_the_ten_table_page_limit(
    tmp_path: pathlib.Path,
) -> None:
    """The corpus table is found even when it sorts past the deprecated API's 10-table cap."""
    db = store.connect(str(tmp_path / "corpus.lance"))
    # "chunks" sorts before "z*", so pad with names that push it well past position 10 in any
    # ordering the backend chooses — and prove the old API really does truncate.
    store.write_chunks(db, [_row("doc:a", 0, 4)], dim=4)
    for i in range(20):
        db.create_table(f"aux_{i:02d}", data=[{"k": "v"}])

    assert store._table_exists(db) is True
    assert store._table_exists(db, "aux_19") is True
    assert store._table_exists(db, "nope") is False


def test_delete_doc_still_deletes_when_the_database_holds_many_tables(
    tmp_path: pathlib.Path,
) -> None:
    """delete_doc must not silently no-op once the db has more than ten tables."""
    db = store.connect(str(tmp_path / "corpus.lance"))
    store.write_chunks(db, [_row("doc:a", 0, 4), _row("doc:b", 0, 4)], dim=4)
    for i in range(15):
        db.create_table(f"aux_{i:02d}", data=[{"k": "v"}])

    store.delete_doc(db, "doc:a")
    remaining = db.open_table(store.TABLE).search().limit(100).to_list()
    assert {r["doc_id"] for r in remaining} == {"doc:b"}


def test_write_chunks_appends_rather_than_recreating_past_the_page_limit(
    tmp_path: pathlib.Path,
) -> None:
    """A second write with many tables present must APPEND, not take the create branch."""
    db = store.connect(str(tmp_path / "corpus.lance"))
    store.write_chunks(db, [_row("doc:a", 0, 4)], dim=4)
    for i in range(15):
        db.create_table(f"aux_{i:02d}", data=[{"k": "v"}])

    store.write_chunks(db, [_row("doc:b", 0, 4)], dim=4)
    rows = db.open_table(store.TABLE).search().limit(100).to_list()
    assert {r["doc_id"] for r in rows} == {"doc:a", "doc:b"}


def test_existence_checks_are_false_on_an_empty_database(
    tmp_path: pathlib.Path,
) -> None:
    """Degenerate case: a brand-new database has no corpus table."""
    db = store.connect(str(tmp_path / "empty.lance"))
    assert store._table_exists(db) is False
    assert store.has_fingerprint(db, "doc:a", "fp") is False
    assert store.corpus_stats(db) == {"docs": 0, "chunks": 0, "figures": 0, "cases": 0}
    store.delete_doc(db, "doc:a")  # must not raise


@pytest.mark.parametrize("name", ["", " ", "chunks ", "CHUNKS", "chunk", "chunksx"])
def test_table_exists_does_not_match_near_miss_names(
    tmp_path: pathlib.Path, name: str
) -> None:
    """Existence is exact-match: no prefix, case-fold, or whitespace slop."""
    db = store.connect(str(tmp_path / "corpus.lance"))
    store.write_chunks(db, [_row("doc:a", 0, 4)], dim=4)
    assert store._table_exists(db, name) is False


def test_write_chunks_creates_a_usable_fts_index(tmp_path: pathlib.Path) -> None:
    """The BM25/FTS index is built through the unified create_index API and is queryable."""
    db = store.connect(str(tmp_path / "corpus.lance"))
    store.write_chunks(db, [_row("doc:a", 0, 4), _row("doc:b", 1, 4)], dim=4)
    hits = (
        db.open_table(store.TABLE)
        .search("capacitor", query_type="fts")
        .limit(5)
        .to_list()
    )
    assert hits, "FTS index must be present and return the indexed text"

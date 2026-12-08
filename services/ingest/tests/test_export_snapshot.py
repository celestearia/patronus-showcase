"""Adversarial tests for the SQLite corpus snapshot export (the Python↔Go corpus contract).

Assume-it's-wrong: probe the float32 round-trip, the fail-closed guards (missing/ragged vectors, empty
corpus), overwrite-not-append, and that the metadata is correct. A silent bug here corrupts Go retrieval.
"""

from __future__ import annotations

import sqlite3
import struct

import pytest
from patronus_ingest.export_snapshot import (
    SCHEMA_VERSION,
    TABLES_NOTE,
    TABLES_SCHEMA_VERSION,
    encode_vector,
    write_snapshot,
)


def _row(id_: str, vec: list[float], **kw: str) -> dict:
    row = {"id": id_, "vector": vec}
    row.update(kw)
    return row


def test_encode_vector_is_little_endian_float32():
    blob = encode_vector([1.0, 2.5, -3.0])
    assert blob == struct.pack("<3f", 1.0, 2.5, -3.0)
    assert len(blob) == 3 * 4  # 4 bytes per float32
    # round-trips exactly
    assert list(struct.unpack("<3f", blob)) == [1.0, 2.5, -3.0]


def test_write_snapshot_roundtrip(tmp_path):
    out = tmp_path / "corpus.db"
    rows = [
        _row("a", [0.1, 0.2, 0.3], source="document", title="Doc A", text="hello"),
        _row(
            "b",
            [0.4, 0.5, 0.6],
            source="salesforce.case",
            case_number="00042",
            text="world",
        ),
    ]
    res = write_snapshot(rows, out)
    assert res == {"rows": 2, "dim": 3}

    conn = sqlite3.connect(str(out))
    got = conn.execute(
        "SELECT id, source, title, case_number, text, surface, dim, vector "
        "FROM chunks ORDER BY id"
    ).fetchall()
    assert [r[0] for r in got] == ["a", "b"]
    assert got[0][1] == "document" and got[1][1] == "salesforce.case"
    assert got[0][5] == "" and got[1][5] == ""  # surface empty until Phase 3
    assert got[0][6] == 3  # dim
    # vector BLOB decodes back to float32 exactly (the parity-critical bit)
    assert list(struct.unpack("<3f", got[0][7])) == pytest.approx([0.1, 0.2, 0.3])
    meta = dict(conn.execute("SELECT key, value FROM meta").fetchall())
    assert meta == {
        "schema_version": str(SCHEMA_VERSION),
        "dim": "3",
        "row_count": "2",
        "tables_schema_version": str(TABLES_SCHEMA_VERSION),
        "tables_populated": TABLES_NOTE,
    }
    # The structured-table container must EXIST in every export, empty or not: both writers replace the
    # whole file, so a container created by a later step would be destroyed by the next export.
    tables = {
        r[0]
        for r in conn.execute(
            "SELECT name FROM sqlite_master WHERE type='table'"
        ).fetchall()
    }
    assert {"doc_tables", "doc_table_rows"} <= tables
    conn.close()


def test_missing_vector_fails_closed(tmp_path):
    with pytest.raises(ValueError, match="no vector"):
        write_snapshot([{"id": "a", "text": "no vector here"}], tmp_path / "x.db")


def test_ragged_dims_fail_closed(tmp_path):
    rows = [_row("a", [0.1, 0.2, 0.3]), _row("b", [0.4, 0.5])]  # dim 3 then dim 2
    with pytest.raises(ValueError, match="ragged"):
        write_snapshot(rows, tmp_path / "x.db")


def test_empty_corpus_fails_closed(tmp_path):
    with pytest.raises(ValueError, match="no chunks"):
        write_snapshot([], tmp_path / "x.db")


def test_overwrites_stale_snapshot(tmp_path):
    out = tmp_path / "corpus.db"
    write_snapshot([_row("old", [1.0, 1.0])], out)
    write_snapshot([_row("new", [2.0, 2.0])], out)  # must replace, not append
    conn = sqlite3.connect(str(out))
    ids = [r[0] for r in conn.execute("SELECT id FROM chunks").fetchall()]
    conn.close()
    assert ids == ["new"]


def test_failed_export_is_atomic(tmp_path):
    """A failed re-export must NOT clobber the existing snapshot and must leave no .tmp behind
    (the snapshot is the Go loader's refresh signal — a half-written or missing file would break it)."""
    out = tmp_path / "corpus.db"
    write_snapshot([_row("good", [1.0, 2.0])], out)
    with pytest.raises(ValueError, match="ragged"):
        write_snapshot(
            [_row("a", [1.0, 2.0]), _row("b", [1.0])], out
        )  # dim mismatch -> fails mid-write
    conn = sqlite3.connect(str(out))
    ids = [r[0] for r in conn.execute("SELECT id FROM chunks").fetchall()]
    conn.close()
    assert ids == ["good"], "old snapshot must survive a failed re-export"
    assert not (tmp_path / "corpus.db.tmp").exists(), (
        "no temp DB should linger after a failure"
    )


def test_source_filter_index_usable(tmp_path):
    """The Go loader scopes by source; the exported index must make that a real column query."""
    out = tmp_path / "corpus.db"
    write_snapshot(
        [
            _row("a", [1.0], source="document"),
            _row("b", [1.0], source="salesforce.case"),
        ],
        out,
    )
    conn = sqlite3.connect(str(out))
    n = conn.execute(
        "SELECT count(*) FROM chunks WHERE source = 'document'"
    ).fetchone()[0]
    conn.close()
    assert n == 1


def test_embedding_model_is_recorded_in_meta(tmp_path):
    """The Go loader compares meta.embedding_model against its configured embedder and REFUSES a mismatch.
    Omitting it is not neutral: the loader then assumes "bge-m3", so a qwen-embedded snapshot is rejected
    outright at boot — measured, a refresh produced a perfectly good corpus the gateway would not start on.
    """
    out = tmp_path / "snap.db"
    write_snapshot(
        [_row("a", [0.1, 0.2, 0.3])], out, embedding_model="qwen3-embedding:0.6b"
    )
    conn = sqlite3.connect(out)
    meta = dict(conn.execute("SELECT key, value FROM meta").fetchall())
    conn.close()
    assert meta["embedding_model"] == "qwen3-embedding:0.6b"


def test_embedding_model_omitted_leaves_the_key_absent(tmp_path):
    """Absent rather than blank: a blank value would compare unequal to every model name and read as a
    corrupted snapshot, where an absent key is the documented legacy case the loader already handles."""
    out = tmp_path / "snap2.db"
    write_snapshot([_row("a", [0.1, 0.2, 0.3])], out)
    conn = sqlite3.connect(out)
    meta = dict(conn.execute("SELECT key, value FROM meta").fetchall())
    conn.close()
    assert "embedding_model" not in meta

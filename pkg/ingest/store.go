// SQLite snapshot writer — the Go ingest's output, byte-compatible with the Python
// export_snapshot.py schema so pkg/rag.LoadSnapshot reads it unchanged.
//
// BUSINESS PURPOSE: closes the "Go ingest replaces LanceDB" loop — a Go engine writes the corpus
// snapshot directly, no LanceDB/pyarrow. Same schema, same float32-LE vector encoding, same atomic
// temp-write+rename (the snapshot is the Go RAG's refresh signal).
// CRITICALITY: HIGH. Uses the pure-Go modernc.org/sqlite driver.
package ingest

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"

	_ "modernc.org/sqlite"
)

const schemaVersion = 1

// Row is one chunk to persist: metadata + its float32 vector.
type Row struct {
	ID, DocID, Source, CaseNumber, Title, URI, Image, Text, Context, Surface string
	Vector                                                                   []float32
}

const createSchema = `
CREATE TABLE chunks (
    id TEXT PRIMARY KEY, doc_id TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '',
    case_number TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', uri TEXT NOT NULL DEFAULT '',
    image TEXT NOT NULL DEFAULT '', text TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
    surface TEXT NOT NULL DEFAULT '', vector BLOB NOT NULL, dim INTEGER NOT NULL);
CREATE INDEX idx_chunks_source ON chunks(source);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);` + createTableSchema

// createTableSchema is the structured-table container. It is part of the SAME schema literal on purpose:
// both snapshot writers build a fresh temp DB and os.Rename it over the target, so a container created by
// any later step would be destroyed by the next export. Declaring it here means a re-export always yields
// the table, and the only question is whether it was repopulated.
//
// meta.schema_version deliberately stays 1: the reader's contract is the `chunks` SELECT in
// pkg/rag/corpus.go, which is unchanged, and the loader never enumerates sqlite_master — so extra tables
// are invisible to it and an older gateway binary still boots. The container has its own version key.
//
// The foreign key is declared AND enforced (PRAGMA foreign_keys, set on every write connection): SQLite
// ignores FKs by default, so without the pragma a doc-scoped delete of doc_tables would silently orphan
// every one of its rows. The FK guards every delete path, not just the one in this package.
const createTableSchema = `
CREATE TABLE doc_tables (
    id TEXT PRIMARY KEY, doc_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
    uri TEXT NOT NULL DEFAULT '', page TEXT NOT NULL DEFAULT '', source_kind TEXT NOT NULL DEFAULT '',
    asset TEXT NOT NULL DEFAULT '', heading TEXT NOT NULL DEFAULT '', header TEXT NOT NULL DEFAULT '[]',
    n_rows INTEGER NOT NULL DEFAULT 0, n_cols INTEGER NOT NULL DEFAULT 0,
    quality TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT '');
CREATE TABLE doc_table_rows (
    table_id TEXT NOT NULL REFERENCES doc_tables(id) ON DELETE CASCADE,
    row_index INTEGER NOT NULL, cells TEXT NOT NULL DEFAULT '[]', row_text TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (table_id, row_index));
CREATE INDEX idx_doc_tables_doc ON doc_tables(doc_id);`

// tablesSchemaVersion tracks the container independently of meta.schema_version (see above).
const tablesSchemaVersion = 1

// enforceForeignKeys turns on SQLite FK enforcement, which is OFF by default. Every connection that may
// DELETE from doc_tables must call this or the ON DELETE CASCADE above is inert and rows orphan.
func enforceForeignKeys(db *sql.DB) error {
	_, err := db.Exec(`PRAGMA foreign_keys = ON`)
	return err
}

func encodeVector(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

const insertChunk = `INSERT INTO chunks (id, doc_id, source, case_number, title, uri, image, text,
	context, surface, vector, dim) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`

// SnapshotWriter streams rows into a fresh SQLite snapshot without holding the whole corpus in memory:
// AddRows appends a batch (its own transaction), Finalize writes the meta + atomically renames into
// place. This is what makes ingest memory-bounded at 40k+ documents — the caller processes one doc-batch
// at a time and releases it. Not concurrency-safe (one ingest owns one writer).
type SnapshotWriter struct {
	tmp, out string
	db       *sql.DB
	dim      int
	count    int
	// EmbeddingModel is stamped into meta.embedding_model on Finalize. The gateway's loader REFUSES a snapshot
	// without it (same-dimension embedders are indistinguishable, so it will not guess), so every writer that
	// embedded its rows must set it. Empty only for rows whose embedder the caller does not know (tests).
	EmbeddingModel string
}

// NewSnapshotWriter opens a fresh temp DB with the schema. Call Finalize on success, Abort on error.
func NewSnapshotWriter(outPath string) (*SnapshotWriter, error) {
	tmp := outPath + ".tmp"
	_ = os.Remove(tmp)
	db, err := sql.Open("sqlite", "file:"+tmp)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(createSchema); err != nil {
		_ = db.Close()
		_ = os.Remove(tmp)
		return nil, err
	}
	if err := enforceForeignKeys(db); err != nil {
		_ = db.Close()
		_ = os.Remove(tmp)
		return nil, err
	}
	return &SnapshotWriter{tmp: tmp, out: outPath, db: db, dim: -1}, nil
}

// AddRows appends a batch of rows in one transaction. Fails closed on a missing or ragged vector.
func (w *SnapshotWriter) AddRows(rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := w.db.Begin()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if len(r.Vector) == 0 {
			_ = tx.Rollback()
			return fmt.Errorf("chunk %q has no vector", r.ID)
		}
		if w.dim == -1 {
			w.dim = len(r.Vector)
		} else if len(r.Vector) != w.dim {
			_ = tx.Rollback()
			return fmt.Errorf("chunk %q vector dim %d != %d", r.ID, len(r.Vector), w.dim)
		}
		if _, err := tx.Exec(insertChunk, r.ID, r.DocID, r.Source, r.CaseNumber, r.Title, r.URI, r.Image,
			r.Text, r.Context, r.Surface, encodeVector(r.Vector), w.dim); err != nil {
			_ = tx.Rollback()
			return err
		}
		w.count++
	}
	return tx.Commit()
}

// Finalize writes the meta table and atomically renames the temp DB into place. Returns the row count.
func (w *SnapshotWriter) Finalize() (int, error) {
	if w.count == 0 {
		return 0, fmt.Errorf("no rows to write")
	}
	meta := [][2]string{{"schema_version", itoa(schemaVersion)}, {"dim", itoa(w.dim)},
		{"row_count", itoa(w.count)}, {"tables_schema_version", itoa(tablesSchemaVersion)}}
	if model := strings.TrimSpace(w.EmbeddingModel); model != "" {
		meta = append(meta, [2]string{"embedding_model", model})
	}
	for _, kv := range meta {
		if _, err := w.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`, kv[0], kv[1]); err != nil {
			return 0, err
		}
	}
	if err := w.db.Close(); err != nil {
		return 0, err
	}
	w.db = nil // mark finalized so a deferred Abort is a no-op
	if err := os.Rename(w.tmp, w.out); err != nil {
		return 0, err
	}
	return w.count, nil
}

// Abort closes and removes the temp DB. Safe (and a no-op) after a successful Finalize; safe to defer.
func (w *SnapshotWriter) Abort() {
	if w.db != nil {
		_ = w.db.Close()
		w.db = nil
	}
	_ = os.Remove(w.tmp)
}

// WriteSnapshot writes all rows to a fresh snapshot in one shot (convenience for small corpora / tests).
// Fails closed on a missing or ragged vector, mirroring the Python exporter.
func WriteSnapshot(rows []Row, outPath string) (int, error) {
	w, err := NewSnapshotWriter(outPath)
	if err != nil {
		return 0, err
	}
	defer w.Abort()
	if err := w.AddRows(rows); err != nil {
		return 0, err
	}
	return w.Finalize()
}

// UpsertDocumentChunks idempotently upserts a document's chunks into an existing SQLite corpus snapshot:
// it deletes any existing rows with doc_id in an atomic transaction, inserts the new chunk rows, and
// updates the meta row_count. Fails closed on a missing/ragged vector, NaN/Inf, or empty inputs.
func UpsertDocumentChunks(dbPath string, docID string, rows []Row) error {
	if dbPath == "" || docID == "" || len(rows) == 0 {
		return fmt.Errorf("ingest: upsert: dbPath, docID, and rows must be non-empty")
	}
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		return fmt.Errorf("ingest: open db %q: %w", dbPath, err)
	}
	defer db.Close()

	var dbDim int
	if err := db.QueryRow("SELECT CAST(value AS INTEGER) FROM meta WHERE key='dim'").Scan(&dbDim); err != nil {
		return fmt.Errorf("ingest: query meta dim: %w", err)
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("ingest: begin tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM chunks WHERE doc_id = ?", docID); err != nil {
		return fmt.Errorf("ingest: delete existing doc %q: %w", docID, err)
	}

	for _, r := range rows {
		if len(r.Vector) == 0 {
			return fmt.Errorf("ingest: chunk %q has no vector", r.ID)
		}
		if dbDim > 0 && len(r.Vector) != dbDim {
			return fmt.Errorf("ingest: chunk %q vector dim %d != %d", r.ID, len(r.Vector), dbDim)
		}
		for _, v := range r.Vector {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return fmt.Errorf("ingest: chunk %q contains NaN or Inf float", r.ID)
			}
		}
		dim := len(r.Vector)
		if _, err := tx.Exec(insertChunk, r.ID, r.DocID, r.Source, r.CaseNumber, r.Title, r.URI, r.Image,
			r.Text, r.Context, r.Surface, encodeVector(r.Vector), dim); err != nil {
			return fmt.Errorf("ingest: insert chunk %q: %w", r.ID, err)
		}
	}

	var newCount int
	if err := tx.QueryRow("SELECT count(*) FROM chunks").Scan(&newCount); err != nil {
		return fmt.Errorf("ingest: count chunks: %w", err)
	}
	if _, err := tx.Exec("INSERT OR REPLACE INTO meta (key, value) VALUES ('row_count', ?)", itoa(newCount)); err != nil {
		return fmt.Errorf("ingest: update meta row_count: %w", err)
	}

	return tx.Commit()
}

// Persistence for the structured-table container: doc-scoped upsert + exact lookup.
//
// BUSINESS PURPOSE: tables must survive a re-ingest coherently. A document's tables are replaced as a
// unit — delete this doc's tables, insert the new ones — so a re-run can never leave a half-updated
// register. The content hash makes a re-run REPORT what actually changed instead of rewriting silently.
//
// CRITICALITY: MED — writes to the corpus snapshot. Every mutation is transactional and doc-scoped; a
// failure rolls back rather than leaving a document's tables partially replaced.
// DEPENDENCIES: modernc.org/sqlite; the schema in store.go.
package ingest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// TableSyncStats reports what a sync actually did — never a bare "ok".
type TableSyncStats struct {
	Docs      int // documents whose tables were replaced
	Tables    int // tables written
	Rows      int // data rows written
	Unchanged int // tables whose content_hash matched what was already stored
	Changed   int // tables whose content differed from what was stored
	New       int // tables with no prior row under the same id
	Deleted   int // tables that existed before and are gone now
}

const insertDocTable = `INSERT INTO doc_tables (id, doc_id, title, uri, page, source_kind, asset, heading,
	header, n_rows, n_cols, quality, content_hash, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

const insertDocTableRow = `INSERT INTO doc_table_rows (table_id, row_index, cells, row_text)
	VALUES (?,?,?,?)`

// WriteTables inserts a document's tables on an open transaction. Callers that already hold a tx (the
// snapshot writer, the upsert path) use this; it never deletes, so the caller owns replacement semantics.
func WriteTables(tx *sql.Tx, tables []DocTable, now string) (rows int, err error) {
	for _, t := range tables {
		header, err := json.Marshal(t.Header)
		if err != nil {
			return rows, fmt.Errorf("table %q header: %w", t.ID, err)
		}
		cols := len(t.Header)
		for _, r := range t.Rows {
			if len(r) > cols {
				cols = len(r)
			}
		}
		if _, err := tx.Exec(insertDocTable, t.ID, t.DocID, t.Title, t.URI, t.Page, t.SourceKind, t.Asset,
			t.Heading, string(header), len(t.Rows), cols, t.Quality, t.ContentHash, now); err != nil {
			return rows, fmt.Errorf("insert table %q: %w", t.ID, err)
		}
		for i, cells := range t.Rows {
			blob, err := json.Marshal(cells)
			if err != nil {
				return rows, fmt.Errorf("table %q row %d: %w", t.ID, i, err)
			}
			if _, err := tx.Exec(insertDocTableRow, t.ID, i, string(blob), RowText(cells)); err != nil {
				return rows, fmt.Errorf("insert row %d of %q: %w", i, t.ID, err)
			}
			rows++
		}
	}
	return rows, nil
}

// ReplaceDocumentTables replaces every table belonging to docID in one transaction.
//
// The child rows are deleted EXPLICITLY rather than via ON DELETE CASCADE. The FK is declared and the
// pragma is set, but neither can be relied on here: `PRAGMA foreign_keys` is per-CONNECTION, and
// database/sql hands out pooled connections — so setting it on the pool guarantees nothing about which
// connection the next transaction gets, and the pragma is a silent no-op if issued inside a transaction.
// Relying on the cascade would therefore orphan rows intermittently, which is worse than always. The
// explicit ordered delete is correct regardless of pragma state; the FK stays as a schema-level backstop
// for any future delete path that does not come through this function.
func ReplaceDocumentTables(db *sql.DB, docID string, tables []DocTable) (TableSyncStats, error) {
	var st TableSyncStats
	if docID == "" {
		return st, fmt.Errorf("empty doc_id")
	}
	prior, err := priorHashes(db, docID)
	if err != nil {
		return st, err
	}
	tx, err := db.Begin()
	if err != nil {
		return st, err
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit

	// Children first, then parents — the order the explicit delete requires.
	if _, err := tx.Exec(
		`DELETE FROM doc_table_rows WHERE table_id IN (SELECT id FROM doc_tables WHERE doc_id = ?)`,
		docID); err != nil {
		return st, err
	}
	if _, err := tx.Exec(`DELETE FROM doc_tables WHERE doc_id = ?`, docID); err != nil {
		return st, err
	}
	rows, err := WriteTables(tx, tables, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return st, err
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}

	seen := map[string]bool{}
	for _, t := range tables {
		seen[t.ID] = true
		switch h, ok := prior[t.ID]; {
		case !ok:
			st.New++
		case h == t.ContentHash:
			st.Unchanged++
		default:
			st.Changed++
		}
	}
	for id := range prior {
		if !seen[id] {
			st.Deleted++
		}
	}
	st.Docs, st.Tables, st.Rows = 1, len(tables), rows
	return st, nil
}

// priorHashes reads the content hashes already stored for a document, so a sync can tell new from changed
// from unchanged. A missing container is NOT an error here — the caller creates it.
func priorHashes(db *sql.DB, docID string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := db.Query(`SELECT id, content_hash FROM doc_tables WHERE doc_id = ?`, docID)
	if err != nil {
		return out, nil // container absent; treat every table as new
	}
	defer rows.Close()
	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return out, err
		}
		out[id] = hash
	}
	return out, rows.Err()
}

// EnsureTableSchema creates the container in an EXISTING snapshot that predates it, so the lookup and
// sync tools work against a corpus exported before this feature. Idempotent.
func EnsureTableSchema(db *sql.DB) error {
	stmts := strings.ReplaceAll(createTableSchema, "CREATE TABLE ", "CREATE TABLE IF NOT EXISTS ")
	stmts = strings.ReplaceAll(stmts, "CREATE INDEX ", "CREATE INDEX IF NOT EXISTS ")
	if _, err := db.Exec(stmts); err != nil {
		return err
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('tables_schema_version', ?)`,
		itoa(tablesSchemaVersion)); err != nil {
		return err
	}
	// The Python exporter stamps tables_populated as unpopulated, because it cannot fill the container.
	// Once this sync has created and filled it, that note is stale and would misreport a healthy snapshot.
	_, err := db.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('tables_populated', 'yes')`)
	return err
}

// TableRowHit is one matching row with enough provenance to cite it.
type TableRowHit struct {
	TableID    string   `json:"table_id"`
	DocID      string   `json:"doc_id"`
	Title      string   `json:"title"`
	URI        string   `json:"uri"`
	Page       string   `json:"page"`
	SourceKind string   `json:"source_kind"`
	Heading    string   `json:"heading"`
	Quality    string   `json:"quality"`
	Header     []string `json:"header"`
	RowIndex   int      `json:"row_index"`
	Cells      []string `json:"cells"`
}

// LookupRows finds table rows matching every term in the query (AND across terms, each term matched
// anywhere in the row). Terms are matched against the unit-separated row text, so a search for "4060"
// cannot be satisfied by adjacent cells "40" and "60".
//
// quality == "" searches ALL tables. That default is deliberate: the highest-value registers in this
// corpus — event logs, document lists — classify as non-"ok", and hiding them by default would reproduce
// the exact defect this container exists to fix.
func LookupRows(db *sql.DB, query, docID, quality, kind string, limit int) ([]TableRowHit, error) {
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(terms) == 0 {
		return nil, fmt.Errorf("empty lookup query")
	}
	if limit <= 0 {
		limit = 50
	}
	sb := strings.Builder{}
	sb.WriteString(`SELECT r.table_id, t.doc_id, t.title, t.uri, t.page, t.source_kind, t.heading,
		t.quality, t.header, r.row_index, r.cells
		FROM doc_table_rows r JOIN doc_tables t ON t.id = r.table_id WHERE `)
	args := []any{}
	for i, term := range terms {
		if i > 0 {
			sb.WriteString(" AND ")
		}
		sb.WriteString(`r.row_text LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(term)+"%")
	}
	for _, f := range []struct{ col, val string }{
		{"t.doc_id", docID}, {"t.quality", quality}, {"t.source_kind", kind},
	} {
		if f.val != "" {
			sb.WriteString(" AND " + f.col + " = ?")
			args = append(args, f.val)
		}
	}
	sb.WriteString(" ORDER BY t.doc_id, r.table_id, r.row_index LIMIT ?")
	args = append(args, limit)

	rows, err := db.Query(sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("lookup failed (has the table container been built? run 'make tables'): %w", err)
	}
	defer rows.Close()
	var out []TableRowHit
	for rows.Next() {
		var h TableRowHit
		var header, cells string
		if err := rows.Scan(&h.TableID, &h.DocID, &h.Title, &h.URI, &h.Page, &h.SourceKind, &h.Heading,
			&h.Quality, &header, &h.RowIndex, &cells); err != nil {
			return nil, err
		}
		// The header/cells columns are JSON written by SyncTables; a row that fails to decode is
		// container corruption or schema drift, not a miss. Surfacing it as an empty-celled hit would
		// render a blank table to the FSE and hide the real fault, so fail the lookup loudly instead.
		if err := json.Unmarshal([]byte(header), &h.Header); err != nil {
			return nil, fmt.Errorf("table %s: corrupt header JSON (rebuild the container with 'make tables'): %w", h.TableID, err)
		}
		if err := json.Unmarshal([]byte(cells), &h.Cells); err != nil {
			return nil, fmt.Errorf("table %s row %d: corrupt cells JSON (rebuild the container with 'make tables'): %w", h.TableID, h.RowIndex, err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// escapeLike neutralises the LIKE wildcards so a search for a literal "%" or "_" (real characters in part
// numbers and units) does not silently become a wildcard match.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

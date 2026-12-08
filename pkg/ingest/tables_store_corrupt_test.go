package ingest

import (
	"database/sql"
	"strings"
	"testing"
)

// REGRESSION: LookupRows used to decode the header/cells JSON columns with `_ = json.Unmarshal(...)`.
// A corrupt or schema-drifted row therefore came back as a hit with a nil Header and nil Cells — the
// FSE saw a blank table where the data should be, and the real fault (a half-written container, a
// changed encoding) left no trace at all. Corruption must fail the lookup, not render as emptiness.

// seedLookupRow puts one findable row ("4060") in a fresh container and returns the db.
func seedLookupRow(t *testing.T) *sql.DB {
	t.Helper()
	db := newTestDB(t)
	tables := []DocTable{{
		ID: "d#tbl0", DocID: "d", Header: []string{"Code", "Meaning"},
		Rows: [][]string{{"4060", "Report generation failed"}}, Quality: "ok", SourceKind: SourceDocx,
	}}
	if _, err := ReplaceDocumentTables(db, "d", tables); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("precondition: want 1 clean hit, got %d err=%v", len(hits), err)
	}
	return db
}

func TestLookupRowsFailsLoudlyOnCorruptHeaderJSON(t *testing.T) {
	db := seedLookupRow(t)
	if _, err := db.Exec(`UPDATE doc_tables SET header = '{not json'`); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err == nil {
		t.Fatalf("corrupt header JSON must fail the lookup; got %d hits and no error", len(hits))
	}
	if hits != nil {
		t.Errorf("a failed lookup must not return partial hits, got %d", len(hits))
	}
	if !strings.Contains(err.Error(), "corrupt header JSON") {
		t.Errorf("error must name the fault, got %q", err)
	}
	if !strings.Contains(err.Error(), "make tables") {
		t.Errorf("error must tell the operator how to recover, got %q", err)
	}
}

func TestLookupRowsFailsLoudlyOnCorruptCellsJSON(t *testing.T) {
	db := seedLookupRow(t)
	if _, err := db.Exec(`UPDATE doc_table_rows SET cells = '["unterminated'`); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err == nil {
		t.Fatalf("corrupt cells JSON must fail the lookup; got %d hits and no error", len(hits))
	}
	if !strings.Contains(err.Error(), "corrupt cells JSON") {
		t.Errorf("error must name the fault, got %q", err)
	}
}

// A JSON value that parses but is the WRONG SHAPE is just as corrupt as unparseable bytes.
func TestLookupRowsRejectsWellFormedButWrongTypeJSON(t *testing.T) {
	for _, tc := range []struct{ name, stmt, want string }{
		{"header is an object", `UPDATE doc_tables SET header = '{"a":1}'`, "corrupt header JSON"},
		{"header is a string", `UPDATE doc_tables SET header = '"Code"'`, "corrupt header JSON"},
		{"header is a number", `UPDATE doc_tables SET header = '42'`, "corrupt header JSON"},
		{"cells is a number", `UPDATE doc_table_rows SET cells = '42'`, "corrupt cells JSON"},
		{"cells is nested", `UPDATE doc_table_rows SET cells = '[["a"]]'`, "corrupt cells JSON"},
		{"cells is empty text", `UPDATE doc_table_rows SET cells = ''`, "corrupt cells JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := seedLookupRow(t)
			if _, err := db.Exec(tc.stmt); err != nil {
				t.Fatal(err)
			}
			_, err := LookupRows(db, "4060", "", "", "", 10)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// An EMPTY json array is legitimate (a table with no header row), not corruption.
func TestLookupRowsAcceptsEmptyButValidJSON(t *testing.T) {
	db := seedLookupRow(t)
	if _, err := db.Exec(`UPDATE doc_tables SET header = '[]'`); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err != nil {
		t.Fatalf("an empty header array is valid, not corrupt: %v", err)
	}
	if len(hits) != 1 || len(hits[0].Header) != 0 {
		t.Errorf("want 1 hit with an empty header, got %d hits", len(hits))
	}
}

// Corruption in ONE row must not be masked by other healthy rows in the same result set.
func TestLookupRowsDoesNotReturnHealthyRowsAlongsideACorruptOne(t *testing.T) {
	db := newTestDB(t)
	tables := []DocTable{{
		ID: "d#tbl0", DocID: "d", Header: []string{"Code", "Meaning"},
		Rows:    [][]string{{"4060", "first"}, {"4060", "second"}, {"4060", "third"}},
		Quality: "ok", SourceKind: SourceDocx,
	}}
	if _, err := ReplaceDocumentTables(db, "d", tables); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE doc_table_rows SET cells = 'x' WHERE row_index = 1`); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err == nil {
		t.Fatalf("one corrupt row must fail the whole lookup, got %d hits", len(hits))
	}
	if hits != nil {
		t.Errorf("a failed lookup must return no rows at all, got %d", len(hits))
	}
}

package ingest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

// writeTableSidecar creates a cleaned .md and its .json sidecar, returning the .md path.
func writeTableSidecar(t *testing.T, dir, stem, body string, sc map[string]any) string {
	t.Helper()
	md := filepath.Join(dir, stem+".md")
	if err := os.WriteFile(md, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(sc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stem+".json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	return md
}

func testDoc() NormalizedDoc {
	return NormalizedDoc{ID: "doc1", Title: "Ginkgo Manual", URI: "/x/ginkgo.md"}
}

// newTestDB builds an empty snapshot carrying only the table container.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureTableSchema(db); err != nil {
		t.Fatal(err)
	}
	return db
}

// --- The regression this whole container exists for --------------------------------------------------
//
// pkg/rag's boilerplate list blocks "event id" / "timestamp" / "severity", so the Canvas path treats an
// events register as noise — correct there. Using that as a STORAGE gate would discard the System Events
// table the vision prompt fix just recovered: exactly the data an engineer looks an alert code up in.

func TestEventLogTableIsStoredNotDropped(t *testing.T) {
	dir := t.TempDir()
	md := writeTableSidecar(t, dir, "ginkgo", "# Ginkgo", map[string]any{
		"images": []map[string]any{{
			"filename": "p111.png", "page": 111,
			"ollama_analysis": "FORMAT: screenshot of a data table\nCONTENT:\n" +
				"| Date | User | Event Type | Severity | Details |\n| :--- | :--- | :--- | :--- | :--- |\n" +
				"| 04/19/22 3:22 PM | acme | 4060 | Alert | Report generation failed. |\n",
		}},
	})
	tables := DocTables(md, testDoc(), SourceDocx)
	if len(tables) != 1 {
		t.Fatalf("want 1 table, got %d", len(tables))
	}
	got := tables[0]
	if got.Quality != "event_log" {
		t.Errorf("quality = %q, want event_log", got.Quality)
	}
	if got.SourceKind != SourceVisionImage {
		t.Errorf("source_kind = %q, want %s", got.SourceKind, SourceVisionImage)
	}
	if got.Page != "111" {
		t.Errorf("page = %q, want \"111\"", got.Page)
	}
	if len(got.Rows) != 1 || got.Rows[0][2] != "4060" {
		t.Fatalf("the event code did not survive extraction: %+v", got.Rows)
	}
	// And it must be FINDABLE by default — no quality filter.
	db := newTestDB(t)
	if _, err := ReplaceDocumentTables(db, "doc1", tables); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("looking up 4060 returned %d rows — an event log must not be hidden by default", len(hits))
	}
}

// --- Lookup precision --------------------------------------------------------------------------------

func TestLookupDoesNotJoinAdjacentCellsIntoAFalseMatch(t *testing.T) {
	// ["40","60"] must NOT satisfy a search for "4060". Without a cell separator in row_text it would.
	db := newTestDB(t)
	tables := []DocTable{{
		ID: "d#tbl0", DocID: "d", Header: []string{"a", "b"},
		Rows: [][]string{{"40", "60"}}, Quality: "ok", SourceKind: SourceDocx,
	}}
	if _, err := ReplaceDocumentTables(db, "d", tables); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "4060", "", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("cells 40+60 falsely matched a search for 4060 (%d hits)", len(hits))
	}
}

func TestLookupRequiresEveryTermAndIsCaseInsensitive(t *testing.T) {
	db := newTestDB(t)
	rows := [][]string{{"E-402", "Pump calibration"}, {"E-403", "Door interlock"}}
	if _, err := ReplaceDocumentTables(db, "d", []DocTable{{
		ID: "d#tbl0", DocID: "d", Header: []string{"code", "desc"}, Rows: rows, Quality: "ok",
	}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    string
		want int
	}{
		{"e-402", 1},             // lowercased query matches mixed-case cell
		{"E-402 CALIBRATION", 1}, // both terms, different columns of the same row
		{"E-402 interlock", 0},   // terms from DIFFERENT rows must not match
		{"pump", 1},              // substring within a cell
		{"nonexistent-code-xyz", 0},
	} {
		hits, err := LookupRows(db, tc.q, "", "", "", 10)
		if err != nil {
			t.Fatalf("%q: %v", tc.q, err)
		}
		if len(hits) != tc.want {
			t.Errorf("lookup %q = %d rows, want %d", tc.q, len(hits), tc.want)
		}
	}
}

func TestLookupTreatsWildcardsAsLiterals(t *testing.T) {
	// "%" and "_" are real characters in specs ("100%", "PN_4") — they must not become LIKE wildcards.
	db := newTestDB(t)
	if _, err := ReplaceDocumentTables(db, "d", []DocTable{{
		ID: "d#tbl0", DocID: "d", Header: []string{"spec"}, Rows: [][]string{{"purity 100% ethanol"}},
		Quality: "ok",
	}}); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "%", "", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("literal %% search = %d rows, want 1 (the row containing '100%%')", len(hits))
	}
	if hits, _ = LookupRows(db, "zzz%", "", "", "", 10); len(hits) != 0 {
		t.Fatalf("'zzz%%' matched %d rows — '%%' was treated as a wildcard", len(hits))
	}
}

func TestLookupEmptyQueryIsAnError(t *testing.T) {
	db := newTestDB(t)
	for _, q := range []string{"", "   ", "\t\n"} {
		if _, err := LookupRows(db, q, "", "", "", 10); err == nil {
			t.Errorf("lookup(%q) must error, not return the whole corpus", q)
		}
	}
}

// --- Update semantics: no orphans, honest change reporting -------------------------------------------

func TestReplaceLeavesNoOrphanRows(t *testing.T) {
	// The cascade cannot be trusted (PRAGMA foreign_keys is per-connection and database/sql pools them),
	// so the delete is explicit. This proves it: shrink a doc from 2 tables to 1 and count stray rows.
	db := newTestDB(t)
	two := []DocTable{
		{ID: "d#tbl0", DocID: "d", Header: []string{"a"}, Rows: [][]string{{"1"}, {"2"}}, Quality: "ok"},
		{ID: "d#tbl1", DocID: "d", Header: []string{"b"}, Rows: [][]string{{"3"}}, Quality: "ok"},
	}
	if _, err := ReplaceDocumentTables(db, "d", two); err != nil {
		t.Fatal(err)
	}
	one := []DocTable{{ID: "d#tbl0", DocID: "d", Header: []string{"a"}, Rows: [][]string{{"1"}}, Quality: "ok"}}
	st, err := ReplaceDocumentTables(db, "d", one)
	if err != nil {
		t.Fatal(err)
	}
	if st.Deleted != 1 {
		t.Errorf("Deleted = %d, want 1 (d#tbl1 is gone)", st.Deleted)
	}
	var orphans int
	if err := db.QueryRow(`SELECT COUNT(*) FROM doc_table_rows r
		LEFT JOIN doc_tables t ON t.id = r.table_id WHERE t.id IS NULL`).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 {
		t.Fatalf("%d orphaned rows left behind after replace", orphans)
	}
	var rowsLeft int
	if err := db.QueryRow(`SELECT COUNT(*) FROM doc_table_rows`).Scan(&rowsLeft); err != nil {
		t.Fatal(err)
	}
	if rowsLeft != 1 {
		t.Errorf("doc_table_rows holds %d rows, want 1", rowsLeft)
	}
}

func TestReplaceIsIdempotentAndReportsChangeHonestly(t *testing.T) {
	db := newTestDB(t)
	tbl := []DocTable{{ID: "d#tbl0", DocID: "d", Header: []string{"code"},
		Rows: [][]string{{"E-402"}}, Quality: "ok", ContentHash: contentHash([]string{"code"}, [][]string{{"E-402"}})}}

	st1, err := ReplaceDocumentTables(db, "d", tbl)
	if err != nil {
		t.Fatal(err)
	}
	if st1.New != 1 || st1.Changed != 0 || st1.Unchanged != 0 {
		t.Errorf("first run: new=%d changed=%d unchanged=%d, want 1/0/0", st1.New, st1.Changed, st1.Unchanged)
	}
	st2, err := ReplaceDocumentTables(db, "d", tbl)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Unchanged != 1 || st2.Changed != 0 || st2.New != 0 {
		t.Errorf("re-run of identical content: new=%d changed=%d unchanged=%d, want 0/0/1",
			st2.New, st2.Changed, st2.Unchanged)
	}
	edited := []DocTable{{ID: "d#tbl0", DocID: "d", Header: []string{"code"},
		Rows: [][]string{{"E-403"}}, Quality: "ok", ContentHash: contentHash([]string{"code"}, [][]string{{"E-403"}})}}
	st3, err := ReplaceDocumentTables(db, "d", edited)
	if err != nil {
		t.Fatal(err)
	}
	if st3.Changed != 1 {
		t.Errorf("edited content: changed=%d, want 1", st3.Changed)
	}
}

func TestReplaceIsScopedToOneDocument(t *testing.T) {
	db := newTestDB(t)
	for _, d := range []string{"a", "b"} {
		if _, err := ReplaceDocumentTables(db, d, []DocTable{{
			ID: d + "#tbl0", DocID: d, Header: []string{"h"}, Rows: [][]string{{"v"}}, Quality: "ok",
		}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReplaceDocumentTables(db, "a", nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM doc_tables WHERE doc_id = 'b'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("replacing doc a destroyed doc b's tables (b has %d)", n)
	}
}

func TestReplaceEmptyDocIDIsAnError(t *testing.T) {
	if _, err := ReplaceDocumentTables(newTestDB(t), "", nil); err == nil {
		t.Fatal("an empty doc_id must fail closed, not delete or insert across the corpus")
	}
}

func TestContentHashDistinguishesACellBoundaryMove(t *testing.T) {
	// ["ab","c"] and ["a","bc"] flatten identically without a separator — the hash must tell them apart.
	a := contentHash([]string{"h"}, [][]string{{"ab", "c"}})
	b := contentHash([]string{"h"}, [][]string{{"a", "bc"}})
	if a == b {
		t.Fatal("content hash is blind to where the cell boundary sits")
	}
}

// --- Extraction: degenerate and adversarial sidecars --------------------------------------------------

func TestDocTablesDegenerateInputs(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		sc   map[string]any
		want int
	}{
		{"no tables key and no images", map[string]any{}, 0},
		{"explicitly empty", map[string]any{"tables": []any{}, "images": []any{}}, 0},
		{"table with zero rows", map[string]any{"tables": []map[string]any{{"rows": [][]string{}}}}, 0},
		{"header row but no data", map[string]any{
			"tables": []map[string]any{{"rows": [][]string{{"a", "b"}}}}}, 0},
		{"entirely blank grid", map[string]any{
			"tables": []map[string]any{{"rows": [][]string{{"", ""}, {"", ""}}}}}, 0},
		{"undescribed image", map[string]any{
			"images": []map[string]any{{"filename": "a.png", "ollama_analysis": "   "}}}, 0},
		{"description with no table", map[string]any{
			"images": []map[string]any{{"filename": "a.png", "ollama_analysis": "A photo of a pump."}}}, 0},
		{"real one-row table", map[string]any{
			"tables": []map[string]any{{"rows": [][]string{{"a", "b"}, {"1", "2"}}}}}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md := writeTableSidecar(t, dir, strings.ReplaceAll(tc.name, " ", "_"), "# D", tc.sc)
			if got := len(DocTables(md, testDoc(), SourceDocx)); got != tc.want {
				t.Errorf("got %d tables, want %d", got, tc.want)
			}
		})
	}
}

func TestDocTablesMissingAndMalformedSidecarYieldNothing(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone.md")
	if err := os.WriteFile(missing, []byte("# D"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DocTables(missing, testDoc(), SourceDocx); got != nil {
		t.Errorf("missing sidecar must yield nil, got %d", len(got))
	}
	bad := filepath.Join(dir, "bad.md")
	if err := os.WriteFile(bad, []byte("# D"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DocTables(bad, testDoc(), SourceDocx); got != nil {
		t.Errorf("malformed sidecar must yield nil, not panic; got %d", len(got))
	}
}

func TestDocTablesPreservesRaggedRowsVerbatim(t *testing.T) {
	// A row with MORE cells than the header is real source data. Padding or clipping it would either
	// invent a cell or drop one — both unacceptable for a value an engineer reads as fact.
	dir := t.TempDir()
	md := writeTableSidecar(t, dir, "ragged", "# D", map[string]any{
		"tables": []map[string]any{{"rows": [][]string{{"a", "b"}, {"1", "2", "3"}, {"4"}}}},
	})
	tables := DocTables(md, testDoc(), SourceDocx)
	if len(tables) != 1 {
		t.Fatalf("want 1 table, got %d", len(tables))
	}
	if got := tables[0].Rows; len(got) != 2 || len(got[0]) != 3 || len(got[1]) != 1 {
		t.Fatalf("ragged rows were normalised: %+v", got)
	}
}

func TestDocTablesIDsAreUniqueAcrossSourcesWithinADoc(t *testing.T) {
	dir := t.TempDir()
	md := writeTableSidecar(t, dir, "mixed", "# D", map[string]any{
		"tables": []map[string]any{
			{"rows": [][]string{{"a", "b"}, {"1", "2"}}},
			{"rows": [][]string{{"c", "d"}, {"3", "4"}}},
		},
		"images": []map[string]any{{
			"filename":        "x.png",
			"ollama_analysis": "| e | f |\n| --- | --- |\n| 5 | 6 |\n",
		}},
	})
	tables := DocTables(md, testDoc(), SourceDocx)
	if len(tables) != 3 {
		t.Fatalf("want 3 tables (2 docx + 1 vision), got %d", len(tables))
	}
	seen := map[string]bool{}
	for _, tbl := range tables {
		if seen[tbl.ID] {
			t.Fatalf("duplicate table id %q — a later table would overwrite an earlier one", tbl.ID)
		}
		seen[tbl.ID] = true
	}
	if tables[2].SourceKind != SourceVisionImage {
		t.Errorf("third table source_kind = %q, want %s", tables[2].SourceKind, SourceVisionImage)
	}
}

func TestVisionHeadingFallsBackWhenNoMarkdownHeadingExists(t *testing.T) {
	// mdtable.HeadingBefore returns "" for a transcription (no headings above it), so the FORMAT line and
	// then the caption must carry the name. Without this a vision table would always be unlabelled.
	dir := t.TempDir()
	md := writeTableSidecar(t, dir, "vh", "# D", map[string]any{
		"images": []map[string]any{{
			"filename": "x.png", "caption": "Figure 153 nearby text",
			"ollama_analysis": "FORMAT: screenshot of a data table\nCONTENT:\n" +
				"| a | b |\n| --- | --- |\n| 1 | 2 |\n",
		}},
	})
	tables := DocTables(md, testDoc(), SourceDocx)
	if len(tables) != 1 {
		t.Fatalf("want 1, got %d", len(tables))
	}
	if tables[0].Heading != "screenshot of a data table" {
		t.Errorf("heading = %q, want the FORMAT line", tables[0].Heading)
	}

	md2 := writeTableSidecar(t, dir, "vh2", "# D", map[string]any{
		"images": []map[string]any{{
			"filename": "y.png", "caption": "Reagent volumes per run",
			"ollama_analysis": "| a | b |\n| --- | --- |\n| 1 | 2 |\n",
		}},
	})
	tables2 := DocTables(md2, testDoc(), SourceDocx)
	if len(tables2) != 1 || tables2[0].Heading != "Reagent volumes per run" {
		t.Fatalf("with no FORMAT line the caption must be used, got %q", tables2[0].Heading)
	}
}

func TestDocTablesHandlesUnicodeAndLargeTables(t *testing.T) {
	dir := t.TempDir()
	rows := [][]string{{"code", "note"}}
	for i := 0; i < 69; i++ { // the corpus's worst case (spike_30 T4)
		rows = append(rows, []string{fmt.Sprintf("FRM-%d", i), "µL ½\" — café ✓"})
	}
	md := writeTableSidecar(t, dir, "big", "# D", map[string]any{
		"tables": []map[string]any{{"rows": rows}},
	})
	tables := DocTables(md, testDoc(), SourceDocx)
	if len(tables) != 1 || len(tables[0].Rows) != 69 {
		t.Fatalf("want 1 table of 69 rows, got %d tables", len(tables))
	}
	db := newTestDB(t)
	if _, err := ReplaceDocumentTables(db, "doc1", tables); err != nil {
		t.Fatal(err)
	}
	hits, err := LookupRows(db, "café", "", "", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("unicode cell content is not findable")
	}
	if hits, _ = LookupRows(db, "FRM-68", "", "", "", 5); len(hits) != 1 {
		t.Fatalf("the LAST row of a 69-row table is not findable (%d hits) — truncation?", len(hits))
	}
}

func TestPageIsTextSoNullIsNotPageZero(t *testing.T) {
	// Real sidecars hold 122 nulls alongside 5,648 ints. An INTEGER column would render both as 0.
	dir := t.TempDir()
	md := writeTableSidecar(t, dir, "nopage", "# D", map[string]any{
		"images": []map[string]any{{
			"filename": "x.png", "page": nil,
			"ollama_analysis": "| a | b |\n| --- | --- |\n| 1 | 2 |\n",
		}},
	})
	tables := DocTables(md, testDoc(), SourceDocx)
	if len(tables) != 1 {
		t.Fatalf("want 1, got %d", len(tables))
	}
	if tables[0].Page != "" {
		t.Errorf("a null page must be empty, not %q", tables[0].Page)
	}
}

// --- Concurrency -------------------------------------------------------------------------------------

func TestConcurrentLookupsNoRace(t *testing.T) {
	db := newTestDB(t)
	if _, err := ReplaceDocumentTables(db, "d", []DocTable{{
		ID: "d#tbl0", DocID: "d", Header: []string{"code"},
		Rows: [][]string{{"E-402"}, {"E-403"}}, Quality: "ok",
	}}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			q := "E-402"
			if n%2 == 1 {
				q = "E-403"
			}
			if _, err := LookupRows(db, q, "", "", "", 10); err != nil {
				t.Errorf("concurrent lookup: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

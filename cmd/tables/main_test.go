// Coverage for the table container's inspect/repair CLI. This tool writes to the production snapshot
// (`--sync`) and is the documented recovery path after a bad export, but it had no tests at all.
//
// The `fail` helper calls os.Exit, so these drive the happy and empty paths — where the real logic
// (counting, idempotence, formatting, provenance) lives — rather than restructuring a LOW-criticality
// CLI just to make its error exits assertable.
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/ingest"

	_ "modernc.org/sqlite"
)

func newDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := ingest.EnsureTableSchema(db); err != nil {
		t.Fatal(err)
	}
	return db
}

// capture redirects stdout for the duration of fn and returns what was written.
func capture(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
		}
		done <- sb.String()
	}()
	fn()
	w.Close()
	os.Stdout = orig
	return <-done
}

// DocTables extracts from the .json SIDECAR (cleaner tables + vision analyses), not from the .md body —
// so a fixture needs both files, and the sidecar is where the table actually lives.
const alertMD = "# Ginkgo Manual\n\n## Alert codes\n"

func sidecar(rows [][]string) string {
	blob, err := json.Marshal(map[string]any{
		"tables": []map[string]any{{"title": "Alert codes", "rows": rows}},
	})
	if err != nil {
		panic(err)
	}
	return string(blob)
}

var alertRows = [][]string{
	{"Code", "Meaning"},
	{"4060", "Report generation failed"},
	{"4061", "Sensor timeout"},
}

func writeCleaned(t *testing.T, dir, stem, body, sc string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, stem+".md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stem+".json"), []byte(sc), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDocKindFollowsTheFilename(t *testing.T) {
	for path, want := range map[string]string{
		"/x/Ginkgo Manual.xlsx.md": ingest.SourceXlsx,
		"/x/ginkgo manual.XLSX.md": ingest.SourceXlsx,
		"/x/Ginkgo Manual.docx.md": ingest.SourceDocx,
		"/x/plain.md":              ingest.SourceDocx,
		"/x/report.xls.md":         ingest.SourceDocx, // only .xlsx is recognised
		"/x/xlsx-notes.md":         ingest.SourceDocx, // no ".xlsx" (the dot matters)
		"/x/notes.xlsx.bak.md":     ingest.SourceXlsx, // substring match anywhere in the name
	} {
		if got := docKind(path); got != want {
			t.Errorf("docKind(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestRunSyncCountsWhatItWroteAndIsIdempotent(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "ginkgo", alertMD, sidecar(alertRows))

	first := capture(t, func() { runSync(db, dir) })
	if !strings.Contains(first, "1 tables (2 rows)") || !strings.Contains(first, "1 new") {
		t.Errorf("first sync must report what it created, got %q", first)
	}

	// An unchanged corpus must be VISIBLY unchanged — that is the whole point of the counters.
	second := capture(t, func() { runSync(db, dir) })
	if !strings.Contains(second, "0 new") || !strings.Contains(second, "1 unchanged") {
		t.Errorf("a re-sync of identical input must report unchanged, got %q", second)
	}

	// And it must not have duplicated the rows.
	hits, err := ingest.LookupRows(db, "4060", "", "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Errorf("re-sync duplicated rows: %d hits for 4060", len(hits))
	}
}

func TestRunSyncReportsAChangedDocument(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "ginkgo", alertMD, sidecar(alertRows))
	capture(t, func() { runSync(db, dir) })

	writeCleaned(t, dir, "ginkgo", alertMD, sidecar([][]string{{"Code", "Meaning"}, {"4060", "Report generation failed"}, {"4061", "Sensor fault"}}))
	out := capture(t, func() { runSync(db, dir) })
	if !strings.Contains(out, "1 changed") {
		t.Errorf("an edited document must report as changed, got %q", out)
	}
	hits, _ := ingest.LookupRows(db, "4061", "", "", "", 50)
	if len(hits) != 1 || !strings.Contains(strings.Join(hits[0].Cells, " "), "Sensor fault") {
		t.Errorf("the edit did not land: %#v", hits)
	}
}

// A document whose tables all disappear must have its rows REMOVED, not left behind as ghosts.
func TestRunSyncRemovesTablesThatVanishedFromTheSource(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "ginkgo", alertMD, sidecar(alertRows))
	capture(t, func() { runSync(db, dir) })

	writeCleaned(t, dir, "ginkgo", "# Ginkgo Manual\n\nAll prose now.\n", `{"tables":[]}`)
	out := capture(t, func() { runSync(db, dir) })

	hits, _ := ingest.LookupRows(db, "4060", "", "", "", 50)
	if len(hits) != 0 {
		t.Errorf("rows for a vanished table must be removed, got %d", len(hits))
	}
	// The removal must also be REPORTED — a silent delete is as bad as a silent ghost.
	if !strings.Contains(out, "1 removed") {
		t.Errorf("the removal must be counted in the summary, got %q", out)
	}
}

func TestRunSyncSkipsDocumentsWithNoTables(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "prose", "# Notes\n\nNothing tabular here.\n", `{}`)
	out := capture(t, func() { runSync(db, dir) })
	if !strings.Contains(out, "synced 0 documents") {
		t.Errorf("a table-free corpus syncs nothing, got %q", out)
	}
}

func TestRunStatsOnAnEmptyContainer(t *testing.T) {
	db := newDB(t)
	out := capture(t, func() { runStats(db) })
	if !strings.Contains(out, "TOTAL") {
		t.Errorf("stats must always print a TOTAL row, got %q", out)
	}
	if !strings.Contains(out, "source_kind") {
		t.Errorf("stats must print its header, got %q", out)
	}
}

func TestRunStatsTotalsMatchTheContainer(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "ginkgo", alertMD, sidecar(alertRows))
	writeCleaned(t, dir, "aspen", strings.Replace(alertMD, "Ginkgo", "Aspen", -1), sidecar(alertRows))
	capture(t, func() { runSync(db, dir) })

	out := capture(t, func() { runStats(db) })
	lines := strings.Split(strings.TrimSpace(out), "\n")
	total := lines[len(lines)-1]
	if !strings.HasPrefix(total, "TOTAL") {
		t.Fatalf("last line must be the total, got %q", total)
	}
	// 2 documents x 1 table x 2 rows.
	if !strings.Contains(total, "2") || !strings.Contains(total, "4") {
		t.Errorf("TOTAL must report 2 tables and 4 rows, got %q", total)
	}
}

func TestRunLookupTextOutputCarriesProvenanceAndHeaders(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "ginkgo", alertMD, sidecar(alertRows))
	capture(t, func() { runSync(db, dir) })

	out := capture(t, func() { runLookup(db, "4060", "", "", "", 50, false) })
	for _, want := range []string{"Code:", "Meaning:", "4060", "Report generation failed", "1 row(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("lookup output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "col1:") {
		t.Errorf("real headers must be used, not col-N fallbacks:\n%s", out)
	}
}

func TestRunLookupJSONIsMachineReadable(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	writeCleaned(t, dir, "ginkgo", alertMD, sidecar(alertRows))
	capture(t, func() { runSync(db, dir) })

	out := capture(t, func() { runLookup(db, "4060", "", "", "", 50, true) })
	var hits []ingest.TableRowHit
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatalf("--json must emit valid JSON: %v\n%s", err, out)
	}
	if len(hits) != 1 || hits[0].Cells[0] != "4060" {
		t.Errorf("unexpected hits: %#v", hits)
	}
	if hits[0].Header[0] != "Code" {
		t.Errorf("JSON must carry the header row, got %#v", hits[0].Header)
	}
}

func TestRunLookupSaysSoWhenNothingMatches(t *testing.T) {
	db := newDB(t)
	out := capture(t, func() { runLookup(db, "nosuchvalue", "", "", "", 50, false) })
	if !strings.Contains(out, "no table row matches") {
		t.Errorf("an empty result must be stated, not silent: %q", out)
	}

	// ...and in JSON mode it stays parseable rather than printing prose.
	outJSON := capture(t, func() { runLookup(db, "nosuchvalue", "", "", "", 50, true) })
	var hits []ingest.TableRowHit
	if err := json.Unmarshal([]byte(outJSON), &hits); err != nil {
		t.Errorf("--json must stay parseable when empty: %v (%q)", err, outJSON)
	}
	if len(hits) != 0 {
		t.Errorf("want no hits, got %d", len(hits))
	}
}

func TestRunLookupHonoursTheLimit(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	many := [][]string{{"Code", "Meaning"}}
	for i := 0; i < 10; i++ {
		many = append(many, []string{"4060", fmt.Sprintf("variant %d", i)})
	}
	writeCleaned(t, dir, "many", alertMD, sidecar(many))
	capture(t, func() { runSync(db, dir) })

	out := capture(t, func() { runLookup(db, "4060", "", "", "", 3, false) })
	if !strings.Contains(out, "3 row(s)") {
		t.Errorf("--limit 3 must return 3 rows, got %q", out)
	}
}

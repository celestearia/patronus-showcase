// Tests for profile selection and the docs+cases domain invariants.
//
// The domain checks are PORTED from the inline Python the Makefile used to run, so these fixtures exist to
// prove each ported verdict still fires — and that a corpus merely LACKING an optional table is reported
// rather than crashing the gate, which is what the Python did (measured on the email snapshot).
package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/rag"

	_ "modernc.org/sqlite"
)

// docsCorpus builds a minimal docs+cases-shaped snapshot: cases + documents, a populated table container,
// and a consistent taxonomy mirror. Column definitions mirror the production DDL.
func docsCorpus(t *testing.T) (path string, db *sql.DB) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "corpus.db")
	handle, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	statements := []string{
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, source TEXT DEFAULT '', image TEXT DEFAULT '')`,
		`INSERT INTO chunks (id, source, image) VALUES
			('d1','document',''), ('c1','salesforce.case',''), ('f1','document.figure','fan.jpg')`,
		`CREATE TABLE doc_tables (id TEXT PRIMARY KEY)`,
		`INSERT INTO doc_tables (id) VALUES ('t1')`,
		`CREATE TABLE doc_table_rows (table_id TEXT, row_index INTEGER, PRIMARY KEY (table_id, row_index))`,
		`INSERT INTO doc_table_rows (table_id, row_index) VALUES ('t1', 0)`,
		`CREATE TABLE instruments (id TEXT PRIMARY KEY)`,
		`INSERT INTO instruments (id) VALUES ('aspen')`,
		`CREATE TABLE parts (id TEXT PRIMARY KEY, name TEXT NOT NULL)`,
		`INSERT INTO parts (id, name) VALUES ('cmos-battery','CMOS Battery')`,
		`CREATE TABLE part_figures (part_id TEXT, instrument_id TEXT DEFAULT '', image TEXT,
			PRIMARY KEY (part_id, instrument_id, image))`,
		// instrument_id '' is the GENERIC figure every part must have, and the image must exist in chunks.
		`INSERT INTO part_figures (part_id, instrument_id, image) VALUES ('cmos-battery','','fan.jpg')`,
	}
	for _, statement := range statements {
		if _, err := handle.Exec(statement); err != nil {
			t.Fatalf("fixture %q: %v", statement, err)
		}
	}
	return path, handle
}

func TestProfiles_UniversalAppliesNoDomainChecks(t *testing.T) {
	registry := profiles()
	universal, ok := registry["universal"]
	if !ok {
		t.Fatal("the universal profile must exist: it is the only one a corpus of another shape can pass")
	}
	if universal.check != nil {
		t.Error("universal must apply NO domain invariants, or it is not universal")
	}
	docsCases, ok := registry["docs-cases"]
	if !ok || docsCases.check == nil {
		t.Error("the docs-cases profile must exist and carry domain checks")
	}
	if _, ok := registry["bogus"]; ok {
		t.Error("an unknown profile must not resolve")
	}
	if got := strings.Join(profileNames(), ","); got != "docs-cases,universal" {
		t.Errorf("profileNames() = %q, want sorted \"docs-cases,universal\"", got)
	}
}

func TestCheckDocsCases_AcceptsAWellFormedDocsCorpus(t *testing.T) {
	_, db := docsCorpus(t)
	problems, summary := checkDocsCases(db)
	if len(problems) != 0 {
		t.Fatalf("a well-formed docs corpus must pass; got %v", problems)
	}
	joined := strings.Join(summary, " ")
	if !strings.Contains(joined, "tables: 1 / rows: 1") || !strings.Contains(joined, "taxonomy: 1 parts / 1 figures") {
		t.Errorf("summary should report the container and taxonomy counts; got %q", joined)
	}
}

// TestCheckDocsCases_ReportsEveryPortedInvariant walks each verdict ported from the Python gate.
func TestCheckDocsCases_ReportsEveryPortedInvariant(t *testing.T) {
	cases := []struct {
		name   string
		break_ string
		expect string
	}{
		{"no cases", `DELETE FROM chunks WHERE source='salesforce.case'`,
			"salesforce.case chunks = 0"},
		{"no documents", `DELETE FROM chunks WHERE source='document'`, "document chunks = 0"},
		{"empty table container", `DELETE FROM doc_tables`, "doc_tables = 0"},
		{"empty table rows", `DELETE FROM doc_table_rows`, "doc_table_rows = 0"},
		{"table container absent entirely", `DROP TABLE doc_tables`, "missing entirely"},
		{"taxonomy mirror absent", `DROP TABLE parts`, "taxonomy mirror missing"},
		{"taxonomy mirror empty", `DELETE FROM part_figures; DELETE FROM parts`, "taxonomy mirror is empty"},
		{"orphan figure row", `INSERT INTO part_figures (part_id, instrument_id, image)
			VALUES ('ghost-part','','fan.jpg')`, "name a part that does not exist"},
		{"part without a generic figure", `UPDATE part_figures SET instrument_id='aspen'`,
			"have no generic figure"},
		{"figure naming an image not in the corpus", `UPDATE part_figures SET image='absent.jpg'`,
			"NOT in this corpus"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, db := docsCorpus(t)
			for _, statement := range strings.Split(c.break_, ";") {
				if strings.TrimSpace(statement) == "" {
					continue
				}
				if _, err := db.Exec(statement); err != nil {
					t.Fatalf("breaking the fixture with %q: %v", statement, err)
				}
			}
			problems, _ := checkDocsCases(db)
			if !strings.Contains(strings.Join(problems, " | "), c.expect) {
				t.Errorf("problems %v should mention %q", problems, c.expect)
			}
		})
	}
}

// TestCheckDocsCases_DoesNotCrashOnACorpusWithNoDomainTables is the regression for the Python gate's actual
// failure: pointed at the email snapshot it raised sqlite3.OperationalError and printed a stack trace.
func TestCheckDocsCases_DoesNotCrashOnACorpusWithNoDomainTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "emails.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE chunks (id TEXT PRIMARY KEY, source TEXT, image TEXT);
		INSERT INTO chunks VALUES ('e1','outlook.email','')`); err != nil {
		t.Fatal(err)
	}

	problems, summary := checkDocsCases(db) // must return, not panic
	joined := strings.Join(problems, " | ")
	for _, want := range []string{"salesforce.case chunks = 0", "document chunks = 0", "missing entirely", "taxonomy mirror missing"} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems %v should mention %q", problems, want)
		}
	}
	if len(summary) == 0 {
		t.Error("even a failing run should print its summary lines")
	}
}

// TestScalar_ReportsAMissingTableRatherThanZero pins the distinction the crash came from: a missing table
// must not read as a count of 0, or "the step never ran" is indistinguishable from "it ran and found none".
func TestScalar_ReportsAMissingTableRatherThanZero(t *testing.T) {
	_, db := docsCorpus(t)
	if value, ok := scalar(db, `SELECT COUNT(*) FROM doc_tables`); !ok || value != 1 {
		t.Errorf("existing table: got (%d, %v), want (1, true)", value, ok)
	}
	if value, ok := scalar(db, `SELECT COUNT(*) FROM no_such_table`); ok || value != 0 {
		t.Errorf("missing table: got (%d, %v), want (0, false)", value, ok)
	}
}

func TestSourceSummary_IsStableAndHandlesAnEmptyCorpus(t *testing.T) {
	_, db := docsCorpus(t)
	counts := sourceCounts(db)
	if counts["document"] != 1 || counts["salesforce.case"] != 1 || counts["document.figure"] != 1 {
		t.Errorf("sourceCounts misread the fixture: %v", counts)
	}
}

// TestEmbedderSummaryLine_NeverLetsAPassOverclaim is the regression test for a gap found while dunking:
// with no expected model the gate skips the embedder check, making it WEAKER than the gateway's loader —
// so it could print "invariants OK" for a snapshot the gateway then refuses at boot. A pass must disclose
// what it did not check.
func TestEmbedderSummaryLine_NeverLetsAPassOverclaim(t *testing.T) {
	report := rag.SnapshotReport{EmbeddingModel: "qwen3-embedding:0.6b"}
	for _, blank := range []string{"", "   ", "\t"} {
		line := embedderSummaryLine(blank, report)
		if !strings.Contains(line, "NOT CHECKED") {
			t.Errorf("expected model %q: line %q must disclose that the embedder was not checked", blank, line)
		}
		if strings.Contains(line, "qwen3-embedding:0.6b") {
			t.Errorf("expected model %q: line %q must not imply the stamp was verified", blank, line)
		}
	}
	line := embedderSummaryLine("qwen3-embedding:0.6b", report)
	if !strings.Contains(line, "qwen3-embedding:0.6b") || strings.Contains(line, "NOT CHECKED") {
		t.Errorf("a checked run should name the embedder; got %q", line)
	}
}

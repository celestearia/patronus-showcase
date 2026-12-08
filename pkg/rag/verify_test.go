// Brutal table over VerifySnapshot: every way a snapshot can be broken, and both sides of the
// error-vs-problem line. Written as "assume it is wrong": the gate is only worth having if it fails on
// corpora the gateway would refuse, so each fixture below is a corpus someone could actually produce.
package rag

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setSnapshotMeta writes one meta key, so a fixture can contradict itself deliberately.
func setSnapshotMeta(t *testing.T, path, key, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)`, key, value); err != nil {
		t.Fatal(err)
	}
}

// goodSnapshot builds a snapshot that passes every universal invariant, as the baseline each fixture
// below breaks in exactly one way.
func goodSnapshot(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "corpus.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
		{id: "a", source: "document", vec: []float32{1, 0, 0}},
		{id: "b", source: "document", vec: []float32{0, 1, 0}},
	})
	setSnapshotMeta(t, path, "embedding_model", "qwen3-embedding:0.6b")
	setSnapshotMeta(t, path, "dim", "3")
	setSnapshotMeta(t, path, "row_count", "2")
	// writeTestSnapshot is shared with the loader tests and leaves `text` at its '' default, which the
	// loader does not care about but VerifySnapshot rightly rejects (measured: both production corpora have
	// zero empty-text chunks). Fill it here rather than changing the shared helper's semantics.
	execOn(t, path, `UPDATE chunks SET text = 'some grounded sentence'`)
	return path
}

func TestVerifySnapshot_AcceptsAWellFormedCorpus(t *testing.T) {
	report, err := VerifySnapshot(goodSnapshot(t), "qwen3-embedding:0.6b")
	if err != nil {
		t.Fatalf("a well-formed snapshot must verify: %v", err)
	}
	if !report.OK() {
		t.Fatalf("unexpected problems: %v", report.Problems)
	}
	if report.Chunks != 2 || report.Dim != 3 || report.SourceCounts["document"].Chunks != 2 {
		t.Errorf("report misread the corpus: %+v", report)
	}
}

// TestVerifySnapshot_UninspectableCorporaAreErrorsNotProblems pins the error/problem split: these cannot
// be inspected at all, so continuing would mean reading a layout we do not understand.
func TestVerifySnapshot_UninspectableCorporaAreErrorsNotProblems(t *testing.T) {
	dir := t.TempDir()

	notSQLite := filepath.Join(dir, "text.db")
	if err := os.WriteFile(notSQLite, []byte("this is not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	noMeta := filepath.Join(dir, "nometa.db")
	db, err := sql.Open("sqlite", "file:"+noMeta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE chunks (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	wrongSchema := filepath.Join(dir, "v2.db")
	writeTestSnapshot(t, wrongSchema, SnapshotSchemaVersion+1, []testRow{{id: "a", source: "document", vec: []float32{1}}})

	noChunks := filepath.Join(dir, "nochunks.db")
	db2, err := sql.Open("sqlite", "file:"+noChunks)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db2.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO meta (key, value) VALUES ('schema_version', '1')`); err != nil {
		t.Fatal(err)
	}
	db2.Close()

	cases := []struct{ name, path, wantIn string }{
		{"missing file", filepath.Join(dir, "absent.db"), "no such file"},
		{"a directory", dir, "not a regular file"},
		{"not a database", notSQLite, ""},
		{"no meta table", noMeta, "meta.schema_version"},
		{"unsupported schema version", wrongSchema, "schema_version"},
		{"no chunks table", noChunks, "chunks table"},
		{"empty path", "", "no snapshot path"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := VerifySnapshot(c.path, "qwen3-embedding:0.6b")
			if err == nil {
				t.Fatalf("%s must be an error, not a pass", c.name)
			}
			if c.wantIn != "" && !strings.Contains(err.Error(), c.wantIn) {
				t.Errorf("error should mention %q; got: %v", c.wantIn, err)
			}
		})
	}
}

// TestVerifySnapshot_ReportsEveryBrokenInvariant walks each row/meta invariant, and asserts the problem
// is COLLECTED (so one run lists everything an operator must fix) rather than returned as an error.
func TestVerifySnapshot_ReportsEveryBrokenInvariant(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(t *testing.T, path string)
		expect string
		model  string
	}{
		{name: "row_count disagrees with reality", expect: "not what its exporter claims",
			break_: func(t *testing.T, path string) { setSnapshotMeta(t, path, "row_count", "99") }},
		{name: "meta.dim missing", expect: "meta.dim is missing",
			break_: func(t *testing.T, path string) { execOn(t, path, `DELETE FROM meta WHERE key='dim'`) }},
		{name: "meta.dim is zero", expect: "cannot be a vector width",
			break_: func(t *testing.T, path string) { setSnapshotMeta(t, path, "dim", "0") }},
		{name: "unstamped but a model is expected", expect: "records no embedding model",
			break_: func(t *testing.T, path string) { execOn(t, path, `DELETE FROM meta WHERE key='embedding_model'`) }},
		{name: "stamped with another embedder", expect: "degrades retrieval silently",
			break_: func(t *testing.T, path string) { setSnapshotMeta(t, path, "embedding_model", "bge-m3") }},
		{name: "a chunk has an empty id", expect: "empty id",
			break_: func(t *testing.T, path string) { execOn(t, path, `UPDATE chunks SET id='' WHERE id='a'`) }},
		{name: "a chunk has empty text", expect: "empty text",
			break_: func(t *testing.T, path string) { execOn(t, path, `UPDATE chunks SET text='   ' WHERE id='a'`) }},
		{name: "a chunk has no vector", expect: "no vector",
			break_: func(t *testing.T, path string) { execOn(t, path, `UPDATE chunks SET vector=NULL WHERE id='a'`) }},
		{name: "a vector is truncated", expect: "not dim*4",
			break_: func(t *testing.T, path string) { execOn(t, path, `UPDATE chunks SET vector=X'0000' WHERE id='a'`) }},
		{name: "chunks mix vector widths", expect: "different dims",
			break_: func(t *testing.T, path string) { execOn(t, path, `UPDATE chunks SET dim=7 WHERE id='a'`) }},
		{name: "no expected model skips the embedder check", expect: "", model: "-",
			break_: func(t *testing.T, path string) { setSnapshotMeta(t, path, "embedding_model", "bge-m3") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := goodSnapshot(t)
			c.break_(t, path)
			expected := "qwen3-embedding:0.6b"
			if c.model == "-" {
				expected = "" // deliberately no expectation
			}
			report, err := VerifySnapshot(path, expected)
			if err != nil {
				t.Fatalf("this is a PROBLEM, not an error (the snapshot is still inspectable): %v", err)
			}
			if c.expect == "" {
				if !report.OK() {
					t.Fatalf("expected no problems, got %v", report.Problems)
				}
				return
			}
			if report.OK() {
				t.Fatalf("broken invariant %q went unreported", c.name)
			}
			if !strings.Contains(strings.Join(report.Problems, " | "), c.expect) {
				t.Errorf("problems %v should mention %q", report.Problems, c.expect)
			}
		})
	}
}

// TestVerifySnapshot_AnEmptyCorpusIsReported covers the zero boundary: a snapshot with no rows at all.
func TestVerifySnapshot_AnEmptyCorpusIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, nil)
	report, err := VerifySnapshot(path, "")
	if err != nil {
		t.Fatalf("an empty corpus is inspectable, so this is a problem not an error: %v", err)
	}
	if !strings.Contains(strings.Join(report.Problems, " | "), "ground nothing") {
		t.Errorf("an empty corpus must be reported; problems were %v", report.Problems)
	}
}

// REGRESSION: the per-source counter reported CHUNKS and was read as documents.
//
// Measured on the shipped corpus when this was reported: salesforce.case 315 chunks from 128 cases, document
// 2,875 from 294, document.figure 3,066 from 190 — every one roughly 2–3x the number an operator meant. The
// report now carries both, and this fixture makes them DIFFER, so a Docs field that was secretly a copy of
// Chunks (or vice versa) fails instead of looking plausible.
func TestVerifySnapshot_CountsDocumentsSeparatelyFromChunks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
		{id: "a1", source: "document", vec: []float32{1, 0, 0}},
		{id: "a2", source: "document", vec: []float32{0, 1, 0}},
		{id: "a3", source: "document", vec: []float32{0, 0, 1}},
		{id: "b1", source: "salesforce.case", vec: []float32{1, 1, 0}},
		{id: "b2", source: "salesforce.case", vec: []float32{0, 1, 1}},
	})
	setSnapshotMeta(t, path, "embedding_model", "m")
	setSnapshotMeta(t, path, "dim", "3")
	setSnapshotMeta(t, path, "row_count", "5")
	execOn(t, path, `UPDATE chunks SET text = 'grounded'`)
	// Three document chunks from TWO documents; two case chunks from ONE case.
	execOn(t, path, `UPDATE chunks SET doc_id = 'doc:one' WHERE id IN ('a1','a2')`)
	execOn(t, path, `UPDATE chunks SET doc_id = 'doc:two' WHERE id = 'a3'`)
	execOn(t, path, `UPDATE chunks SET doc_id = 'sfcase:00001' WHERE id IN ('b1','b2')`)

	report, err := VerifySnapshot(path, "m")
	if err != nil {
		t.Fatalf("fixture must verify: %v", err)
	}
	for label, want := range map[string]SourceCount{
		"document":        {Chunks: 3, Docs: 2},
		"salesforce.case": {Chunks: 2, Docs: 1},
	} {
		if got := report.SourceCounts[label]; got != want {
			t.Errorf("%s = %+v, want %+v", label, got, want)
		}
	}
}

// TestSnapshotReport_SourcesAreStablyOrdered keeps printed gate output from churning run to run.
func TestSnapshotReport_SourcesAreStablyOrdered(t *testing.T) {
	report := SnapshotReport{SourceCounts: map[string]SourceCount{
		"z": {Chunks: 1}, "a": {Chunks: 2}, "m": {Chunks: 3},
	}}
	got := strings.Join(report.Sources(), ",")
	if got != "a,m,z" {
		t.Errorf("Sources() = %q, want sorted \"a,m,z\"", got)
	}
}

// execOn runs a statement against a fixture snapshot.
func execOn(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

// REGRESSION: adding the per-source document count made a snapshot WITHOUT a doc_id column unavailable.
//
// The first version ran one query with COUNT(DISTINCT doc_id) and appended its failure as a Problem, so a
// corpus missing an optional column stopped serving — an invariant violation over a reporting nicety. Every
// snapshot the exporter writes has doc_id, but "every snapshot we ship" is not the same claim as "every
// snapshot", and grounding does not depend on the column at all.
func TestVerifySnapshot_AMissingDocIDColumnDegradesTheCountAndNothingElse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately NO doc_id, otherwise the schema the loader reads.
	if _, err := db.Exec(`CREATE TABLE chunks (id TEXT PRIMARY KEY, source TEXT DEFAULT '',
		text TEXT DEFAULT '', vector BLOB, dim INTEGER);
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chunks (id, source, text, vector, dim)
		VALUES ('a','document','grounded',X'0000803F0000000000000000',3),
		       ('b','document','grounded',X'000000000000803F00000000',3)`); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"schema_version": fmt.Sprint(SnapshotSchemaVersion), "embedding_model": "m", "dim": "3", "row_count": "2",
	} {
		if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES (?,?)`, key, value); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	report, err := VerifySnapshot(path, "m")
	if err != nil {
		t.Fatalf("a corpus without doc_id must still verify: %v", err)
	}
	if !report.OK() {
		t.Fatalf("a missing doc_id column is not an invariant violation; problems: %v", report.Problems)
	}
	count := report.SourceCounts["document"]
	if count.Chunks != 2 {
		t.Errorf("chunks = %d, want 2 — the fallback must still count them", count.Chunks)
	}
	// 0 means NOT MEASURED, which is a different fact from "zero documents". The surface shows a document
	// count only when it has one, so 0 renders as absent rather than as a claim.
	if count.Docs != 0 {
		t.Errorf("docs = %d, want 0 (not measured) when the column is absent", count.Docs)
	}
}

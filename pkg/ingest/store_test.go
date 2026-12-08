package ingest

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func row(id string, vec ...float32) Row { return Row{ID: id, Source: "email", Text: id, Vector: vec} }

func countRows(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM chunks").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The streaming writer must accumulate rows across many AddRows calls into one snapshot (this is what
// makes ingest memory-bounded — the whole corpus is never held at once).
func TestSnapshotWriterMultiBatch(t *testing.T) {
	out := filepath.Join(t.TempDir(), "s.db")
	w, err := NewSnapshotWriter(out)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	if err := w.AddRows([]Row{row("a", 1, 0), row("b", 0, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := w.AddRows([]Row{row("c", 1, 1)}); err != nil {
		t.Fatal(err)
	}
	n, err := w.Finalize()
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || countRows(t, out) != 3 {
		t.Fatalf("want 3 rows across 2 batches, got n=%d file=%d", n, countRows(t, out))
	}
	// meta row_count reflects the total.
	db, _ := sql.Open("sqlite", "file:"+out+"?mode=ro")
	defer db.Close()
	var rc string
	_ = db.QueryRow("SELECT value FROM meta WHERE key='row_count'").Scan(&rc)
	if rc != "3" {
		t.Errorf("meta row_count = %q, want 3", rc)
	}
}

// A dim mismatch across batches must fail closed (a ragged corpus would corrupt retrieval).
func TestSnapshotWriterRaggedDimAcrossBatches(t *testing.T) {
	out := filepath.Join(t.TempDir(), "s.db")
	w, _ := NewSnapshotWriter(out)
	defer w.Abort()
	if err := w.AddRows([]Row{row("a", 1, 0, 0)}); err != nil { // dim 3
		t.Fatal(err)
	}
	if err := w.AddRows([]Row{row("b", 1, 0)}); err == nil { // dim 2 -> must error
		t.Error("dim mismatch across batches must fail closed")
	}
}

func TestSnapshotWriterAbortRemovesTemp(t *testing.T) {
	out := filepath.Join(t.TempDir(), "s.db")
	w, _ := NewSnapshotWriter(out)
	_ = w.AddRows([]Row{row("a", 1)})
	w.Abort()
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Error("Abort must remove the temp DB")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("aborted writer must not leave a final snapshot")
	}
}

// A deferred Abort after a successful Finalize must NOT delete the finished snapshot.
func TestSnapshotWriterAbortIsNoopAfterFinalize(t *testing.T) {
	out := filepath.Join(t.TempDir(), "s.db")
	w, _ := NewSnapshotWriter(out)
	_ = w.AddRows([]Row{row("a", 1)})
	if _, err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	w.Abort() // deferred in real callers — must be a no-op here
	if _, err := os.Stat(out); err != nil {
		t.Errorf("Finalize'd snapshot must survive a later Abort: %v", err)
	}
}

func TestSnapshotWriterEmptyFinalizeFailsClosed(t *testing.T) {
	out := filepath.Join(t.TempDir(), "s.db")
	w, _ := NewSnapshotWriter(out)
	defer w.Abort()
	if _, err := w.Finalize(); err == nil {
		t.Error("finalizing with no rows must error")
	}
}

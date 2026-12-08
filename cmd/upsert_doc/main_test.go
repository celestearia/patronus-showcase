package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// warnStaleTables is the honest-failure path: this tool has no sidecar to re-extract tables from, so
// when a doc it upserts already has structured tables, it must SAY the container is now stale rather
// than leave the FSE with rows describing content that changed. It had no tests.

// captureStderr returns whatever fn writes to stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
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
	os.Stderr = orig
	return <-done
}

// snapshotWithTables builds a db file holding a doc_tables row for each given doc id.
func snapshotWithTables(t *testing.T, docIDs ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snap.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE doc_tables (id TEXT PRIMARY KEY, doc_id TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i, id := range docIDs {
		if _, err := db.Exec(`INSERT INTO doc_tables (id, doc_id) VALUES (?, ?)`,
			id+"#tbl"+string(rune('0'+i)), id); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestWarnStaleTablesWarnsWhenTheDocHasStoredTables(t *testing.T) {
	path := snapshotWithTables(t, "doc:primer")
	out := captureStderr(t, func() { warnStaleTables(path, "doc:primer") })
	if !strings.Contains(out, "1 structured table") {
		t.Errorf("want a stale-table warning naming the count, got %q", out)
	}
	if !strings.Contains(out, "doc:primer") {
		t.Errorf("the warning must name the document, got %q", out)
	}
	// It must tell the operator how to recover, not just that something is wrong.
	if !strings.Contains(out, "cmd/tables --sync") {
		t.Errorf("the warning must name the recovery command, got %q", out)
	}
}

func TestWarnStaleTablesIsSilentWhenTheDocHasNone(t *testing.T) {
	path := snapshotWithTables(t, "doc:other")
	if out := captureStderr(t, func() { warnStaleTables(path, "doc:primer") }); out != "" {
		t.Errorf("a doc with no stored tables must warn about nothing, got %q", out)
	}
}

func TestWarnStaleTablesIsSilentOnAPreFeatureSnapshot(t *testing.T) {
	// A snapshot exported before the table container existed has no doc_tables at all. That is not a
	// fault to report — there is simply nothing that can be stale.
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if out := captureStderr(t, func() { warnStaleTables(path, "doc:primer") }); out != "" {
		t.Errorf("a pre-container snapshot must be silent, got %q", out)
	}
}

func TestWarnStaleTablesIsSilentOnAMissingOrUnreadableSnapshot(t *testing.T) {
	for _, path := range []string{
		filepath.Join(t.TempDir(), "nope.db"),
		"", // empty path
	} {
		if out := captureStderr(t, func() { warnStaleTables(path, "doc:primer") }); out != "" {
			t.Errorf("path %q must not warn, got %q", path, out)
		}
	}
}

func TestWarnStaleTablesCountsEveryTableForTheDoc(t *testing.T) {
	path := snapshotWithTables(t, "doc:primer", "doc:primer", "doc:primer")
	out := captureStderr(t, func() { warnStaleTables(path, "doc:primer") })
	if !strings.Contains(out, "3 structured table") {
		t.Errorf("want all 3 counted, got %q", out)
	}
}

// The check opens the snapshot read-only: upserting must never be able to mutate the container here.
func TestWarnStaleTablesDoesNotMutateTheSnapshot(t *testing.T) {
	path := snapshotWithTables(t, "doc:primer")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	captureStderr(t, func() { warnStaleTables(path, "doc:primer") })
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() {
		t.Errorf("the snapshot changed size: %d -> %d", before.Size(), after.Size())
	}
}

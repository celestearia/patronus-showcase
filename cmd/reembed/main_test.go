// Tests for the reembed no-data-loss verify. modernc.org/sqlite is pure-Go (no cgo), so these run anywhere.
package main

import (
	"database/sql"
	"fmt"
	"testing"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE chunks (id TEXT, source TEXT, vector BLOB, dim INTEGER)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertChunk(t *testing.T, db *sql.DB, id, source string, vecLen, dim int) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO chunks (id, source, vector, dim) VALUES (?,?,?,?)`,
		id, source, make([]byte, vecLen), dim); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyStaging(t *testing.T) {
	db := newTestDB(t)
	for i := 0; i < 3; i++ {
		insertChunk(t, db, fmt.Sprintf("c%d", i), "salesforce.case", 4096, 1024)
	}
	for i := 0; i < 2; i++ {
		insertChunk(t, db, fmt.Sprintf("d%d", i), "document", 4096, 1024)
	}
	if err := verifyStaging(db, 5, 3); err != nil {
		t.Fatalf("expected pass (5 chunks, 3 cases), got %v", err)
	}
	if err := verifyStaging(db, 4, 3); err == nil {
		t.Fatal("wrong total must fail verify")
	}
	if err := verifyStaging(db, 5, 2); err == nil {
		t.Fatal("wrong case count must fail verify")
	}
}

// Regression (the cutover blocker): the case count must be MEASURED, never hardcoded to 315. A corpus with
// any other case count must verify against its OWN measured count — otherwise the next Salesforce-case
// ingest silently breaks every future re-embed.
func TestVerifyStagingCaseCountNotHardcoded(t *testing.T) {
	db := newTestDB(t)
	insertChunk(t, db, "c0", "salesforce.case", 4096, 1024)
	insertChunk(t, db, "d0", "document", 4096, 1024)
	got, err := countCases(db)
	if err != nil || got != 1 {
		t.Fatalf("countCases = %d,%v want 1", got, err)
	}
	if err := verifyStaging(db, 2, got); err != nil {
		t.Fatalf("a 1-case corpus must verify against its measured count (was hardcoded 315), got %v", err)
	}
}

func TestVerifyStagingRejectsBadVectorLenOrDim(t *testing.T) {
	db := newTestDB(t)
	insertChunk(t, db, "c0", "salesforce.case", 4096, 1024)
	insertChunk(t, db, "shortvec", "document", 2048, 1024) // not a 1024-dim (4096-byte) vector
	if err := verifyStaging(db, 2, 1); err == nil {
		t.Fatal("a wrong-length vector must fail verify")
	}
	db2 := newTestDB(t)
	insertChunk(t, db2, "c0", "salesforce.case", 4096, 1024)
	insertChunk(t, db2, "wrongdim", "document", 4096, 768) // right bytes, wrong dim
	if err := verifyStaging(db2, 2, 1); err == nil {
		t.Fatal("a wrong dim must fail verify")
	}
}

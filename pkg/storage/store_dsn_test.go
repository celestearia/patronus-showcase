// Tests for the store's connection DSN: the pragmas that carry lock behaviour and referential integrity.
//
// BUSINESS PURPOSE: all three pragmas used to be weaker than they looked. busy_timeout was absent
// entirely (the driver defaults to 0 — fail instantly), journal_mode was re-executed on every boot even
// though it is persistent, and foreign_keys was executed AFTER connecting, binding it to one pooled
// connection when the pragma is per-connection and defaults to OFF. Each of these fails SILENTLY: a lost
// boot that degrades to a dead Admin surface, a redundant write that needs a lock, and ON DELETE CASCADE
// quietly not cascading. These tests pin all three.
// CRITICALITY LEVEL: HIGH - referential integrity and restart survivability.
package storage

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pragmaValues reads the three pragmas from a CONNECTION OPENED INDEPENDENTLY of any store, which is the
// point: it is what a second pooled connection would see. The old executed-after-connect approach passed
// a check on its own connection and would have failed this one.
func pragmaValues(t *testing.T, path string) (foreignKeys, journalMode, busyTimeout string) {
	t.Helper()
	db, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		t.Fatalf("open with storeDSN: %v", err)
	}
	defer db.Close()
	if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatalf("read foreign_keys: %v", err)
	}
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	return foreignKeys, journalMode, busyTimeout
}

func TestStoreDSN_SetsEveryPragmaOnAnIndependentConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pragmas.sqlite3")
	store := openStoreAt(t, path)
	defer store.Close()

	foreignKeys, journalMode, busyTimeout := pragmaValues(t, path)
	if foreignKeys != "1" {
		t.Errorf("foreign_keys = %q on a second connection, want 1 — ON DELETE CASCADE would not cascade", foreignKeys)
	}
	if journalMode != "wal" {
		t.Errorf("journal_mode = %q, want wal", journalMode)
	}
	if busyTimeout != "5000" {
		t.Errorf("busy_timeout = %q, want 5000 — a contended open would fail instantly", busyTimeout)
	}
}

// TestStoreDSN_SurvivesAwkwardPaths covers the silent-degradation case found by measurement: an
// unescaped path containing "?" swallowed the query string and dropped busy_timeout back to 0.
// PATRONUS_SQLITE_PATH is operator-supplied, so the path is not a trusted shape.
func TestStoreDSN_SurvivesAwkwardPaths(t *testing.T) {
	base := t.TempDir()
	for _, awkward := range []string{"plain", "with space", "question?mark", "hash#mark", "per%cent", "amp&sand"} {
		t.Run(awkward, func(t *testing.T) {
			dir := filepath.Join(base, awkward)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Skipf("filesystem will not hold a directory named %q: %v", awkward, err)
			}
			path := filepath.Join(dir, "s.sqlite3")
			foreignKeys, journalMode, busyTimeout := pragmaValues(t, path)
			if foreignKeys != "1" || journalMode != "wal" || busyTimeout != "5000" {
				t.Errorf("path %q degraded the pragmas: fk=%s journal=%s busy=%s",
					path, foreignKeys, journalMode, busyTimeout)
			}
		})
	}
}

// TestForeignKeysAreEnforced proves the FK constraint is live.
//
// It deletes the session row DIRECTLY, bypassing DeleteChatSession — which was the first version of this
// test and proved nothing, because that method deletes chat_messages and chat_archives EXPLICITLY before
// the session row, so it behaves identically with foreign_keys off. Measured: removing foreign_keys(1)
// from the DSN failed no existing test in this package. So FK enforcement is not load-bearing for any
// current path; it is defence for the ON DELETE CASCADE the schema declares, which would otherwise be
// decorative the moment a future path deletes a session without the explicit sweep.
func TestForeignKeysAreEnforced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cascade.sqlite3")
	store := openStoreAt(t, path)
	ctx := context.Background()

	session, err := store.CreateChatSession(ctx, seedUser(t, store, "cascade_test_session"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := store.AppendMessage(ctx, ChatMessageInput{
		SessionID: session.ID, Role: "user", Content: "a turn of conversation",
	}); err != nil {
		t.Fatalf("append message: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Delete ONLY the parent row, on a connection that carries the DSN's pragmas.
	raw, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.ExecContext(ctx, `DELETE FROM chat_sessions WHERE session_id = ?`, session.ID); err != nil {
		t.Fatalf("delete the session row: %v", err)
	}
	var orphans int
	if err := raw.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM chat_messages WHERE session_id = ?`, session.ID).Scan(&orphans); err != nil {
		t.Fatalf("count orphans: %v", err)
	}
	if orphans != 0 {
		t.Errorf("%d message row(s) outlived their session — ON DELETE CASCADE did not fire, so "+
			"foreign_keys is OFF on this connection", orphans)
	}
}

// TestStore_OpenWaitsForAHeldWriteLock is the DETERMINISTIC regression test for busy_timeout.
//
// The obvious version — N goroutines opening at once — is a weak guard: measured over three runs it fails
// 3/8, 5/8 and 3/8 times without the fix, so it passes by luck often enough to let a regression through.
// This instead HOLDS the write lock for a known interval and then opens: with busy_timeout the open waits
// and succeeds; with the driver's default of 0 it returns SQLITE_BUSY immediately, every time.
//
// That open is what a `make SERVE` restart does while its predecessor drains (1s wait against a 10s
// shutdown grace), and a losing open degrades to a nil store: no persistence, and a 403 on every admin
// route behind a single log line.
func TestStore_OpenWaitsForAHeldWriteLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.sqlite3")
	seed := openStoreAt(t, path)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	holder, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()

	// BEGIN IMMEDIATE takes the write lock up front, so the hold is not racing the first statement.
	tx, err := holder.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(context.Background(),
		`INSERT OR REPLACE INTO schema_migrations (version, applied_at) VALUES (9999, 'lock-holder')`); err != nil {
		t.Fatalf("take the write lock: %v", err)
	}

	const hold = 300 * time.Millisecond
	released := make(chan struct{})
	go func() {
		time.Sleep(hold)
		_ = tx.Commit()
		close(released)
	}()

	start := time.Now()
	store, err := OpenSQLiteChatSessionStore(path) // must WAIT, not fail
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("open while a write lock was held failed after %s: %v — busy_timeout is not in effect",
			elapsed, err)
	}
	defer store.Close()
	<-released
	if elapsed < hold/2 {
		t.Errorf("the open returned in %s, faster than the %s lock hold — it cannot have waited for the "+
			"lock, so this test is not exercising busy_timeout", elapsed, hold)
	}
}

// Session-store statistics: counted, not estimated.
//
// CRITICALITY LEVEL: MED. The assertion that matters is that a counting FAILURE is an error rather than a
// zero — a surface showing "0 sessions" because the query failed reads as an empty database.
package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionStoreStats_CountsWhatIsThere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.sqlite3")
	store := openStoreAt(t, path)
	defer store.Close()
	ctx := context.Background()

	empty, err := store.SessionStoreStats(ctx, path)
	if err != nil {
		t.Fatalf("empty store: %v", err)
	}
	if empty.Sessions != 0 || empty.Messages != 0 {
		t.Errorf("a fresh store holds no chats; got %+v", empty)
	}
	// Built-in roles exist from boot, so a zero there would mean the seeding never ran.
	if empty.Roles == 0 {
		t.Error("the built-in roles must be counted")
	}
	if empty.SizeBytes <= 0 {
		t.Error("an existing database occupies bytes on disk")
	}

	session, err := store.CreateChatSession(ctx, seedUser(t, store, "stats_test_session"))
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"user", "assistant"} {
		if err := store.AppendMessage(ctx, ChatMessageInput{
			SessionID: session.ID, Role: role, Content: "a turn",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetInstanceSetting(ctx, "retrieval.hier_text_k", "6"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetChatSessionArchived(ctx, session.ID, true); err != nil {
		t.Fatal(err)
	}

	filled, err := store.SessionStoreStats(ctx, path)
	if err != nil {
		t.Fatalf("filled store: %v", err)
	}
	if filled.Sessions != 1 || filled.Messages != 2 || filled.Archived != 1 || filled.Settings != 1 {
		t.Errorf("counts did not follow the writes: %+v", filled)
	}
}

// TestSessionStoreStats_SizeIncludesTheWAL is the reason size is a sum rather than one stat: in WAL mode
// recent writes live beside the main file, so reporting that file alone shows a database that appears not
// to grow while it is being written to all day.
func TestSessionStoreStats_SizeIncludesTheWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.sqlite3")
	store := openStoreAt(t, path)
	defer store.Close()
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		session, err := store.CreateChatSession(ctx, seedUser(t, store, "wal_test_session"))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AppendMessage(ctx, ChatMessageInput{
			SessionID: session.ID, Role: "user", Content: "padding to push bytes into the WAL",
		}); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := store.SessionStoreStats(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	main, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	wal, walErr := os.Stat(path + "-wal")
	if walErr == nil && wal.Size() > 0 && stats.SizeBytes <= main.Size() {
		t.Errorf("size %d excludes a %d-byte WAL — the store would look smaller than it is",
			stats.SizeBytes, wal.Size())
	}
	if stats.SizeBytes < main.Size() {
		t.Errorf("size %d is below the main file alone (%d)", stats.SizeBytes, main.Size())
	}
}

// TestSessionStoreStats_FailsRatherThanReportingZero: a count that could not run must not render as none.
func TestSessionStoreStats_FailsRatherThanReportingZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.sqlite3")
	store := openStoreAt(t, path)
	defer store.Close()
	execOnStoreFile(t, path, `DROP TABLE chat_messages`)

	if _, err := store.SessionStoreStats(context.Background(), path); err == nil {
		t.Error("a failed count must be an error, not a partial snapshot of zeroes")
	}
}

// TestDatabaseBytes_UnknownPathIsZeroNotAGuess pins the absent-size case the handler renders as unknown.
func TestDatabaseBytes_UnknownPathIsZeroNotAGuess(t *testing.T) {
	if got := databaseBytes(filepath.Join(t.TempDir(), "absent.sqlite3")); got != 0 {
		t.Errorf("databaseBytes of a missing file = %d, want 0", got)
	}
	if got := databaseBytes(""); got != 0 {
		t.Errorf("databaseBytes of an empty path = %d, want 0", got)
	}
}

package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLiteChatSessionStoreCreatesReadableSession(t *testing.T) {
	t.Parallel()

	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "patronus-test.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	owner := seedUser(t, store, "test_user")
	session, err := store.CreateChatSession(context.Background(), owner)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	if session.ID == "" || session.UserID != owner {
		t.Fatalf("unexpected session: %#v", session)
	}
	if session.Title != "New support thread" || session.Snippet != "No prompt sent yet" {
		t.Fatalf("unexpected new-session labels: %#v", session)
	}
	if session.CreatedAt.IsZero() || session.UpdatedAt.IsZero() {
		t.Fatalf("missing timestamps: %#v", session)
	}

	got, err := store.GetChatSession(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.ID != session.ID || got.UserID != owner {
		t.Fatalf("stored session mismatch: got=%#v want=%#v", got, session)
	}
}

// Item 7 durability: archive/unarchive persist to GetChatSession, and delete removes the session (and its
// turns) so a later Get errors — the actions survive a reload rather than living only in client state.
func TestChatSessionArchiveAndDeletePersist(t *testing.T) {
	t.Parallel()

	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "patronus-test.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	ctx := context.Background()

	session, err := store.CreateChatSession(ctx, seedUser(t, store, "test_user"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	appendMsg(t, store, session.ID, "user", "keep this turn")

	if err := store.SetChatSessionArchived(ctx, session.ID, true); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if got, _ := store.GetChatSession(ctx, session.ID); !got.Archived {
		t.Fatalf("archived flag did not persist: %#v", got)
	}
	if err := store.SetChatSessionArchived(ctx, session.ID, false); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
	if got, _ := store.GetChatSession(ctx, session.ID); got.Archived {
		t.Fatalf("unarchive did not persist: %#v", got)
	}

	if err := store.DeleteChatSession(ctx, session.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.GetChatSession(ctx, session.ID); err == nil {
		t.Fatal("GetChatSession must error after delete (session gone)")
	}
}

// appendMsg is a test helper that fails on any AppendMessage error.
func appendMsg(t *testing.T, store *SQLiteChatSessionStore, sessionID, role, content string) {
	t.Helper()
	if err := store.AppendMessage(context.Background(), ChatMessageInput{SessionID: sessionID, Role: role, Content: content}); err != nil {
		t.Fatalf("append %s: %v", role, err)
	}
}

// AppendMessage + ListRecentMessages: turns come back oldest-first, and the session rolls up (count, title
// from the first user turn, snippet = latest).
func TestChatMessages_AppendListRollup(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "msgs.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	session, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	appendMsg(t, store, session.ID, "user", "How do I change the clock on a Ginkgo?")
	appendMsg(t, store, session.ID, "assistant", "Enable NTP in Settings.")
	appendMsg(t, store, session.ID, "user", "and on a Vine?")

	turns, err := store.ListRecentMessages(ctx, session.ID, 12)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(turns) != 3 {
		t.Fatalf("want 3 turns, got %d: %+v", len(turns), turns)
	}
	if turns[0].Role != "user" || turns[0].Content != "How do I change the clock on a Ginkgo?" {
		t.Errorf("oldest turn wrong (ordering): %+v", turns[0])
	}
	if turns[2].Content != "and on a Vine?" {
		t.Errorf("newest turn must be last: %+v", turns[2])
	}

	got, err := store.GetChatSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.MessageCount != 3 {
		t.Errorf("message_count = %d, want 3", got.MessageCount)
	}
	if got.Title != "How do I change the clock on a Ginkgo?" {
		t.Errorf("title must be the FIRST user turn, got %q", got.Title)
	}
	if got.Snippet != "and on a Vine?" {
		t.Errorf("snippet must be the latest turn, got %q", got.Snippet)
	}
}

// ListRecentMessages returns the RECENT tail (not the head) when a thread exceeds the limit, still oldest-first.
func TestChatMessages_ListRecentTrimsToRecentTail(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "trim.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	session, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for i := 0; i < 20; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		appendMsg(t, store, session.ID, role, fmt.Sprintf("turn-%02d", i))
	}
	turns, err := store.ListRecentMessages(ctx, session.ID, 5)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(turns) != 5 {
		t.Fatalf("want 5, got %d", len(turns))
	}
	if turns[0].Content != "turn-15" || turns[4].Content != "turn-19" {
		t.Errorf("recent-tail wrong: first=%q last=%q (want turn-15 .. turn-19)", turns[0].Content, turns[4].Content)
	}
}

// Regression (the flake): ListRecentMessages must order by INSERTION (rowid), not the wall-clock created_at,
// which is not guaranteed monotonic. We force created_at to run BACKWARD relative to insertion (the worst
// case of a backward clock step) and assert the recent tail is still the last-inserted turns, oldest-first.
// On the old created_at-primary query this selected the WRONG tail (the oldest turns) and mis-ordered it.
func TestChatMessages_ListRecentOrdersByInsertionNotWallClock(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "clock.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	session, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for i := 0; i < 6; i++ {
		appendMsg(t, store, session.ID, "user", fmt.Sprintf("turn-%02d", i))
	}
	// Invert created_at vs insertion order: the newest-inserted row (largest rowid) gets the SMALLEST stamp.
	if _, err := store.db.ExecContext(ctx,
		`UPDATE chat_messages SET created_at = printf('2020-01-01T00:00:%02dZ', 50 - rowid) WHERE session_id = ?`,
		session.ID); err != nil {
		t.Fatalf("skew created_at: %v", err)
	}
	turns, err := store.ListRecentMessages(ctx, session.ID, 3)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := []string{}
	for _, turn := range turns {
		got = append(got, turn.Content)
	}
	want := []string{"turn-03", "turn-04", "turn-05"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("recent tail must follow insertion order despite a backward clock: got %v, want %v", got, want)
	}
}

// A message for a non-existent session must error AND leave nothing behind (the transaction rolls back).
func TestChatMessages_AppendToMissingSessionErrors(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "missing.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.AppendMessage(ctx, ChatMessageInput{SessionID: "session_missing", Role: "user", Content: "hi"}); err == nil {
		t.Fatal("appending to a non-existent session must error")
	}
	turns, err := store.ListRecentMessages(ctx, "session_missing", 12)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(turns) != 0 {
		t.Errorf("a failed append must persist nothing, got %+v", turns)
	}
}

func TestChatMessages_InvalidRoleRejected(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "role.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	session, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := store.AppendMessage(ctx, ChatMessageInput{SessionID: session.ID, Role: "system", Content: "x"}); err == nil {
		t.Error("a role other than user/assistant must be rejected")
	}
}

// The title locks to the FIRST user turn: an assistant-first turn does not claim it, and a later user turn
// does not overwrite it. Long content is rune-truncated with an ellipsis.
func TestChatMessages_TitleFromFirstUserTurnStable(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "title.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	session, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	appendMsg(t, store, session.ID, "assistant", "a greeting before any question")
	mid, err := store.GetChatSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if mid.Title != "New support thread" {
		t.Errorf("assistant-first must NOT set the title, got %q", mid.Title)
	}

	long := strings.Repeat("é", 200) // multi-byte, over the 80-rune title cap
	appendMsg(t, store, session.ID, "user", long)
	appendMsg(t, store, session.ID, "user", "a later question that must not replace the title")
	got, err := store.GetChatSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if runes := []rune(got.Title); len(runes) != 81 || !strings.HasSuffix(got.Title, "…") {
		t.Errorf("title should be 80 runes + ellipsis, got %d runes (%q)", len([]rune(got.Title)), got.Title)
	}
}

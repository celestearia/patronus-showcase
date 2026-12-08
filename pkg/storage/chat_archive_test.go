package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newArchiveStore(t *testing.T) *SQLiteChatSessionStore {
	t.Helper()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "archive.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// Compress moves messages to cold storage (hot rows gone, session marked); Rehydrate restores them faithfully
// (same content + order) and clears the compressed flag while LEAVING the banner set.
func TestColdStorage_CompressRehydrateRoundTrip(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	session, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	appendMsg(t, store, session.ID, "user", "How do I change the clock on a Ginkgo?")
	appendMsg(t, store, session.ID, "assistant", "Enable NTP in Settings.")
	appendMsg(t, store, session.ID, "user", "and on a Vine?")

	if err := store.CompressSession(ctx, session.ID); err != nil {
		t.Fatalf("compress: %v", err)
	}
	// Hot rows gone; session marked compressed + banner-worthy.
	if turns, _ := store.ListRecentMessages(ctx, session.ID, 12); len(turns) != 0 {
		t.Fatalf("hot messages must be deleted after compress, got %d", len(turns))
	}
	got, _ := store.GetChatSession(ctx, session.ID)
	if !got.Compressed || !got.RestoreNotice {
		t.Fatalf("compressed session should be Compressed=1 RestoreNotice=1, got %+v", got)
	}
	if got.MessageCount != 3 {
		t.Errorf("message_count should survive compression, got %d", got.MessageCount)
	}

	restored, err := store.RehydrateSession(ctx, session.ID)
	if err != nil || !restored {
		t.Fatalf("rehydrate: restored=%v err=%v", restored, err)
	}
	turns, _ := store.ListRecentMessages(ctx, session.ID, 12)
	if len(turns) != 3 || turns[0].Content != "How do I change the clock on a Ginkgo?" || turns[2].Content != "and on a Vine?" {
		t.Fatalf("rehydrated turns wrong (fidelity/order): %+v", turns)
	}
	after, _ := store.GetChatSession(ctx, session.ID)
	if after.Compressed {
		t.Error("rehydrate must clear Compressed")
	}
	if !after.RestoreNotice {
		t.Error("rehydrate must LEAVE the banner set (persists until dismissed)")
	}
}

// Rehydrating a session that was never compressed is a harmless no-op.
func TestColdStorage_RehydrateNonCompressedIsNoop(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	session, _ := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	appendMsg(t, store, session.ID, "user", "hi")
	restored, err := store.RehydrateSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("rehydrate: %v", err)
	}
	if restored {
		t.Error("a non-compressed session must report restored=false")
	}
	if turns, _ := store.ListRecentMessages(ctx, session.ID, 12); len(turns) != 1 {
		t.Errorf("no-op rehydrate must not disturb hot messages, got %d", len(turns))
	}
}

// Compressing a session with no messages is a no-op (nothing archived, stays hot/uncompressed).
func TestColdStorage_CompressEmptyIsNoop(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	session, _ := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	if err := store.CompressSession(ctx, session.ID); err != nil {
		t.Fatalf("compress empty: %v", err)
	}
	got, _ := store.GetChatSession(ctx, session.ID)
	if got.Compressed {
		t.Error("an empty session must not be marked compressed")
	}
}

// The sweep compresses an ACTIVE chat only past the 30-day cutoff and an ARCHIVED chat only past the 7-day
// cutoff — both sides of each threshold.
func TestColdStorage_SweepHonoursBothCutoffs(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()

	mk := func(archived bool, ageDays int) string {
		s, err := store.CreateChatSession(ctx, seedUser(t, store, "u"))
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		appendMsg(t, store, s.ID, "user", "q")
		// Back-date updated_at (AppendMessage stamps it to now) to simulate an idle session.
		stamp := formatSQLiteTime(time.Now().UTC().Add(-time.Duration(ageDays) * 24 * time.Hour))
		archFlag := 0
		if archived {
			archFlag = 1
		}
		if _, err := store.db.ExecContext(ctx, `UPDATE chat_sessions SET updated_at = ?, archived = ? WHERE session_id = ?`, stamp, archFlag, s.ID); err != nil {
			t.Fatalf("backdate: %v", err)
		}
		return s.ID
	}

	activeOld := mk(false, 31) // active, older than 30d  -> compress
	activeNew := mk(false, 20) // active, within 30d       -> keep
	archOld := mk(true, 8)     // archived, older than 7d  -> compress
	archNew := mk(true, 5)     // archived, within 7d      -> keep

	activeCutoff := time.Now().UTC().Add(-30 * 24 * time.Hour)
	archivedCutoff := time.Now().UTC().Add(-7 * 24 * time.Hour)
	n, err := store.SweepForCompression(ctx, activeCutoff, archivedCutoff)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 2 {
		t.Fatalf("sweep should compress exactly 2 (activeOld + archOld), got %d", n)
	}
	compressed := func(id string) bool { s, _ := store.GetChatSession(ctx, id); return s.Compressed }
	if !compressed(activeOld) || !compressed(archOld) {
		t.Error("aged active + aged archived chats must be compressed")
	}
	if compressed(activeNew) || compressed(archNew) {
		t.Error("chats within their window must NOT be compressed")
	}
}

// DismissRestoreNotice clears the banner and only the banner.
func TestColdStorage_DismissRestoreNotice(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	session, _ := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	appendMsg(t, store, session.ID, "user", "q")
	if err := store.CompressSession(ctx, session.ID); err != nil {
		t.Fatalf("compress: %v", err)
	}
	if err := store.DismissRestoreNotice(ctx, session.ID); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	got, _ := store.GetChatSession(ctx, session.ID)
	if got.RestoreNotice {
		t.Error("dismiss must clear RestoreNotice")
	}
	if !got.Compressed {
		t.Error("dismiss must NOT change the compressed state")
	}
}

// A large answer survives the gzip round-trip byte-for-byte (unicode included).
func TestColdStorage_RoundTripFidelityLargeUnicode(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	session, _ := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	big := strings.Repeat("naïve café — 步骤 42 ✓\n", 400) // multi-byte + newlines, several KB
	appendMsg(t, store, session.ID, "user", "q")
	appendMsg(t, store, session.ID, "assistant", big)
	if err := store.CompressSession(ctx, session.ID); err != nil {
		t.Fatalf("compress: %v", err)
	}
	if _, err := store.RehydrateSession(ctx, session.ID); err != nil {
		t.Fatalf("rehydrate: %v", err)
	}
	turns, _ := store.ListRecentMessages(ctx, session.ID, 12)
	if len(turns) != 2 || turns[1].Content != big {
		t.Errorf("large unicode content must round-trip byte-for-byte (len got=%d want=%d)", len(turns[1].Content), len(big))
	}
}

// ListChatSessions returns a user's sessions newest-first and only that user's (ownership scoping).
func TestSessionBrowser_ListScopedNewestFirst(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	a1, _ := store.CreateChatSession(ctx, seedUser(t, store, "alice"))
	appendMsg(t, store, a1.ID, "user", "alice one")
	a2, _ := store.CreateChatSession(ctx, seedUser(t, store, "alice"))
	appendMsg(t, store, a2.ID, "user", "alice two") // newer (later updated_at)
	b1, _ := store.CreateChatSession(ctx, seedUser(t, store, "bob"))
	appendMsg(t, store, b1.ID, "user", "bob one")

	list, err := store.ListChatSessions(ctx, seedUser(t, store, "alice"), 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("alice should see 2 sessions, got %d", len(list))
	}
	if list[0].ID != a2.ID {
		t.Errorf("newest session must be first: got %s want %s", list[0].ID, a2.ID)
	}
	for _, s := range list {
		if s.UserID != seedUser(t, store, "alice") {
			t.Errorf("list leaked a foreign session: %+v", s)
		}
	}
}

// ReadSessionMessages returns hot turns, and after compression reads them from the archive WITHOUT
// rehydrating (viewing must not un-archive).
func TestSessionBrowser_ReadMessagesHotThenColdWithoutRehydrate(t *testing.T) {
	t.Parallel()
	store := newArchiveStore(t)
	ctx := context.Background()
	session, _ := store.CreateChatSession(ctx, seedUser(t, store, "u"))
	appendMsg(t, store, session.ID, "user", "How do I change the clock on a Ginkgo?")
	appendMsg(t, store, session.ID, "assistant", "Enable NTP in Settings.")

	hot, err := store.ReadSessionMessages(ctx, session.ID)
	if err != nil || len(hot) != 2 || hot[0].Content != "How do I change the clock on a Ginkgo?" {
		t.Fatalf("hot read wrong: %+v err=%v", hot, err)
	}

	if err := store.CompressSession(ctx, session.ID); err != nil {
		t.Fatalf("compress: %v", err)
	}
	cold, err := store.ReadSessionMessages(ctx, session.ID)
	if err != nil {
		t.Fatalf("cold read: %v", err)
	}
	if len(cold) != 2 || cold[1].Content != "Enable NTP in Settings." {
		t.Fatalf("cold read must return the archived turns, got %+v", cold)
	}
	// Viewing must NOT rehydrate: the session stays compressed, hot table stays empty.
	got, _ := store.GetChatSession(ctx, session.ID)
	if !got.Compressed {
		t.Error("reading a compressed session for display must NOT un-archive it")
	}
	if turns, _ := store.ListRecentMessages(ctx, session.ID, 12); len(turns) != 0 {
		t.Errorf("display read must not restore hot rows, got %d", len(turns))
	}
}

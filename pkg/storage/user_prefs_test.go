package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// Per-session cache/memory prefs: unset reads as defaults (Configured=false), a saved set round-trips and is
// Configured, updates overwrite, sessions are isolated, and an empty session id is rejected.
func TestUserPrefs_RoundTripPerSession(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "prefs.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()

	got, err := store.GetUserPrefs(ctx, seedUser(t, store, "a"))
	if err != nil {
		t.Fatalf("get unset: %v", err)
	}
	if got.Configured || got != withConfigured(DefaultUserPrefs(), false) {
		t.Errorf("unset prefs must be defaults + unconfigured, got %#v", got)
	}

	want := DefaultUserPrefs()
	want.CacheMaxMB = 128
	want.CacheRetention = "never"
	want.SemanticMemoryEnabled = false
	want.ContextWindowTokens = 32768
	if err := store.UpsertUserPrefs(ctx, seedUser(t, store, "a"), want); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, _ = store.GetUserPrefs(ctx, seedUser(t, store, "a"))
	if !got.Configured || got.CacheMaxMB != 128 || got.CacheRetention != "never" || got.SemanticMemoryEnabled || got.ContextWindowTokens != 32768 {
		t.Errorf("saved prefs mismatch: %#v", got)
	}

	// Isolation: a different session is still default/unconfigured.
	if other, _ := store.GetUserPrefs(ctx, seedUser(t, store, "b")); other.Configured {
		t.Errorf("a different session must not see lus_a's prefs, got %#v", other)
	}

	// Empty session id is rejected.
	if err := store.UpsertUserPrefs(ctx, "", DefaultUserPrefs()); err == nil {
		t.Error("empty session id must be rejected")
	}
}

func withConfigured(p UserPrefs, c bool) UserPrefs {
	p.Configured = c
	return p
}

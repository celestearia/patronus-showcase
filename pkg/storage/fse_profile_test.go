package storage

import (
	"context"
	"path/filepath"
	"testing"

	"patronus/pkg/authz"
)

// The profile is now TWO SOURCES joined: identity from the account, job title and location from the
// engineer's own row. The identity half is read-only here, which is the whole point of v12 — a person
// used to have two names and two email addresses with nothing reconciling them, and the one that signed
// customer mail was the copy nobody had filled in.
func TestFSEProfile_IdentityComesFromTheAccount(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "profile.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()

	user, err := store.CreateUser(ctx, CreateUserInput{
		Email: "aria@example.test", Username: "aceleste", DisplayName: "Aria Celeste",
		RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	// NEVER-SAVED PROFILE still carries the identity. This is the reported gap: the sheet showed blank
	// Name/Email boxes asking for details the gateway already held, and an email draft signed with a
	// placeholder for an account whose name was right there.
	got, err := store.GetFSEProfile(ctx, user.ID)
	if err != nil {
		t.Fatalf("get unset: %v", err)
	}
	if got.DisplayName != "Aria Celeste" || got.Username != "aceleste" || got.Email != "aria@example.test" {
		t.Errorf("an unsaved profile lost the account identity: %#v", got)
	}
	if got.Configured {
		t.Error("Configured must stay false until the engineer saves — it drives the onboarding prompt")
	}
	if got.JobTitle != "" || got.Location != "" {
		t.Errorf("an unsaved profile must have no job title or location: %#v", got)
	}

	// Saving writes ONLY the engineer's own fields, and configures the profile.
	if err := store.UpsertFSEProfile(ctx, user.ID, FSEProfile{JobTitle: "Field Service Engineer", Location: "EMEA / POD-1"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, _ = store.GetFSEProfile(ctx, user.ID)
	if !got.Configured || got.JobTitle != "Field Service Engineer" || got.Location != "EMEA / POD-1" {
		t.Errorf("saved profile mismatch: %#v", got)
	}
	if got.DisplayName != "Aria Celeste" || got.Email != "aria@example.test" {
		t.Errorf("saving the profile disturbed the account identity: %#v", got)
	}

	// A name or address passed in is IGNORED, not written: there is no path by which somebody believes
	// they renamed themselves through this route.
	if err := store.UpsertFSEProfile(ctx, user.ID, FSEProfile{
		DisplayName: "Someone Else", Username: "impostor", Email: "elsewhere@example.test",
		JobTitle: "Senior FSE", Location: "APAC",
	}); err != nil {
		t.Fatalf("upsert with identity fields: %v", err)
	}
	got, _ = store.GetFSEProfile(ctx, user.ID)
	if got.DisplayName != "Aria Celeste" || got.Username != "aceleste" || got.Email != "aria@example.test" {
		t.Errorf("the profile route overwrote the account identity: %#v", got)
	}
	if got.JobTitle != "Senior FSE" || got.Location != "APAC" {
		t.Errorf("the engineer's own fields did not update: %#v", got)
	}

	// Renaming the ACCOUNT moves the profile with it — one name everywhere, which is the property the
	// duplicate columns made impossible.
	if _, err := store.UpdateUser(ctx, user.ID, UpdateUserInput{
		DisplayName: "A. Celeste", Username: "aceleste", RoleName: authz.RoleUser, Status: UserStatusActive,
	}, authz.RoleAdmin); err != nil {
		t.Fatalf("rename account: %v", err)
	}
	if got, _ = store.GetFSEProfile(ctx, user.ID); got.DisplayName != "A. Celeste" {
		t.Errorf("an account rename did not reach the profile: %#v", got)
	}

	// Profiles are per-account.
	other := seedUser(t, store, "bob")
	if o, _ := store.GetFSEProfile(ctx, other); o.Configured || o.JobTitle != "" {
		t.Errorf("another account saw this profile: %#v", o)
	}

	// Degenerate ids: an unknown user is "not set up" rather than an error; an empty id is rejected.
	if o, err := store.GetFSEProfile(ctx, "usr_doesnotexist"); err != nil || o.Configured || o.DisplayName != "" {
		t.Errorf("unknown user: got %#v err=%v, want a zero profile and no error", o, err)
	}
	if err := store.UpsertFSEProfile(ctx, "", FSEProfile{JobTitle: "X"}); err == nil {
		t.Error("an empty user id must be rejected")
	}
}

// v12 merges territory + service_pod_id into one location and keeps BOTH halves when a row had both —
// a migration that silently dropped the region would lose data nobody could get back.
func TestMigrationV12MergesTerritoryAndPodIntoLocation(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "migrate.sqlite3")
	store, err := OpenSQLiteChatSessionStore(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ctx := context.Background()
	user := seedUser(t, store, "legacy")

	// Rebuild the PRE-v12 table and write a legacy row into it, then replay the migration.
	for _, stmt := range []string{
		`DROP TABLE fse_profiles`,
		`CREATE TABLE fse_profiles (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			display_name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '', territory TEXT NOT NULL DEFAULT '',
			service_pod_id TEXT NOT NULL DEFAULT '', configured INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL)`,
		`DELETE FROM schema_migrations WHERE version = 12`,
	} {
		if _, err := store.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("rebuild legacy table: %v", err)
		}
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO fse_profiles (user_id, display_name, email, role, territory, service_pod_id, configured, updated_at)
		VALUES (?, 'Stale Name', 'stale@example.test', 'Field Service Engineer', 'EMEA', 'POD-1', 1, '2026-01-01T00:00:00Z')
	`, user); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if err := store.migrateV12ProfileIdentityFromAccount(ctx); err != nil {
		t.Fatalf("replay v12: %v", err)
	}

	got, err := store.GetFSEProfile(ctx, user)
	if err != nil {
		t.Fatalf("get after migration: %v", err)
	}
	if got.Location != "EMEA / POD-1" {
		t.Errorf("location = %q, want both halves carried across", got.Location)
	}
	if got.JobTitle != "Field Service Engineer" {
		t.Errorf("job title = %q, want the old role column", got.JobTitle)
	}
	if !got.Configured {
		t.Error("a configured legacy row must stay configured")
	}
	// The stale duplicate identity is GONE: the account's is what comes back.
	if got.DisplayName == "Stale Name" || got.Email == "stale@example.test" {
		t.Errorf("the migration kept the duplicate identity: %#v", got)
	}
	_ = store.Close()
}

// Each half of the merge on its own, plus the empty case — the CASE expression has four branches and
// three of them were unexercised by the both-set test above.
func TestMigrationV12MergeHandlesEachFieldAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ territory, pod, want string }{
		"pod only":       {"", "POD-7", "POD-7"},
		"territory only": {"APAC", "", "APAC"},
		"neither":        {"", "", ""},
		"both":           {"EMEA", "POD-1", "EMEA / POD-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "m.sqlite3"))
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			defer store.Close()
			ctx := context.Background()
			user := seedUser(t, store, "legacy")
			for _, stmt := range []string{
				`DROP TABLE fse_profiles`,
				`CREATE TABLE fse_profiles (
					user_id TEXT PRIMARY KEY, display_name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '',
					role TEXT NOT NULL DEFAULT '', territory TEXT NOT NULL DEFAULT '',
					service_pod_id TEXT NOT NULL DEFAULT '', configured INTEGER NOT NULL DEFAULT 0,
					updated_at TEXT NOT NULL)`,
				`DELETE FROM schema_migrations WHERE version = 12`,
			} {
				if _, err := store.db.ExecContext(ctx, stmt); err != nil {
					t.Fatalf("rebuild: %v", err)
				}
			}
			if _, err := store.db.ExecContext(ctx,
				`INSERT INTO fse_profiles (user_id, territory, service_pod_id, configured, updated_at)
				 VALUES (?, ?, ?, 1, '2026-01-01T00:00:00Z')`, user, tc.territory, tc.pod); err != nil {
				t.Fatalf("seed: %v", err)
			}
			if err := store.migrateV12ProfileIdentityFromAccount(ctx); err != nil {
				t.Fatalf("replay v12: %v", err)
			}
			got, _ := store.GetFSEProfile(ctx, user)
			if got.Location != tc.want {
				t.Errorf("location = %q, want %q", got.Location, tc.want)
			}
		})
	}
}

// The guard: replaying the migration on an already-migrated database must be a no-op, not an error.
// Every migration above it is written this way and the gateway runs them all on every boot.
func TestMigrationV12IsIdempotent(t *testing.T) {
	t.Parallel()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "idem.sqlite3"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	user := seedUser(t, store, "alice")
	if err := store.UpsertFSEProfile(ctx, user, FSEProfile{JobTitle: "FSE", Location: "EMEA"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := store.migrateV12ProfileIdentityFromAccount(ctx); err != nil {
			t.Fatalf("replay %d: %v", i, err)
		}
	}
	if got, _ := store.GetFSEProfile(ctx, user); got.JobTitle != "FSE" || got.Location != "EMEA" {
		t.Errorf("a replay disturbed a migrated profile: %#v", got)
	}
}

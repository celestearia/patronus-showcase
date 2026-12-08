// Instance-settings storage: round-trip, bounds, and the migration that creates the table.
//
// CRITICALITY LEVEL: HIGH - a setting silently mis-stored becomes a setting silently mis-applied.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestMigrationV3_CreatesTheInstanceSettingsTable is the REGRESSION TEST for a real bug: the v2
// migration's `return tx.Commit()` was left in place above the call to migrateV3ControlPlane, so v3 never
// ran and the table was never created. Every test passed, because nothing read the table yet — go vet's
// unreachable-code check was the only thing that noticed. This asserts the table's existence directly.
func TestMigrationV3_CreatesTheInstanceSettingsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.sqlite3")
	store := openStoreAt(t, path)
	defer store.Close()

	db, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tables int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='instance_settings'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 1 {
		t.Fatal("instance_settings is missing — migration v3 did not run")
	}
	var applied int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 3`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Errorf("schema_migrations records %d rows for version 3, want 1", applied)
	}
}

// TestMigrationV3_UpgradesAPreExistingDatabase covers the path a fresh-database test cannot: a store
// created before v3 existed must gain the table on the next open.
func TestMigrationV3_UpgradesAPreExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Forge a pre-v3 database: drop the table and its migration marker.
	execOnStoreFile(t, path, `DROP TABLE instance_settings`)
	execOnStoreFile(t, path, `DELETE FROM schema_migrations WHERE version = 3`)

	reopened := openStoreAt(t, path)
	defer reopened.Close()
	if err := reopened.SetInstanceSetting(context.Background(), "retrieval.hier_text_k", "6"); err != nil {
		t.Fatalf("the table was not recreated on upgrade: %v", err)
	}
}

func TestInstanceSettings_RoundTripAndReset(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	all, err := store.InstanceSettings(ctx)
	if err != nil || len(all) != 0 {
		t.Fatalf("a fresh store should read as an EMPTY map, not an error: %v / %v", all, err)
	}

	if err := store.SetInstanceSetting(ctx, "retrieval.hier_text_k", "6"); err != nil {
		t.Fatalf("set: %v", err)
	}
	// Upsert, not insert: a second write replaces rather than duplicating or failing on the primary key.
	if err := store.SetInstanceSetting(ctx, "retrieval.hier_text_k", "7"); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	value, found, err := store.InstanceSetting(ctx, "retrieval.hier_text_k")
	if err != nil || !found || value != "7" {
		t.Fatalf("got (%q, %v, %v), want (\"7\", true, nil)", value, found, err)
	}
	if all, _ = store.InstanceSettings(ctx); len(all) != 1 {
		t.Errorf("the overwrite duplicated a row: %v", all)
	}

	// Reset means DELETE, so the resolver falls back to env/default rather than to a pinned copy of
	// whatever the default happened to be when it was written.
	existed, err := store.DeleteInstanceSetting(ctx, "retrieval.hier_text_k")
	if err != nil || !existed {
		t.Fatalf("delete of a present key: (%v, %v), want (true, nil)", existed, err)
	}
	existed, err = store.DeleteInstanceSetting(ctx, "retrieval.hier_text_k")
	if err != nil || existed {
		t.Errorf("delete of an absent key: (%v, %v), want (false, nil) so a no-op is not audited as a reset",
			existed, err)
	}
	if _, found, _ = store.InstanceSetting(ctx, "retrieval.hier_text_k"); found {
		t.Error("the key survived its own deletion")
	}
}

func TestInstanceSettings_RejectsDegenerateInput(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	for _, key := range []string{"", "   ", "\t\n", strings.Repeat("k", maxInstanceSettingKeyLen+1)} {
		if err := store.SetInstanceSetting(ctx, key, "x"); !errors.Is(err, ErrInstanceSettingKey) {
			t.Errorf("key %q: got %v, want ErrInstanceSettingKey", key, err)
		}
	}
	if err := store.SetInstanceSetting(ctx, "k", strings.Repeat("v", maxInstanceSettingValueLen+1)); !errors.Is(err, ErrInstanceSettingValue) {
		t.Errorf("over-long value: got %v, want ErrInstanceSettingValue", err)
	}
	// Both sides of the length boundary, not just the failing one.
	if err := store.SetInstanceSetting(ctx, strings.Repeat("k", maxInstanceSettingKeyLen), "x"); err != nil {
		t.Errorf("a key at exactly the limit must be accepted: %v", err)
	}
	if err := store.SetInstanceSetting(ctx, "at.limit", strings.Repeat("v", maxInstanceSettingValueLen)); err != nil {
		t.Errorf("a value at exactly the limit must be accepted: %v", err)
	}
	if _, err := store.DeleteInstanceSetting(ctx, "  "); !errors.Is(err, ErrInstanceSettingKey) {
		t.Errorf("delete with a blank key: got %v, want ErrInstanceSettingKey", err)
	}
}

// TestInstanceSettings_StoresTheValueVerbatim pins that storage does not "helpfully" clean a value.
// Trimming here would silently alter what the operator wrote, and pkg/config's validator is the thing
// entitled to reject it — a value that arrives pre-mangled cannot be reported accurately.
func TestInstanceSettings_StoresTheValueVerbatim(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	for _, value := range []string{"  6  ", "", "a value with spaces", "unicode: café ☕", "6\n"} {
		if err := store.SetInstanceSetting(ctx, "verbatim.key", value); err != nil {
			t.Fatalf("set %q: %v", value, err)
		}
		got, found, err := store.InstanceSetting(ctx, "verbatim.key")
		if err != nil || !found || got != value {
			t.Errorf("stored %q, read back %q (found=%v err=%v)", value, got, found, err)
		}
	}
}

// TestInstanceSettings_ConcurrentWrites hammers the upsert under the race detector: two admins saving at
// once must leave one coherent row, not a corrupted or duplicated one.
func TestInstanceSettings_ConcurrentWrites(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	var wait sync.WaitGroup
	for i := 0; i < 16; i++ {
		wait.Add(1)
		go func(n int) {
			defer wait.Done()
			if err := store.SetInstanceSetting(ctx, "retrieval.hier_text_k", string(rune('0'+n%10))); err != nil {
				t.Errorf("concurrent set: %v", err)
			}
			if _, err := store.InstanceSettings(ctx); err != nil {
				t.Errorf("concurrent read: %v", err)
			}
		}(i)
	}
	wait.Wait()
	all, err := store.InstanceSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Errorf("concurrent writes produced %d rows, want 1: %v", len(all), all)
	}
}

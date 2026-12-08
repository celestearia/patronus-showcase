// Regression tests for built-in role UPGRADES across a schema/catalog change.
//
// BUSINESS PURPOSE: ensureDefaultRoles used to be INSERT OR IGNORE, so a database created before a
// permission existed never gained it. Adding a permission to the catalog would then 403 the real operator
// out of every route guarded by it — silently, on their own machine, with a correct-looking roles table.
// These tests exercise the UPGRADE path specifically, which a fresh-database test can never reach.
// CRITICALITY LEVEL: CRITICAL - a lockout from the Admin surface, on an existing deployment.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"patronus/pkg/authz"
)

// openStoreAt opens a store at an explicit path so a test can close, tamper, and REOPEN the same file.
// openTestStore cannot: it mints a fresh t.TempDir() per call.
func openStoreAt(t *testing.T, path string) *SQLiteChatSessionStore {
	t.Helper()
	store, err := OpenSQLiteChatSessionStore(path)
	if err != nil {
		t.Fatalf("open store at %s: %v", path, err)
	}
	return store
}

// execOnStoreFile runs raw SQL against a CLOSED store file, to forge the state an older build left behind.
func execOnStoreFile(t *testing.T, path, statement string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(context.Background(), statement, args...); err != nil {
		t.Fatalf("exec %q: %v", statement, err)
	}
}

func permissionsOf(t *testing.T, path, name string) []authz.Permission {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var encoded string
	if err := db.QueryRow(`SELECT permissions FROM roles WHERE name = ?`, name).Scan(&encoded); err != nil {
		t.Fatalf("read permissions for %q: %v", name, err)
	}
	var perms []authz.Permission
	if err := json.Unmarshal([]byte(encoded), &perms); err != nil {
		t.Fatalf("decode permissions for %q: %v", name, err)
	}
	return perms
}

// legacyAdminPermissions is the catalog as it stood BEFORE the control-plane permissions were added,
// written out literally rather than derived from authz.AllPermissions — deriving it would make the test
// re-pass automatically on the next catalog change, which is exactly the bug it guards.
var legacyAdminPermissions = []authz.Permission{
	"admin.access", "cleaner.run", "roles.manage", "settings.manage", "chat.use", "entity.disclose",
}

// TestEnsureDefaultRoles_UpgradesAnExistingBuiltinToNewPermissions is THE regression test for the
// INSERT OR IGNORE bug: an existing operator database must gain permissions added since it was created.
func TestEnsureDefaultRoles_UpgradesAnExistingBuiltinToNewPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Forge the row an older build left: the pre-control-plane catalog.
	legacy, err := json.Marshal(legacyAdminPermissions)
	if err != nil {
		t.Fatal(err)
	}
	execOnStoreFile(t, path, `UPDATE roles SET permissions = ? WHERE name = ?`, string(legacy), authz.RoleAdmin)
	if got := permissionsOf(t, path, authz.RoleAdmin); len(got) != len(legacyAdminPermissions) {
		t.Fatalf("fixture setup failed: Admin holds %v", got)
	}

	reopened := openStoreAt(t, path)
	defer reopened.Close()
	admin, err := reopened.GetRole(context.Background(), authz.RoleAdmin)
	if err != nil {
		t.Fatalf("get Admin: %v", err)
	}
	for _, perm := range authz.AllPermissions {
		if !admin.Has(perm) {
			t.Errorf("after reopen, Admin is missing %q — an existing deployment would 403 on every route "+
				"guarded by it", perm)
		}
	}
	// Named explicitly: these are the two this change added, and the ones a stale row would lack.
	for _, perm := range []authz.Permission{authz.PermCorpusManage, authz.PermSettingsInstance} {
		if !admin.Has(perm) {
			t.Errorf("Admin did not gain the new permission %q on reopen", perm)
		}
	}
	if !admin.Builtin {
		t.Error("Admin must still be marked builtin after the upgrade")
	}
}

// TestEnsureDefaultRoles_DoesNotTouchCustomRoles is the other half: re-asserting built-ins must never
// reach a role an operator authored.
func TestEnsureDefaultRoles_DoesNotTouchCustomRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.sqlite3")
	store := openStoreAt(t, path)
	ctx := context.Background()
	if _, err := store.CreateRole(ctx, "Field Tech", []authz.Permission{authz.PermChatUse}); err != nil {
		t.Fatalf("create custom role: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	before := permissionsOf(t, path, "Field Tech")

	reopened := openStoreAt(t, path)
	defer reopened.Close()
	after := permissionsOf(t, path, "Field Tech")
	if !slices.Equal(before, after) {
		t.Errorf("a custom role changed across reopen: %v -> %v", before, after)
	}
	role, err := reopened.GetRole(ctx, "Field Tech")
	if err != nil {
		t.Fatalf("get custom role: %v", err)
	}
	if role.Builtin {
		t.Error("a custom role must not be promoted to builtin")
	}
	if role.Has(authz.PermAdminAccess) {
		t.Error("a custom role must not inherit the built-in Admin permissions")
	}
}

// TestEnsureDefaultRoles_RepairsAReservedNameMarkedNonBuiltin covers the corrupt-data case the upsert
// deliberately heals. Only a hand-edited database can reach it (CreateRole rejects reserved names), but
// obeying such a row would mean a de-privileged Admin that the API then refuses to let anyone fix.
func TestEnsureDefaultRoles_RepairsAReservedNameMarkedNonBuiltin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	execOnStoreFile(t, path, `UPDATE roles SET permissions = '[]', builtin = 0 WHERE name = ?`, authz.RoleAdmin)

	reopened := openStoreAt(t, path)
	defer reopened.Close()
	admin, err := reopened.GetRole(context.Background(), authz.RoleAdmin)
	if err != nil {
		t.Fatalf("get Admin: %v", err)
	}
	if !admin.Builtin {
		t.Error("a reserved name must be re-asserted as builtin, or nobody can repair it through the API")
	}
	if !admin.Has(authz.PermAdminAccess) {
		t.Error("a de-privileged Admin must be restored to the catalog this build defines")
	}
}

// TestEnsureDefaultRoles_SurvivesRepeatedRestarts is the realistic version of "is the upsert safe to run
// over and over": the upsert now writes on EVERY open, so a long-lived deployment runs it hundreds of
// times. Restarts are sequential — one gateway owns the store, and the pool is capped at one connection
// (SetMaxOpenConns(1)) — so this cycles opens rather than racing them.
//
// NOTE, measured: eight SIMULTANEOUS opens of one file fail with SQLITE_BUSY, and they do so identically
// with the previous INSERT OR IGNORE, because no busy_timeout pragma is configured. That is a pre-existing
// cross-process robustness gap (it would bite a restart whose old process has not fully exited), NOT
// something this change introduced, and not something a test should assert as working.
func TestEnsureDefaultRoles_SurvivesRepeatedRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restarts.sqlite3")
	ctx := context.Background()

	// Start from a legacy row, so the first restart must UPGRADE and the rest must be no-ops.
	seed := openStoreAt(t, path)
	if _, err := seed.CreateRole(ctx, "Field Tech", []authz.Permission{authz.PermChatUse}); err != nil {
		t.Fatalf("create custom role: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(legacyAdminPermissions)
	if err != nil {
		t.Fatal(err)
	}
	execOnStoreFile(t, path, `UPDATE roles SET permissions = ? WHERE name = ?`, string(legacy), authz.RoleAdmin)

	for cycle := 0; cycle < 12; cycle++ {
		store := openStoreAt(t, path)
		roles, err := store.ListRoles(ctx)
		if err != nil {
			t.Fatalf("cycle %d: list: %v", cycle, err)
		}
		if len(roles) != len(authz.DefaultRoles())+1 { // builtins + the one custom role
			t.Fatalf("cycle %d: %d roles, want %d — the upsert duplicated or dropped a row",
				cycle, len(roles), len(authz.DefaultRoles())+1)
		}
		admin, err := store.GetRole(ctx, authz.RoleAdmin)
		if err != nil {
			t.Fatalf("cycle %d: get Admin: %v", cycle, err)
		}
		if len(admin.Permissions) != len(authz.AllPermissions) {
			t.Fatalf("cycle %d: Admin holds %d permissions, want %d", cycle, len(admin.Permissions), len(authz.AllPermissions))
		}
		custom, err := store.GetRole(ctx, "Field Tech")
		if err != nil {
			t.Fatalf("cycle %d: get custom role: %v", cycle, err)
		}
		if len(custom.Permissions) != 1 || !custom.Has(authz.PermChatUse) {
			t.Fatalf("cycle %d: the custom role drifted: %+v", cycle, custom)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("cycle %d: close: %v", cycle, err)
		}
	}
}

// TestEnsureDefaultRoles_ConcurrentReadsAfterUpgrade hammers the upgraded table from many goroutines
// through ONE store under the race detector — the concurrency shape the gateway actually has, where
// seeding completed before the store was handed to any handler.
func TestEnsureDefaultRoles_ConcurrentReadsAfterUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reads.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(legacyAdminPermissions)
	if err != nil {
		t.Fatal(err)
	}
	execOnStoreFile(t, path, `UPDATE roles SET permissions = ? WHERE name = ?`, string(legacy), authz.RoleAdmin)

	reopened := openStoreAt(t, path)
	defer reopened.Close()

	var wait sync.WaitGroup
	for i := 0; i < 16; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			admin, err := reopened.GetRole(context.Background(), authz.RoleAdmin)
			if err != nil {
				t.Errorf("concurrent GetRole: %v", err)
				return
			}
			// The upgraded permission must be visible to every reader, not just the first.
			if !admin.Has(authz.PermCorpusManage) {
				t.Errorf("a concurrent reader saw a stale Admin: %v", admin.Permissions)
			}
		}()
	}
	wait.Wait()
}

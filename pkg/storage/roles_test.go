package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"patronus/pkg/authz"
)

func openTestStore(t *testing.T) *SQLiteChatSessionStore {
	t.Helper()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "roles-test.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestRoles_SeededOnOpen(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	roles, err := store.ListRoles(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(roles) != 2 {
		t.Fatalf("expected 2 seeded roles, got %d", len(roles))
	}
	// Built-ins come first.
	if roles[0].Name != authz.RoleAdmin || !roles[0].Builtin {
		t.Errorf("expected Admin first and builtin, got %+v", roles[0])
	}
	admin, err := store.GetRole(ctx, authz.RoleAdmin)
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if !admin.Has(authz.PermRolesManage) {
		t.Error("seeded Admin should have roles.manage")
	}
}

func TestRoles_SeedIsIdempotent(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	// Re-seeding must not duplicate or error.
	if err := store.ensureDefaultRoles(ctx); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	roles, _ := store.ListRoles(ctx)
	if len(roles) != 2 {
		t.Fatalf("re-seed changed role count to %d", len(roles))
	}
}

func TestRoles_CreateGetUpdateDelete(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	created, err := store.CreateRole(ctx, "Field Ops", []authz.Permission{authz.PermChatUse, authz.PermEntityDisclose})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Builtin {
		t.Error("custom role must not be builtin")
	}

	got, err := store.GetRole(ctx, "Field Ops")
	if err != nil || !got.Has(authz.PermChatUse) {
		t.Fatalf("get after create: %v %+v", err, got)
	}

	updated, err := store.UpdateRolePermissions(ctx, "Field Ops", []authz.Permission{authz.PermChatUse})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Has(authz.PermEntityDisclose) {
		t.Error("update should have removed entity.disclose")
	}

	if err := store.DeleteRole(ctx, "Field Ops"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.GetRole(ctx, "Field Ops"); !errors.Is(err, ErrRoleNotFound) {
		t.Errorf("expected ErrRoleNotFound after delete, got %v", err)
	}
}

func TestRoles_DuplicateRejected(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.CreateRole(ctx, "Dupe", nil); err != nil {
		t.Fatalf("first create: %v", err)
	}
	if _, err := store.CreateRole(ctx, "Dupe", nil); !errors.Is(err, ErrRoleExists) {
		t.Errorf("expected ErrRoleExists, got %v", err)
	}
}

func TestRoles_BuiltinsAreImmutable(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Cannot delete a built-in (would risk lockout).
	if err := store.DeleteRole(ctx, authz.RoleAdmin); !errors.Is(err, ErrBuiltinRoleImmutable) {
		t.Errorf("delete Admin: expected immutable, got %v", err)
	}
	// Cannot de-privilege a built-in.
	if _, err := store.UpdateRolePermissions(ctx, authz.RoleUser, nil); !errors.Is(err, ErrBuiltinRoleImmutable) {
		t.Errorf("update User: expected immutable, got %v", err)
	}
	// Cannot create a role that shadows a built-in name.
	if _, err := store.CreateRole(ctx, "Admin", nil); !errors.Is(err, ErrBuiltinRoleImmutable) {
		t.Errorf("create Admin: expected immutable, got %v", err)
	}
}

func TestRoles_UpdateMissingRole(t *testing.T) {
	store := openTestStore(t)
	if _, err := store.UpdateRolePermissions(context.Background(), "Ghost", nil); !errors.Is(err, ErrRoleNotFound) {
		t.Errorf("expected ErrRoleNotFound, got %v", err)
	}
}

// Hammer create/list/delete from many goroutines under -race (single-writer DB).
func TestRoles_ConcurrentAccess(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			name := "role-" + string(rune('A'+n))
			_, _ = store.CreateRole(ctx, name, []authz.Permission{authz.PermChatUse})
			_, _ = store.ListRoles(ctx)
			_ = store.DeleteRole(ctx, name)
		}(i)
	}
	wg.Wait()
}

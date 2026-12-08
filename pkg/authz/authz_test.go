package authz

import (
	"errors"
	"testing"
)

func TestDefaultRoles(t *testing.T) {
	roles := DefaultRoles()
	if len(roles) != 2 {
		t.Fatalf("expected 2 default roles, got %d", len(roles))
	}
	var admin, user Role
	for _, r := range roles {
		if r.Name == RoleAdmin {
			admin = r
		}
		if r.Name == RoleUser {
			user = r
		}
	}
	// Admin must hold every permission; User must NOT hold admin-only ones.
	for _, p := range AllPermissions {
		if !admin.Has(p) {
			t.Errorf("Admin should hold %q", p)
		}
	}
	if user.Has(PermAdminAccess) || user.Has(PermCleanerRun) || user.Has(PermRolesManage) {
		t.Error("User must not hold admin-only permissions")
	}
	if !user.Has(PermChatUse) || !user.Has(PermSettingsManage) {
		t.Error("User should hold chat.use and settings.manage")
	}
	if !admin.Builtin || !user.Builtin {
		t.Error("seed roles must be marked builtin")
	}
}

func TestDefaultRolesReturnsFreshSlices(t *testing.T) {
	// Mutating a returned role's slice must not corrupt a later call's seed.
	first := DefaultRoles()
	first[0].Permissions[0] = "tampered"
	second := DefaultRoles()
	if second[0].Permissions[0] != AllPermissions[0] {
		t.Error("DefaultRoles must return independent slices; seed was mutated")
	}
}

func TestNormalizePermissions(t *testing.T) {
	// De-dups and preserves catalog order.
	out, err := NormalizePermissions([]Permission{PermChatUse, PermChatUse, PermAdminAccess})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 2 || out[0] != PermAdminAccess || out[1] != PermChatUse {
		t.Errorf("expected [admin.access chat.use] in catalog order, got %v", out)
	}

	// Empty is valid (a role with no permissions).
	if out, err := NormalizePermissions(nil); err != nil || len(out) != 0 {
		t.Errorf("empty permissions should be valid, got %v err=%v", out, err)
	}

	// Unknown permission is rejected.
	_, err = NormalizePermissions([]Permission{"chat.use", "root.everything"})
	var unknown *UnknownPermissionError
	if !errors.As(err, &unknown) {
		t.Errorf("expected UnknownPermissionError, got %v", err)
	}
}

func TestValidateRoleName(t *testing.T) {
	cases := []struct {
		name string
		in   string
		err  error
	}{
		{"ok", "Field Ops", nil},
		{"empty", "", ErrEmptyRoleName},
		{"whitespace", "   ", ErrEmptyRoleName},
		{"reserved admin", "admin", ErrReservedRoleName},
		{"reserved user mixed case", "UsEr", ErrReservedRoleName},
		{"too long", string(make([]byte, 65)), ErrRoleNameTooLong},
	}
	for _, c := range cases {
		got := ValidateRoleName(c.in)
		if !errors.Is(got, c.err) {
			t.Errorf("%s: ValidateRoleName(%q)=%v want %v", c.name, c.in, got, c.err)
		}
	}
}

func TestIsBuiltin(t *testing.T) {
	if !IsBuiltin("Admin") || !IsBuiltin("admin") || !IsBuiltin("USER") {
		t.Error("built-in detection should be case-insensitive")
	}
	if IsBuiltin("Operator") {
		t.Error("custom role must not be flagged built-in")
	}
}

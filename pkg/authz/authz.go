// Package authz defines the role/permission model for the gateway's access control.
//
// BUSINESS PURPOSE: Generalize the single admin-elevation gate into a role-based permission model,
// so the Admin surface can manage roles for a future multi-user deployment. Today the gateway maps an
// elevated session to the built-in Admin role and everyone else to User; the model + storage are real
// and persisted so user->role assignment can drop in when an identity layer arrives.
// CRITICALITY: HIGH - the vocabulary every permission check speaks; a wrong default widens access.
// INTERCONNECTIONS: persisted by pkg/storage (roles table); enforced by pkg/api (RequirePermission);
// surfaced by the Admin "Roles & access" UI.
package authz

import (
	"slices"
	"strings"
)

// Permission is a single capability flag. Route guards check for a specific permission.
type Permission string

const (
	PermAdminAccess Permission = "admin.access" // reach the Admin surface / admin routes
	PermCleanerRun  Permission = "cleaner.run"  // run the document cleaner
	PermRolesManage Permission = "roles.manage" // create/edit/delete roles
	// PermSettingsManage is OWN-USER scope despite its broad name: the FSE's own profile, cache and
	// memory preferences (pkg/api/user_settings.go). The name is a persisted string in every roles row,
	// so renaming it would need a data migration and buy only clarity a comment can give. Instance-wide
	// settings are PermSettingsInstance below — the two are not interchangeable.
	PermSettingsManage Permission = "settings.manage" // manage OWN user settings (not the instance's)
	PermChatUse        Permission = "chat.use"        // use the chat surface
	PermEntityDisclose Permission = "entity.disclose" // open entity disclosure panels
	// PermCorpusManage and PermSettingsInstance are the control-plane permissions: which corpora this
	// deployment serves, and the instance-wide settings an operator may change. Separate from
	// PermCleanerRun because running the cleaner builds corpus INPUT, while these decide what the gateway
	// actually answers from — a different blast radius.
	PermCorpusManage     Permission = "corpus.manage"     // register/validate/activate corpora
	PermSettingsInstance Permission = "settings.instance" // change instance-wide settings
)

// AllPermissions is the catalog the roles UI renders as the permission matrix. Order is stable so the
// UI columns don't reshuffle between requests.
var AllPermissions = []Permission{
	PermAdminAccess,
	PermCleanerRun,
	PermRolesManage,
	PermSettingsManage,
	PermChatUse,
	PermEntityDisclose,
	PermCorpusManage,
	PermSettingsInstance,
}

var permissionSet = func() map[Permission]bool {
	m := make(map[Permission]bool, len(AllPermissions))
	for _, p := range AllPermissions {
		m[p] = true
	}
	return m
}()

// ValidPermission reports whether p is a known permission.
func ValidPermission(p Permission) bool { return permissionSet[p] }

// Built-in role names. These cannot be deleted and (Admin) cannot be de-privileged, so an operator
// can never lock themselves or every user out.
const (
	RoleAdmin = "Admin"
	RoleUser  = "User"
)

// Role is a named permission set. Builtin roles are protected from deletion/de-privilege.
type Role struct {
	Name        string       `json:"name"`
	Permissions []Permission `json:"permissions"`
	Builtin     bool         `json:"builtin"`
}

// Has reports whether the role grants perm.
func (r Role) Has(perm Permission) bool {
	return slices.Contains(r.Permissions, perm)
}

// DefaultRoles returns the seeded built-ins: Admin (everything) and User (chat + own settings). Each
// call returns fresh slices so callers can't mutate the seed.
func DefaultRoles() []Role {
	admin := slices.Clone(AllPermissions)
	return []Role{
		{Name: RoleAdmin, Builtin: true, Permissions: admin},
		{Name: RoleUser, Builtin: true, Permissions: []Permission{PermChatUse, PermEntityDisclose, PermSettingsManage}},
	}
}

// IsBuiltin reports whether name is a protected built-in role (case-insensitive).
func IsBuiltin(name string) bool {
	return strings.EqualFold(name, RoleAdmin) || strings.EqualFold(name, RoleUser)
}

const maxRoleNameLen = 64

// NormalizePermissions validates and de-duplicates a permission list, preserving catalog order.
// Returns an error naming the first unknown permission.
func NormalizePermissions(perms []Permission) ([]Permission, error) {
	seen := make(map[Permission]bool, len(perms))
	for _, p := range perms {
		if !ValidPermission(p) {
			return nil, &UnknownPermissionError{Permission: p}
		}
		seen[p] = true
	}
	out := make([]Permission, 0, len(seen))
	for _, p := range AllPermissions { // stable order
		if seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

// ValidateRoleName checks a proposed custom role name (non-empty, bounded, not a built-in).
func ValidateRoleName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ErrEmptyRoleName
	}
	if len(trimmed) > maxRoleNameLen {
		return ErrRoleNameTooLong
	}
	if IsBuiltin(trimmed) {
		return ErrReservedRoleName
	}
	return nil
}

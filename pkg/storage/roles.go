// Roles persistence for the gateway RBAC model.
//
// BUSINESS PURPOSE: Store the role catalog (built-in Admin/User + operator-defined custom roles) in
// the gateway SQLite DB so role definitions survive restart. Authorization reads roles from here.
// CRITICALITY: HIGH - the source of truth for what each role may do; a corrupt read must fail closed.
// INTERCONNECTIONS: seeded from pkg/authz DefaultRoles; read by pkg/api permission checks; mutated by
// the Admin roles endpoints.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"patronus/pkg/authz"
)

// Role-store sentinel errors. Handlers map these to HTTP status codes.
var (
	ErrRoleNotFound         = errors.New("role not found")
	ErrRoleExists           = errors.New("role already exists")
	ErrBuiltinRoleImmutable = errors.New("built-in role cannot be modified or deleted")
)

// ensureDefaultRoles seeds AND RE-ASSERTS the built-in roles on every open.
//
// This was INSERT OR IGNORE alone, reasoning that built-ins are immutable so there was nothing to
// overwrite. That inverts the actual ownership: built-ins are immutable THROUGH THE API
// (ErrBuiltinRoleImmutable) precisely so that CODE owns them — which means code has to re-assert them.
// Without that, a database created before a permission was added never grants it, so adding one to the
// catalog silently 403s the real operator out of every route guarded by it, with nothing to say why.
// Upserting on every open makes "a built-in role holds exactly what this build says it holds" true
// unconditionally instead of only for a freshly created database.
//
// Custom roles are untouched: the ON CONFLICT targets one reserved name at a time, and a reserved name
// cannot belong to a custom role (CreateRole rejects it), so nothing an operator authored is at risk. The
// builtin flag is re-asserted too — a row holding a reserved name with builtin=0 is corrupt data to
// repair, not state to obey, since it would otherwise be a de-privileged Admin nobody could fix.
func (store *SQLiteChatSessionStore) ensureDefaultRoles(ctx context.Context) error {
	for _, role := range authz.DefaultRoles() {
		encoded, err := json.Marshal(role.Permissions)
		if err != nil {
			return fmt.Errorf("encode seed role %q: %w", role.Name, err)
		}
		if _, err := store.db.ExecContext(ctx,
			`INSERT INTO roles (name, permissions, builtin) VALUES (?, ?, 1)
			 ON CONFLICT(name) DO UPDATE SET permissions = excluded.permissions, builtin = 1`,
			role.Name, string(encoded),
		); err != nil {
			return fmt.Errorf("seed role %q: %w", role.Name, err)
		}
	}
	return nil
}

// ListRoles returns all roles, built-ins first then alphabetical.
func (store *SQLiteChatSessionStore) ListRoles(ctx context.Context) ([]authz.Role, error) {
	rows, err := store.db.QueryContext(ctx,
		`SELECT name, permissions, builtin FROM roles ORDER BY builtin DESC, name ASC`)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	defer rows.Close()

	var roles []authz.Role
	for rows.Next() {
		role, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate roles: %w", err)
	}
	return roles, nil
}

// GetRole returns one role by exact name. Returns ErrRoleNotFound when absent.
func (store *SQLiteChatSessionStore) GetRole(ctx context.Context, name string) (authz.Role, error) {
	row := store.db.QueryRowContext(ctx,
		`SELECT name, permissions, builtin FROM roles WHERE name = ?`, name)
	role, err := scanRole(row)
	if errors.Is(err, sql.ErrNoRows) {
		return authz.Role{}, ErrRoleNotFound
	}
	if err != nil {
		return authz.Role{}, err
	}
	return role, nil
}

// CreateRole inserts a new custom role. The name must already be validated as non-built-in by the
// caller; permissions must already be normalized. Returns ErrRoleExists on a duplicate name.
func (store *SQLiteChatSessionStore) CreateRole(ctx context.Context, name string, perms []authz.Permission) (authz.Role, error) {
	if authz.IsBuiltin(name) {
		return authz.Role{}, ErrBuiltinRoleImmutable
	}
	encoded, err := json.Marshal(perms)
	if err != nil {
		return authz.Role{}, fmt.Errorf("encode permissions: %w", err)
	}
	_, err = store.db.ExecContext(ctx,
		`INSERT INTO roles (name, permissions, builtin) VALUES (?, ?, 0)`, name, string(encoded))
	if err != nil {
		// modernc sqlite surfaces a UNIQUE constraint violation in the error text.
		if isUniqueViolation(err) {
			return authz.Role{}, ErrRoleExists
		}
		return authz.Role{}, fmt.Errorf("create role: %w", err)
	}
	return authz.Role{Name: name, Permissions: perms, Builtin: false}, nil
}

// UpdateRolePermissions replaces a custom role's permission set. Built-in roles are immutable.
func (store *SQLiteChatSessionStore) UpdateRolePermissions(ctx context.Context, name string, perms []authz.Permission) (authz.Role, error) {
	if authz.IsBuiltin(name) {
		return authz.Role{}, ErrBuiltinRoleImmutable
	}
	encoded, err := json.Marshal(perms)
	if err != nil {
		return authz.Role{}, fmt.Errorf("encode permissions: %w", err)
	}
	res, err := store.db.ExecContext(ctx,
		`UPDATE roles SET permissions = ? WHERE name = ? AND builtin = 0`, string(encoded), name)
	if err != nil {
		return authz.Role{}, fmt.Errorf("update role: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return authz.Role{}, ErrRoleNotFound
	}
	return authz.Role{Name: name, Permissions: perms, Builtin: false}, nil
}

// DeleteRole removes a custom role. Built-in roles cannot be deleted.
func (store *SQLiteChatSessionStore) DeleteRole(ctx context.Context, name string) error {
	if authz.IsBuiltin(name) {
		return ErrBuiltinRoleImmutable
	}
	// The users.role_name foreign key is ON DELETE RESTRICT, so the database refuses this delete while
	// anyone still holds the role. The pre-check exists to produce a message an operator can ACT on;
	// the constraint mapping below is what makes the race safe, because a user could be assigned to
	// this role between the count and the delete. Belt and braces, in that order.
	assigned, err := store.CountUsersInRole(ctx, name)
	if err != nil {
		return err
	}
	if assigned > 0 {
		return ErrRoleInUse
	}
	res, err := store.db.ExecContext(ctx, `DELETE FROM roles WHERE name = ? AND builtin = 0`, name)
	if isForeignKeyViolation(err) {
		return ErrRoleInUse
	}
	if err != nil {
		return fmt.Errorf("delete role: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrRoleNotFound
	}
	return nil
}

// rowScanner abstracts *sql.Row and *sql.Rows for scanRole.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanRole(scanner rowScanner) (authz.Role, error) {
	var (
		name       string
		permsJSON  string
		builtinInt int
	)
	if err := scanner.Scan(&name, &permsJSON, &builtinInt); err != nil {
		return authz.Role{}, err
	}
	var perms []authz.Permission
	if err := json.Unmarshal([]byte(permsJSON), &perms); err != nil {
		return authz.Role{}, fmt.Errorf("decode permissions for role %q: %w", name, err)
	}
	return authz.Role{Name: name, Permissions: perms, Builtin: builtinInt != 0}, nil
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

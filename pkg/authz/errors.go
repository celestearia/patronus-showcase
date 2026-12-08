package authz

import (
	"errors"
	"fmt"
)

// Validation errors for role mutations. Handlers map these to HTTP 400/403.
var (
	ErrEmptyRoleName    = errors.New("role name must not be empty")
	ErrRoleNameTooLong  = errors.New("role name is too long")
	ErrReservedRoleName = errors.New("role name is reserved for a built-in role")
)

// UnknownPermissionError names a permission that is not in the catalog.
type UnknownPermissionError struct {
	Permission Permission
}

func (e *UnknownPermissionError) Error() string {
	return fmt.Sprintf("unknown permission: %q", string(e.Permission))
}

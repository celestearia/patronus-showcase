// Package api — Admin "Roles & access" endpoints.
//
// BUSINESS PURPOSE: Let an operator manage the role catalog (list, create, edit permissions, delete
// custom roles) for the multi-user future. Built-in Admin/User are read-only here; only custom roles
// are mutable, so an operator can never delete the role that grants their own access.
// CRITICALITY: HIGH - mutates the authorization catalog; every route is gated on roles.manage and
// audited.
// DEPENDENCIES: a RoleStore (pkg/storage), pkg/authz validation, PermissionResolver for the gate.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"patronus/pkg/authz"
	"patronus/pkg/storage"
)

// RoleStore is the mutation surface for the roles endpoints (satisfied by the SQLite store).
type RoleStore interface {
	ListRoles(ctx context.Context) ([]authz.Role, error)
	CreateRole(ctx context.Context, name string, perms []authz.Permission) (authz.Role, error)
	UpdateRolePermissions(ctx context.Context, name string, perms []authz.Permission) (authz.Role, error)
	DeleteRole(ctx context.Context, name string) error
}

// AdminRolesHandler serves the Roles & access endpoints.
type AdminRolesHandler struct {
	store RoleStore
}

// NewAdminRolesHandler builds the handler. A nil store makes every route fail closed with 503.
func NewAdminRolesHandler(store RoleStore) *AdminRolesHandler {
	return &AdminRolesHandler{store: store}
}

type roleRequest struct {
	Name        string             `json:"name"`
	Permissions []authz.Permission `json:"permissions"`
}

func (h *AdminRolesHandler) unavailable(w http.ResponseWriter) bool {
	if h.store == nil {
		setSecureHeaders(w)
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Role store unavailable"})
		return true
	}
	return false
}

// HandleList handles GET /api/v1/admin/roles — the role catalog + the full permission vocabulary.
func (h *AdminRolesHandler) HandleList(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.roles.list")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	roles, err := h.store.ListRoles(r.Context())
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Failed to list roles"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":          true,
		"roles":       roles,
		"permissions": authz.AllPermissions,
	})
}

// HandleCreate handles POST /api/v1/admin/roles — create a custom role.
func (h *AdminRolesHandler) HandleCreate(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.roles.create")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	req, ok := decodeRoleRequest(w, r)
	if !ok {
		return
	}
	if err := authz.ValidateRoleName(req.Name); err != nil {
		writeRoleError(w, r, "admin.roles.create", err)
		return
	}
	perms, err := authz.NormalizePermissions(req.Permissions)
	if err != nil {
		writeRoleError(w, r, "admin.roles.create", err)
		return
	}
	role, err := h.store.CreateRole(r.Context(), req.Name, perms)
	if err != nil {
		writeRoleError(w, r, "admin.roles.create", err)
		return
	}
	adminAudit(r, "admin.roles.create", "ok", role.Name)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "role": role})
}

// HandleUpdate handles POST /api/v1/admin/roles/update — replace a custom role's permissions.
func (h *AdminRolesHandler) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.roles.update")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	req, ok := decodeRoleRequest(w, r)
	if !ok {
		return
	}
	perms, err := authz.NormalizePermissions(req.Permissions)
	if err != nil {
		writeRoleError(w, r, "admin.roles.update", err)
		return
	}
	role, err := h.store.UpdateRolePermissions(r.Context(), req.Name, perms)
	if err != nil {
		writeRoleError(w, r, "admin.roles.update", err)
		return
	}
	adminAudit(r, "admin.roles.update", "ok", role.Name)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "role": role})
}

// HandleDelete handles POST /api/v1/admin/roles/delete — delete a custom role.
func (h *AdminRolesHandler) HandleDelete(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.roles.delete")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	req, ok := decodeRoleRequest(w, r)
	if !ok {
		return
	}
	if err := h.store.DeleteRole(r.Context(), req.Name); err != nil {
		writeRoleError(w, r, "admin.roles.delete", err)
		return
	}
	adminAudit(r, "admin.roles.delete", "ok", req.Name)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func decodeRoleRequest(w http.ResponseWriter, r *http.Request) (roleRequest, bool) {
	var req roleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Invalid JSON request body"})
		return roleRequest{}, false
	}
	return req, true
}

// writeRoleError maps store/authz errors to the right status + a PII-free audit outcome.
func writeRoleError(w http.ResponseWriter, r *http.Request, action string, err error) {
	status := http.StatusBadRequest
	var unknownPerm *authz.UnknownPermissionError
	switch {
	case errors.Is(err, storage.ErrRoleExists):
		status = http.StatusConflict
	case errors.Is(err, storage.ErrRoleNotFound):
		status = http.StatusNotFound
	case errors.Is(err, storage.ErrBuiltinRoleImmutable), errors.Is(err, authz.ErrReservedRoleName):
		status = http.StatusForbidden
	case errors.As(err, &unknownPerm),
		errors.Is(err, authz.ErrEmptyRoleName),
		errors.Is(err, authz.ErrRoleNameTooLong):
		status = http.StatusBadRequest
	default:
		status = http.StatusInternalServerError
	}
	adminAudit(r, action, "denied", "error")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
}

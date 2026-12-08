// Package api — Admin "Accounts" endpoints: the user directory.
//
// BUSINESS PURPOSE: the operator-to-role mapping the Access section has been advertising as missing.
// pkg/authz had a role catalog and nothing to assign it to; these routes are the assignment. They also
// make the instance usable beyond its first account -- a claimed instance with no way to add a second
// person would be a directory of one.
// CRITICALITY: HIGH - creates credentials and assigns roles, so it is the route group that can grant
// someone else admin access. Every route is gated on roles.manage, loopback-only (it lives under
// /api/v1/admin/), and audited by opaque user id.
// DEPENDENCIES: an AdminUserStore (pkg/storage), pkg/auth for hashing, pkg/authz for role names.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"patronus/pkg/audit"
	"patronus/pkg/auth"
	"patronus/pkg/authz"
	"patronus/pkg/httpx"
	"patronus/pkg/storage"
)

// AdminUserStore is the mutation surface for the directory endpoints.
type AdminUserStore interface {
	ListUsers(ctx context.Context, limit int) ([]storage.User, error)
	CreateUser(ctx context.Context, in storage.CreateUserInput) (storage.User, error)
	UpdateUser(ctx context.Context, userID string, in storage.UpdateUserInput, adminRole string) (storage.User, error)
	SetUserPassword(ctx context.Context, in storage.SetPasswordInput) error
	DeleteUser(ctx context.Context, userID, adminRole string) error
	CountAuthSessionsForUser(ctx context.Context, userID string) (int, error)
}

// AdminUsersHandler serves the directory endpoints.
type AdminUsersHandler struct {
	store AdminUserStore
}

// NewAdminUsersHandler builds the handler. A nil store makes every route fail closed with 503.
func NewAdminUsersHandler(store AdminUserStore) *AdminUsersHandler {
	return &AdminUsersHandler{store: store}
}

// adminUserResponse is the directory row.
//
// IT CARRIES NO PASSWORD HASH, and the omission is the point: this payload is rendered on an admin page
// and would otherwise put a credential-at-rest on screen and in any browser cache that holds the
// response. SignedIn is a count of live sessions rather than a boolean so an operator can see "three
// devices" and act on it.
type adminUserResponse struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	// TemporaryPassword means this account still holds a password an administrator chose, so the owner
	// will be made to replace it at their next sign-in. Shown so an operator can tell a handover that
	// has not landed yet from one that has.
	TemporaryPassword bool   `json:"temporary_password"`
	CreatedAt         string `json:"created_at"`
	LastLoginAt       string `json:"last_login_at,omitempty"`
	SignedIn          int    `json:"signed_in_sessions"`
}

// adminUsersPageResponse is the directory listing.
//
// It deliberately does NOT carry the role catalog. The Access section already fetches
// GET /api/v1/admin/roles for the permission matrix it renders beside this, so shipping role names here
// too would put the same fact in two payloads -- and the version that is always null, as the first
// draft of this struct was, advertises a field it never fills.
type adminUsersPageResponse struct {
	OK    bool                `json:"ok"`
	Users []adminUserResponse `json:"users"`
}

type createUserRequest struct {
	Email       string `json:"email"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Password    string `json:"password"`
}

type updateUserRequest struct {
	DisplayName string `json:"display_name"`
	Username    string `json:"username"`
	Role        string `json:"role"`
	Status      string `json:"status"`
}

type setPasswordRequest struct {
	Password string `json:"password"`
}

func (h *AdminUsersHandler) unavailable(w http.ResponseWriter) bool {
	if h.store == nil {
		setSecureHeaders(w)
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "User directory unavailable"})
		return true
	}
	return false
}

// writeUserStoreError maps the store's sentinels onto statuses a surface can act on.
//
// Each mapping answers "what can the operator DO?", which is why ErrLastAdmin is a 409 rather than a
// 400: the request is well formed, the instance simply cannot be left without an administrator, and the
// action is to promote somebody else first.
func (h *AdminUsersHandler) writeUserStoreError(w http.ResponseWriter, r *http.Request, action string, err error) {
	setSecureHeaders(w)
	switch {
	case errors.Is(err, storage.ErrUserExists):
		_ = httpx.WriteError(w, r, http.StatusConflict, httpx.ErrorDetail{
			Code: "user_exists", Message: "A user with that email already exists.",
			SafeNextAction: "Use a different email, or edit the existing account.",
		})
	case errors.Is(err, storage.ErrUserNotFound):
		_ = httpx.WriteError(w, r, http.StatusNotFound, httpx.ErrorDetail{
			Code: "user_not_found", Message: "That user no longer exists.",
			SafeNextAction: "Reload the directory.",
		})
	case errors.Is(err, storage.ErrLastAdmin):
		_ = httpx.WriteError(w, r, http.StatusConflict, httpx.ErrorDetail{
			Code: "last_admin", Message: "The last remaining administrator cannot be removed or demoted.",
			SafeNextAction: "Give another account the Admin role first.",
		})
	case errors.Is(err, storage.ErrRoleNotFound):
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "role_not_found", Message: "That role does not exist.",
			SafeNextAction: "Pick a role from the catalog.",
		})
	case errors.Is(err, storage.ErrUsernameTaken):
		_ = httpx.WriteError(w, r, http.StatusConflict, httpx.ErrorDetail{
			Code: "username_taken", Message: "That username is already taken.",
			SafeNextAction: "Choose a different username.",
		})
	case errors.Is(err, storage.ErrInvalidEmail), errors.Is(err, storage.ErrInvalidName),
		errors.Is(err, storage.ErrInvalidUsername):
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "invalid_request", Message: err.Error(),
			SafeNextAction: "Correct the details and try again.",
		})
	default:
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "The directory could not be updated.",
			SafeNextAction: "Retry shortly.",
		})
	}
	audit.Record(audit.Event{
		Action: action, Actor: auditActor(r), Outcome: "denied", RequestID: httpx.RequestID(r),
		Reason: userStoreReason(err),
	})
}

// userStoreReason maps an error to a closed-vocabulary audit token. Free text is deliberately not
// used: pkg/audit's Reason is an enum, and an error string could carry an email.
func userStoreReason(err error) string {
	switch {
	case errors.Is(err, storage.ErrUserExists):
		return "user_exists"
	case errors.Is(err, storage.ErrUserNotFound):
		return "user_not_found"
	case errors.Is(err, storage.ErrLastAdmin):
		return "last_admin"
	case errors.Is(err, storage.ErrRoleNotFound):
		return "role_not_found"
	case errors.Is(err, storage.ErrUsernameTaken):
		return "username_taken"
	case errors.Is(err, storage.ErrInvalidEmail), errors.Is(err, storage.ErrInvalidName),
		errors.Is(err, storage.ErrInvalidUsername):
		return "invalid_input"
	default:
		return "store_failed"
	}
}

// HandleList handles GET /api/v1/admin/users — the directory plus the role names to choose from.
func (h *AdminUsersHandler) HandleList(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.users.list")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	users, err := h.store.ListUsers(r.Context(), 0)
	if err != nil {
		h.writeUserStoreError(w, r, "admin.users.list", err)
		return
	}
	rows := make([]adminUserResponse, 0, len(users))
	for _, user := range users {
		// A failed session count degrades to 0 rather than failing the whole listing: the count is
		// informational, and a directory that will not render because one number is missing is worse.
		sessions, _ := h.store.CountAuthSessionsForUser(r.Context(), user.ID)
		rows = append(rows, toAdminUserResponse(user, sessions))
	}
	_ = json.NewEncoder(w).Encode(adminUsersPageResponse{OK: true, Users: rows})
}

// HandleCreate handles POST /api/v1/admin/users/create.
func (h *AdminUsersHandler) HandleCreate(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.users.create")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload createUserRequest
	if !decodeAuthBody(w, r, &payload) {
		return
	}
	setSecureHeaders(w)
	if h.unavailable(w) {
		return
	}
	if err := auth.ValidatePassword(payload.Password); err != nil {
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "weak_password", Message: err.Error(), SafeNextAction: "Choose a longer password.",
		})
		return
	}
	hash, err := auth.HashPassword(payload.Password)
	if err != nil {
		_ = httpx.WriteError(w, r, http.StatusInternalServerError, httpx.ErrorDetail{
			Code: "hash_failed", Message: "Could not set that password.", SafeNextAction: "Retry shortly.",
		})
		return
	}
	user, err := h.store.CreateUser(r.Context(), storage.CreateUserInput{
		Email:       payload.Email,
		Username:    payload.Username,
		DisplayName: payload.DisplayName,
		RoleName:    payload.Role,
		// TEMPORARY BY DEFINITION. An account created here is created BY an administrator FOR somebody
		// else, so the person it belongs to has not chosen this password — it was typed by another
		// human and has to travel to them somehow. They replace it at first sign-in.
		PasswordHash:      hash,
		PasswordTemporary: true,
	})
	if err != nil {
		h.writeUserStoreError(w, r, "admin.users.create", err)
		return
	}
	audit.Record(audit.Event{
		Action: "admin.users.create", Actor: auditActor(r), Outcome: "ok",
		RequestID: httpx.RequestID(r), Reason: "created",
	})
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": toAdminUserResponse(user, 0)})
}

// HandleUpdate handles POST /api/v1/admin/users/{id}/update — name, role and status.
//
// The password is deliberately NOT updatable here. A directory edit that could silently reset a
// credential is one mis-click from locking somebody out, so setting a password is its own route with
// its own audit action.
func (h *AdminUsersHandler) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.users.update")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID := r.PathValue("id")
	var payload updateUserRequest
	if !decodeAuthBody(w, r, &payload) {
		return
	}
	setSecureHeaders(w)
	if h.unavailable(w) {
		return
	}
	user, err := h.store.UpdateUser(r.Context(), userID, storage.UpdateUserInput{
		DisplayName: payload.DisplayName,
		Username:    payload.Username,
		RoleName:    payload.Role,
		Status:      payload.Status,
	}, authz.RoleAdmin)
	if err != nil {
		h.writeUserStoreError(w, r, "admin.users.update", err)
		return
	}
	sessions, _ := h.store.CountAuthSessionsForUser(r.Context(), user.ID)
	audit.Record(audit.Event{
		Action: "admin.users.update", Actor: auditActor(r), Outcome: "ok",
		RequestID: httpx.RequestID(r), Reason: "updated",
	})
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": toAdminUserResponse(user, sessions)})
}

// HandleSetPassword handles POST /api/v1/admin/users/{id}/password.
//
// It revokes the user's sessions as a side effect (SetUserPassword does that in the same transaction),
// which is the correct behaviour and worth knowing: resetting a password BECAUSE it leaked must not
// leave the leaked session alive.
//
// THE RESULT IS TEMPORARY UNLESS THE ADMINISTRATOR IS RESETTING THEIR OWN. The distinction is the
// whole feature: a password somebody else typed is a handover credential and the owner must replace
// it, whereas an administrator changing their own password has chosen it and there is nobody to hand
// it over to. The comparison is against the ACTOR's user id, so the answer does not depend on how the
// surface happened to route the request.
func (h *AdminUsersHandler) HandleSetPassword(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.users.password")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID := r.PathValue("id")
	var payload setPasswordRequest
	if !decodeAuthBody(w, r, &payload) {
		return
	}
	setSecureHeaders(w)
	if h.unavailable(w) {
		return
	}
	if err := auth.ValidatePassword(payload.Password); err != nil {
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "weak_password", Message: err.Error(), SafeNextAction: "Choose a longer password.",
		})
		return
	}
	hash, err := auth.HashPassword(payload.Password)
	if err != nil {
		_ = httpx.WriteError(w, r, http.StatusInternalServerError, httpx.ErrorDetail{
			Code: "hash_failed", Message: "Could not set that password.", SafeNextAction: "Retry shortly.",
		})
		return
	}
	actor := auditActor(r)
	ownPassword := actor != "" && actor == userID
	if err := h.store.SetUserPassword(r.Context(), storage.SetPasswordInput{
		UserID:    userID,
		Hash:      hash,
		Temporary: !ownPassword,
		// Every session goes, including the administrator's own when this is their own password. That
		// is the right trade for a reset: the reason to reset is usually that the old secret is no
		// longer trustworthy, and a session it opened is no more trustworthy than it was.
		KeepSessionToken: "",
	}); err != nil {
		h.writeUserStoreError(w, r, "admin.users.password", err)
		return
	}
	audit.Record(audit.Event{
		Action: "admin.users.password", Actor: actor, Outcome: "ok",
		RequestID: httpx.RequestID(r),
		Reason:    map[bool]string{true: "password_set_own", false: "password_set_temporary"}[ownPassword],
	})
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "temporary": !ownPassword})
}

// HandleDelete handles POST /api/v1/admin/users/{id}/delete.
//
// POST rather than DELETE, matching the rest of this admin surface (roles/create, roles/delete): the
// Vite-edge admin denylist and the route table both match on path, and a uniform method keeps the one
// place that enumerates these routes simple.
func (h *AdminUsersHandler) HandleDelete(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.users.delete")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	userID := r.PathValue("id")
	// Deleting yourself is refused separately from the last-admin rule, because the two have different
	// answers: the last admin cannot go at all, but any other admin removing their OWN account would
	// succeed and immediately 401 them out of the page they were standing on.
	if actor := auditActor(r); actor != "" && actor == userID {
		_ = httpx.WriteError(w, r, http.StatusConflict, httpx.ErrorDetail{
			Code: "self_delete", Message: "You cannot delete the account you are signed in as.",
			SafeNextAction: "Ask another administrator to remove it.",
		})
		audit.Record(audit.Event{
			Action: "admin.users.delete", Actor: actor, Outcome: "denied",
			RequestID: httpx.RequestID(r), Reason: "self_delete",
		})
		return
	}
	if err := h.store.DeleteUser(r.Context(), userID, authz.RoleAdmin); err != nil {
		h.writeUserStoreError(w, r, "admin.users.delete", err)
		return
	}
	audit.Record(audit.Event{
		Action: "admin.users.delete", Actor: auditActor(r), Outcome: "ok",
		RequestID: httpx.RequestID(r), Reason: "deleted",
	})
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func toAdminUserResponse(user storage.User, sessions int) adminUserResponse {
	row := adminUserResponse{
		ID:                user.ID,
		Email:             user.Email,
		Username:          user.Username,
		DisplayName:       user.DisplayName,
		Role:              user.RoleName,
		Status:            user.Status,
		TemporaryPassword: user.PasswordTemporary,
		CreatedAt:         formatAPITime(user.CreatedAt),
		SignedIn:          sessions,
	}
	if !user.LastLoginAt.IsZero() {
		row.LastLoginAt = formatAPITime(user.LastLoginAt)
	}
	return row
}

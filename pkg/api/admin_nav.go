// Package api provides HTTP handlers for the Patronus API Gateway.
//
// BUSINESS PURPOSE: tell the Chat shell whether to show the Admin badge, and what the operator shell's
// status is. It used to also own passcode escalation; ADR-0017 deleted that route, because the Admin
// badge now reflects the signed-in user's ROLE and there is nothing to escalate into.
//
// CRITICALITY LEVEL: MEDIUM - it reports a decision rather than making one. The route guard
// (authz_middleware.go) is what actually gates admin routes, so a bug here shows the wrong badge
// rather than granting the wrong access.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: the UI shell's header badge and keyboard shortcut.
//   - pkg/api/auth_session.go for the resolved user, pkg/authz for the permission it reports on.
//   - Audit Package: pkg/audit for logging admin navigation checks.
package api

import (
	"encoding/json"
	"net/http"

	"patronus/pkg/audit"
	"patronus/pkg/authz"
)

// AdminNavLauncherResponse represents the HTTP response for admin workspace navigation launcher checks.
//
// ElevationExpiresInSeconds is gone. It reported a per-session elevation window that no longer exists;
// the session's own lifetime is reported by GET /api/v1/auth/session, which is where a client that
// wants to warn about an expiry should read it. Keeping a zero-valued field here would have implied a
// mechanism that had been removed.
type AdminNavLauncherResponse struct {
	OK            bool   `json:"ok"`
	IsAdmin       bool   `json:"is_admin"`
	Route         string `json:"route"`
	ShortcutKey   string `json:"shortcut_key"`
	CleanerStatus string `json:"cleaner_status"`
	Message       string `json:"message"`
}

// AdminNavHandler provides HTTP handlers for admin navigation. It holds no privilege of its own: the
// decision it reports comes from the resolved user's role via the injected resolver.
type AdminNavHandler struct {
	resolver *PermissionResolver
}

// NewAdminNavHandler initializes a handler bound to a permission resolver.
func NewAdminNavHandler(resolver *PermissionResolver) *AdminNavHandler {
	return &AdminNavHandler{resolver: resolver}
}

// HandleLauncher handles GET /api/v1/admin/nav/launcher.
//
// It answers one question -- may THIS user reach the admin surface? -- by asking the same resolver the
// route guard asks, rather than by re-deriving it. That matters: a badge computed from a different rule
// than the guard is a badge that eventually lies, offering a door that 403s or hiding one that would
// have opened.
func (h *AdminNavHandler) HandleLauncher(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setSecureHeaders(w)

	user, authenticated := UserFromContext(r)
	isAdmin := authenticated && h.resolver.Can(r.Context(), user.RoleName, authz.PermAdminAccess)
	message := "Your role does not include admin access"
	if isAdmin {
		message = "Admin Workspace Navigation Active"
	}

	audit.Record(audit.Event{
		Action:  "admin.navigation.launcher_check",
		Actor:   user.UserID,
		Outcome: "ok",
		Reason:  boolToAdminState(isAdmin),
	})

	_ = json.NewEncoder(w).Encode(AdminNavLauncherResponse{
		OK:          true,
		IsAdmin:     isAdmin,
		Route:       "/admin",
		ShortcutKey: "Cmd+Shift+A",
		// CleanerStatus is only meaningful to someone who may reach the surface; hide it otherwise.
		CleanerStatus: cleanerStatusFor(isAdmin),
		Message:       message,
	})
}

// boolToAdminState maps the decision to a PII-free audit token.
func boolToAdminState(isAdmin bool) string {
	if isAdmin {
		return "admin"
	}
	return "not_admin"
}

// cleanerStatusFor hides operational status from callers whose role does not reach the surface.
func cleanerStatusFor(isAdmin bool) string {
	if isAdmin {
		return "READY"
	}
	return ""
}

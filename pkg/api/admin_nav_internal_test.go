// Package api — the Admin navigation launcher.
//
// BUSINESS PURPOSE: the launcher tells the Chat shell whether to show the Admin badge. It used to also
// own passcode escalation, and this file used to be mostly about that; ADR-0017 deleted the escalation
// route, so what is left to assert is narrower and sharper -- the badge must agree with the route guard.
//
// CRITICALITY LEVEL: MEDIUM - a defect here shows the wrong badge rather than granting wrong access.
package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"patronus/pkg/authz"
)

func launcherFor(roles RoleReader) *AdminNavHandler {
	return NewAdminNavHandler(NewPermissionResolver(roles))
}

// TestLauncher_ReportsTheUsersRoleNotAnElevationFlag is the behavioural change ADR-0017 made.
//
// The badge is derived from the SAME resolver the route guard uses. A badge computed from a different
// rule is a badge that eventually lies -- offering a door that 403s, or hiding one that would open.
func TestLauncher_ReportsTheUsersRoleNotAnElevationFlag(t *testing.T) {
	catalog := fullCatalog()

	t.Run("an admin-role user is offered the surface", func(t *testing.T) {
		rec := httptest.NewRecorder()
		launcherFor(catalog).HandleLauncher(rec, requestAsUser(authz.RoleAdmin))
		body := decodeJSONBody[AdminNavLauncherResponse](t, rec)
		if !body.IsAdmin {
			t.Error("is_admin = false for a user holding the Admin role")
		}
		if body.CleanerStatus == "" {
			t.Error("cleaner status is hidden from a user who may reach the surface")
		}
	})

	t.Run("a user-role user is not, and is told why", func(t *testing.T) {
		rec := httptest.NewRecorder()
		launcherFor(catalog).HandleLauncher(rec, requestAsUser(authz.RoleUser))
		body := decodeJSONBody[AdminNavLauncherResponse](t, rec)
		if body.IsAdmin {
			t.Error("is_admin = true for a user whose role lacks admin.access")
		}
		// Operational status must not leak to someone who cannot reach the surface.
		if body.CleanerStatus != "" {
			t.Errorf("cleaner status = %q, want empty for a non-admin", body.CleanerStatus)
		}
		if body.Message == "" {
			t.Error("the response gives no reason, so the UI has nothing to show")
		}
	})

	t.Run("an unauthenticated caller is not an admin", func(t *testing.T) {
		rec := httptest.NewRecorder()
		launcherFor(catalog).HandleLauncher(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/nav/launcher", nil))
		if decodeJSONBody[AdminNavLauncherResponse](t, rec).IsAdmin {
			t.Error("is_admin = true with no identity in the request")
		}
	})

	t.Run("a role that is not in the catalog is not an admin", func(t *testing.T) {
		rec := httptest.NewRecorder()
		launcherFor(catalog).HandleLauncher(rec, requestAsUser("Ghost"))
		if decodeJSONBody[AdminNavLauncherResponse](t, rec).IsAdmin {
			t.Error("is_admin = true for a role the catalog does not contain — a dangling role_name must fail closed")
		}
	})
}

// TestLauncher_FailsClosedOnAnUnreadableCatalog. A role store that cannot be read must produce "not an
// admin", not "an admin by default" -- and not a 500 either, because the badge is cosmetic and the Chat
// surface should still render without it.
func TestLauncher_FailsClosedOnAnUnreadableCatalog(t *testing.T) {
	rec := httptest.NewRecorder()
	launcherFor(fakeRoles{err: errRoleStoreDown}).HandleLauncher(rec, requestAsUser(authz.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200: the badge is cosmetic and must not break the shell", rec.Code)
	}
	if decodeJSONBody[AdminNavLauncherResponse](t, rec).IsAdmin {
		t.Error("is_admin = true when the role catalog could not be read")
	}

	t.Run("a nil catalog likewise", func(t *testing.T) {
		rec := httptest.NewRecorder()
		launcherFor(nil).HandleLauncher(rec, requestAsUser(authz.RoleAdmin))
		if decodeJSONBody[AdminNavLauncherResponse](t, rec).IsAdmin {
			t.Error("is_admin = true with no role store at all")
		}
	})
}

func TestLauncher_RejectsNonGET(t *testing.T) {
	rec := httptest.NewRecorder()
	launcherFor(fullCatalog()).HandleLauncher(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/nav/launcher", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

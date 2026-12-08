// Package server tests that the admin + user-settings handlers are actually mounted (not swallowed by
// the "/" catch-all) and that the privileged routes fail closed through the full middleware stack.
// Regression for the audit finding that ~850 lines of handler code were unreachable.
//
// WHAT CHANGED WITH ADR-0017: these tests used to escalate with a passcode and harvest the resulting
// cookie. There is no escalation route any more -- the role is a property of the account -- so they sign
// in as a seeded user of the relevant role instead. The invariant under test is unchanged and slightly
// sharper: a route must be reachable by a role that carries its permission and refused for one that
// does not.
//
// CRITICALITY LEVEL: CRITICAL - proves the wiring + admin gate end-to-end.
package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"patronus/pkg/api"
)

// fromLoopback marks a request as coming from the local host — admin routes are loopback-only
// (withAdminNetworkGuard), so these tests must exercise the permission gate from a local source, not the
// httptest default 192.0.2.1.
func fromLoopback(req *http.Request) *http.Request {
	req.RemoteAddr = "127.0.0.1:12345"
	return req
}

// probeAdmin issues one GET as the given role and returns the status.
func probeAdmin(t *testing.T, role, path string) int {
	t.Helper()
	handler, cookie := signedInGateway(t, role)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, asUser(fromLoopback(httptest.NewRequest(http.MethodGet, path, nil)), cookie))
	return rec.Code
}

// TestAdminCleanerRouteIsMountedAndGatedByRole.
//
// The 404 check is the one that caught the original defect: a route that fell through to the catch-all
// was never wired at all, and a test asserting only "not 200" would have passed on it.
func TestAdminCleanerRouteIsMountedAndGatedByRole(t *testing.T) {
	const path = "/api/v1/admin/cleaner/status"

	if code := probeAdmin(t, userRole, path); code != http.StatusForbidden {
		if code == http.StatusNotFound {
			t.Fatal("admin cleaner route is not wired (fell through to catch-all)")
		}
		t.Fatalf("the User role must be refused cleaner status with 403, got %d", code)
	}
	if code := probeAdmin(t, adminRole, path); code != http.StatusOK {
		t.Fatalf("the Admin role should reach cleaner status (200), got %d", code)
	}
}

func TestRolesRouteIsMountedAndGatedByRole(t *testing.T) {
	const path = "/api/v1/admin/roles"

	if code := probeAdmin(t, userRole, path); code != http.StatusForbidden {
		if code == http.StatusNotFound {
			t.Fatal("roles route is not wired (fell through to catch-all)")
		}
		t.Fatalf("the User role must be refused the role catalog with 403, got %d", code)
	}
	if code := probeAdmin(t, adminRole, path); code != http.StatusOK {
		t.Fatalf("the Admin role should read the role catalog (200), got %d", code)
	}
}

// TestUsersRouteIsMountedAndGatedByRole covers the new directory endpoints, which are the ones that can
// grant somebody else admin access.
func TestUsersRouteIsMountedAndGatedByRole(t *testing.T) {
	const path = "/api/v1/admin/users"

	if code := probeAdmin(t, userRole, path); code != http.StatusForbidden {
		if code == http.StatusNotFound {
			t.Fatal("the user directory route is not wired (fell through to catch-all)")
		}
		t.Fatalf("the User role must be refused the directory with 403, got %d", code)
	}
	if code := probeAdmin(t, adminRole, path); code != http.StatusOK {
		t.Fatalf("the Admin role should read the directory (200), got %d", code)
	}
}

// TestAdminRoutesRejectNonLocalSource: the admin network guard is wired into the real middleware chain,
// so a LAN peer is 403'd BEFORE any identity or permission check.
//
// A SIGNED-IN ADMIN IS USED DELIBERATELY. If the request were anonymous, a 403 could just as easily be
// the identity gate answering, and the test would pass without the network guard ever firing. The
// strongest version of this assertion is "even a legitimate administrator cannot reach it from the LAN",
// because the surface hosts a real PTY.
func TestAdminRoutesRejectNonLocalSource(t *testing.T) {
	handler, cookie := signedInGateway(t, adminRole)
	for _, path := range []string{
		"/api/v1/admin/cleaner/status", "/api/v1/admin/shell/input",
		"/api/v1/admin/nav/launcher", "/api/v1/admin/users",
	} {
		req := asUser(httptest.NewRequest(http.MethodGet, path, nil), cookie)
		req.RemoteAddr = "192.168.1.77:5555" // a LAN peer, not loopback
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s from a LAN source must be 403 (loopback-only) even for an admin, got %d", path, rec.Code)
		}
		// And it must be the NETWORK guard that refused, not the permission check. The guard answers in
		// the httpx envelope with code admin_local_only; a different shape means it never fired.
		if code := envelopeCode(t, rec); code != "admin_local_only" {
			t.Fatalf("%s off-loopback was refused with code %q, want admin_local_only — the network guard did not fire", path, code)
		}
	}
}

// TestUserSettingsRouteIsMounted. FSE-facing: it needs a session but no admin permission, and it sits
// outside the admin network guard, so it is probed from the httptest default (non-loopback) peer.
func TestUserSettingsRouteIsMounted(t *testing.T) {
	handler, cookie := signedInGateway(t, userRole)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, asUser(httptest.NewRequest(http.MethodGet, "/api/v1/user/settings", nil), cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("user settings should be reachable by a signed-in FSE at 200, got %d", rec.Code)
	}
}

// envelopeCode reads the httpx error envelope's code, failing the test when the body is not one.
func envelopeCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := jsonUnmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not an httpx envelope: %v (%s)", err, rec.Body.String())
	}
	return body.Error.Code
}

var _ = api.AuthCookieName // keeps the api import honest if the helpers above move

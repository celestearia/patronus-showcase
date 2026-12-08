// Invariants over the DECLARED admin route table (adminRoutes in server.go). The table exists so these
// can be asserted at all: withAdminNetworkGuard keys off adminRoutePrefix, and http.ServeMux does not
// expose its registered patterns, so a route mounted at another spelling would bypass the guard on an
// RCE-capable surface with nothing but review to catch it.
//
// CRITICALITY LEVEL: CRITICAL - this is the admin surface's network boundary and its permission map.
package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"patronus/pkg/api"
	"patronus/pkg/authz"
	"patronus/pkg/config"
)

// wantAdminPermissions pins EVERY admin route to the exact permission that guards it.
//
// Why an exact golden map and not just "has some valid permission": the likeliest defect in a route
// refactor is a MIS-TRANSCRIBED permission, and a weaker assertion passes straight through it. Giving
// shell/input cleaner.run instead of admin.access would hand the PTY to anyone holding the cleaner
// permission, while every structural test still went green. "" means an auth entry point.
var wantAdminPermissions = map[string]authz.Permission{
	// The one entry point left. It REPORTS whether this user's role reaches the admin surface, so
	// gating it on admin.access would make it answer 403 instead of "no" and the Chat shell could never
	// decide whether to show the badge. /nav/escalate is gone: ADR-0017 deleted passcode elevation, so
	// there is nothing to escalate into.
	"/api/v1/admin/nav/launcher":            "",
	"/api/v1/admin/cleaner/status":          authz.PermCleanerRun,
	"/api/v1/admin/cleaner/corpus":          authz.PermCleanerRun,
	"/api/v1/admin/cleaner/reingest":        authz.PermCleanerRun,
	"/api/v1/admin/cleaner/reingest/status": authz.PermCleanerRun,
	"/api/v1/admin/cleaner/reingest/logs":   authz.PermCleanerRun,
	"/api/v1/admin/cleaner/salesforce":      authz.PermCleanerRun,
	"/api/v1/admin/cleaner/parse":           authz.PermCleanerRun,
	"/api/v1/admin/cleaner/batch":           authz.PermCleanerRun,
	// The only route that writes operator-supplied BYTES to disk. cleaner.run, same as its siblings: it puts
	// documents where the cleaner reads them, which is the first half of the same job.
	"/api/v1/admin/cleaner/upload": authz.PermCleanerRun,
	// Browsing lists directories the cleaner may read, so it is gated by the same permission as running it.
	"/api/v1/admin/cleaner/browse": authz.PermCleanerRun,
	"/api/v1/admin/shell/stream":   authz.PermAdminAccess,
	"/api/v1/admin/shell/input":    authz.PermAdminAccess,
	"/api/v1/admin/shell/resize":   authz.PermAdminAccess,
	"/api/v1/admin/db":             authz.PermAdminAccess,
	// The corpus registry decides what every answer is grounded in, so it sits on corpus.manage rather than
	// the broad admin.access: reading which corpus serves is a corpus concern, not general admin.
	"/api/v1/admin/corpora": authz.PermCorpusManage,
	// Sources decide what the corpus is built FROM, so they sit beside the registry on corpus.manage.
	// Activation directs the gateway to fetch from a remote host, which is why it is not a read-only perm.
	"/api/v1/admin/sources":          authz.PermCorpusManage,
	"/api/v1/admin/sources/activate": authz.PermCorpusManage,
	// Storage decides where documents are READ from and WRITTEN to, which is the same question as what the
	// corpus is built from — so it sits with the corpus permissions rather than earning a new one.
	"/api/v1/admin/storage":        authz.PermCorpusManage,
	"/api/v1/admin/storage/add":    authz.PermCorpusManage,
	"/api/v1/admin/storage/remove": authz.PermCorpusManage,
	"/api/v1/admin/models":         authz.PermAdminAccess,
	"/api/v1/admin/settings":       authz.PermSettingsInstance,
	"/api/v1/admin/settings/set":   authz.PermSettingsInstance,
	"/api/v1/admin/settings/reset": authz.PermSettingsInstance,
	"/api/v1/admin/roles":          authz.PermRolesManage,
	"/api/v1/admin/roles/create":   authz.PermRolesManage,
	"/api/v1/admin/roles/update":   authz.PermRolesManage,
	"/api/v1/admin/roles/delete":   authz.PermRolesManage,
	// The user directory. roles.manage rather than a new permission: assigning a role IS managing roles,
	// and these routes can grant somebody else admin access, so they belong with the catalog that
	// defines it rather than on the broader admin.access.
	"/api/v1/admin/users":               authz.PermRolesManage,
	"/api/v1/admin/users/create":        authz.PermRolesManage,
	"/api/v1/admin/users/{id}/update":   authz.PermRolesManage,
	"/api/v1/admin/users/{id}/password": authz.PermRolesManage,
	"/api/v1/admin/users/{id}/delete":   authz.PermRolesManage,
}

// expectedEntryPoints are the ONLY admin routes allowed to carry no permission. Pinned by name so a
// future route cannot quietly join them.
//
// There is exactly one now, and it is not an escalation path -- it reports a decision. Note what it
// still is NOT exempt from: every route in this table, entry point included, is network-guarded and
// wrapped in RequireUser, which TestEveryAdminRouteRequiresASignedInUser asserts.
var expectedEntryPoints = map[string]bool{
	"/api/v1/admin/nav/launcher": true,
}

// declaredAdminRoutes returns the table, refusing to proceed if it has shrunk. A table-driven invariant
// test passes VACUOUSLY on an empty slice, so the likeliest way to silently disable every assertion in
// this file is adminRoutes losing its entries.
func declaredAdminRoutes(t *testing.T) []adminRoute {
	t.Helper()
	routes := adminRoutes(config.Config{}, config.Config{}, api.NewPermissionResolver(nil), nil)
	if len(routes) < len(wantAdminPermissions) {
		t.Fatalf("adminRoutes returned %d routes, want >= %d - the table shrank, so every invariant here is vacuous",
			len(routes), len(wantAdminPermissions))
	}
	return routes
}

// requestMethod is the method to probe a route with: its own when scoped, else GET. Without this, a
// method-scoped route would be routed to the catch-all and answer 404 instead of the 403 under test.
func requestMethod(route adminRoute) string {
	if route.Method == "" {
		return http.MethodGet
	}
	return route.Method
}

func TestEveryAdminRouteIsBehindTheNetworkGuard(t *testing.T) {
	for _, route := range declaredAdminRoutes(t) {
		// Checked on Path, not pattern(): the guard reads request.URL.Path, and a method-scoped pattern
		// ("PATCH /api/v1/admin/...") legitimately does not start with the prefix.
		if !strings.HasPrefix(route.Path, adminRoutePrefix) {
			t.Errorf("admin route %q is NOT under %q, so withAdminNetworkGuard will never see it",
				route.Path, adminRoutePrefix)
		}
		if route.Handler == nil {
			t.Errorf("admin route %q has a nil handler", route.Path)
		}
	}
}

// TestEveryAdminRouteKeepsItsExactPermission is the security-critical one: it compares the live table
// against wantAdminPermissions in BOTH directions, so a swapped permission, an added route, and a
// removed route each fail by name.
func TestEveryAdminRouteKeepsItsExactPermission(t *testing.T) {
	routes := declaredAdminRoutes(t)
	seen := make(map[string]bool, len(routes))
	for _, route := range routes {
		want, known := wantAdminPermissions[route.Path]
		if !known {
			t.Errorf("admin route %q is not in wantAdminPermissions - a NEW admin route must be pinned to a "+
				"permission here deliberately, not inherited by accident", route.Path)
			continue
		}
		seen[route.Path] = true
		if route.Perm != want {
			t.Errorf("admin route %q is guarded by %q, want %q", route.Path, route.Perm, want)
		}
	}
	for path := range wantAdminPermissions {
		if !seen[path] {
			t.Errorf("admin route %q is pinned here but NO LONGER MOUNTED - it is either unreachable or moved",
				path)
		}
	}
}

// TestAdminRouteTableHasNoDuplicateRegistrations catches the failure the table shape invites: two entries
// that register the same pattern. ServeMux PANICS on that, so it would take the gateway down at boot, and
// the panic names only the pattern. Note the key is pattern(), not Path: GET and PATCH on one path are two
// legitimate registrations.
func TestAdminRouteTableHasNoDuplicateRegistrations(t *testing.T) {
	seen := map[string]bool{}
	for _, route := range declaredAdminRoutes(t) {
		if seen[route.pattern()] {
			t.Errorf("duplicate admin registration %q - ServeMux would panic at boot", route.pattern())
		}
		seen[route.pattern()] = true
	}
}

// TestOnlyNavRoutesSkipThePermissionCheck pins the permission-free set. An empty Perm is deliberate for
// the two auth entry points and a hole anywhere else, so it must not be reachable by forgetting a field.
func TestOnlyNavRoutesSkipThePermissionCheck(t *testing.T) {
	for _, route := range declaredAdminRoutes(t) {
		switch {
		case route.Perm == "" && !expectedEntryPoints[route.Path]:
			t.Errorf("admin route %q carries NO permission but is not a known auth entry point", route.Path)
		case route.Perm != "" && expectedEntryPoints[route.Path]:
			t.Errorf("entry point %q now requires %q - escalation would be impossible", route.Path, route.Perm)
		case route.Perm != "" && !authz.ValidPermission(route.Perm):
			t.Errorf("admin route %q requires %q, which is not in the permission catalog (so it always denies)",
				route.Path, route.Perm)
		}
	}
}

// TestEveryAdminRouteIsRefusedFromARemoteAddress is the behavioural twin of the prefix check: it drives
// the REAL middleware stack, so it holds even if the prefix constant and the paths are edited together. A
// non-loopback source is refused before any handler runs - which is also what keeps this test from opening
// a PTY when it probes the shell routes.
func TestEveryAdminRouteIsRefusedFromARemoteAddress(t *testing.T) {
	handler := NewWithRuntime(testConfig(t), api.UnavailableChatRuntime{})
	for _, route := range declaredAdminRoutes(t) {
		request := httptest.NewRequest(requestMethod(route), route.Path, nil)
		request.RemoteAddr = "192.168.1.50:4444" // a LAN peer, with no trusted CIDR configured
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != http.StatusForbidden {
			t.Errorf("%s from a LAN address: code=%d, want 403", route.Path, recorder.Code)
			continue
		}
		var body struct {
			Error struct{ Code string } `json:"error"`
		}
		// A 403 alone is not enough: RequirePermission also 403s, with a DIFFERENT body
		// ({"ok":false,"error":"<string>"} rather than the httpx envelope). A body that does not parse as
		// the envelope therefore means the refusal came from the permission check and the NETWORK GUARD
		// NEVER FIRED - exactly the hole this test exists to catch.
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Errorf("%s: the 403 did not come from the network guard (body is not the httpx envelope: %v) - "+
				"the route is only as safe as the role store", route.Path, err)
			continue
		}
		if body.Error.Code != "admin_local_only" {
			t.Errorf("%s: 403 code=%q, want \"admin_local_only\" (the network guard, not the permission check)",
				route.Path, body.Error.Code)
		}
	}
}

// TestEveryAdminRouteRequiresASignedInUser covers the second layer from loopback, where the network
// guard passes.
//
// THIS IS WHAT MAKES "the auth screen gates the whole app" AN INVARIANT RATHER THAN AN INTENTION. A
// route mounted outside registerAdminAndUserRoutes' single composition loop -- or composed as
// RequirePermission(RequireUser(h)) instead of the other way round -- would answer something other than
// 401 here, and nothing else in the suite would notice.
//
// 401, not 403: with no store there is no session either, and "sign in" and "ask your admin" are
// different instructions. Before ADR-0017 this test wanted 403 for the same request, because the only
// thing that could refuse was the permission check. Entry points are NOT exempt -- they skip the
// permission check, not the identity check.
func TestEveryAdminRouteRequiresASignedInUser(t *testing.T) {
	handler := buildHandler(config.Config{}, config.Config{}, api.UnavailableChatRuntime{}, nil, nil)
	for _, route := range declaredAdminRoutes(t) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, fromLoopback(httptest.NewRequest(requestMethod(route), route.Path, nil)))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s from loopback with no session: code=%d, want 401 — this route does not require a signed-in user",
				route.Path, recorder.Code)
		}
	}
}

// TestChatAndUserRoutesRequireASignedInUser is the same sweep over the routes that are easiest to leave
// behind.
//
// ADR-0017 decision 1 was "the auth screen gates the WHOLE app, Chat included", and the most likely way
// that lands half-done is the admin surface being gated while chat, the document proxy and the FSE's own
// settings stay open. /api/document in particular would let an unauthenticated caller read a cited
// corpus document by guessing a doc id.
func TestChatAndUserRoutesRequireASignedInUser(t *testing.T) {
	handler := buildHandler(config.Config{}, config.Config{}, api.UnavailableChatRuntime{}, nil, nil)
	for _, probe := range []struct{ method, path string }{
		{http.MethodPost, "/api/chat"},
		{http.MethodPost, "/api/chat/sessions"},
		{http.MethodGet, "/api/chat/sessions"},
		{http.MethodGet, "/api/chat/sessions/s1"},
		{http.MethodGet, "/api/chat/sessions/s1/messages"},
		{http.MethodPost, "/api/chat/sessions/s1/dismiss-notice"},
		{http.MethodDelete, "/api/chat/sessions/s1"},
		{http.MethodPost, "/api/chat/sessions/s1/archive"},
		{http.MethodPost, "/api/entity"},
		{http.MethodGet, "/api/asset"},
		{http.MethodGet, "/api/document"},
		{http.MethodGet, "/api/v1/user/settings"},
		{http.MethodPost, "/api/v1/user/cache/purge"},
		{http.MethodPost, "/api/v1/user/threads/bulk"},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, fromLoopback(httptest.NewRequest(probe.method, probe.path, nil)))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with no session: code=%d, want 401", probe.method, probe.path, recorder.Code)
		}
	}
}

// TestAuthRoutesAreReachableWithoutASession is the other half of the same invariant: the four auth
// routes must NOT require what they exist to create.
//
// They must also stay OUT of the /api/v1/admin/ tree, or admin_guard.go would refuse them from any
// non-loopback address -- which would mean `make SERVE-LAN` could serve the app over the LAN and nobody
// could sign in to it. The request here deliberately comes from a NON-loopback peer.
func TestAuthRoutesAreReachableWithoutASession(t *testing.T) {
	handler := buildHandler(config.Config{}, config.Config{}, api.UnavailableChatRuntime{}, nil, nil)
	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/auth/session"},
		{http.MethodPost, "/api/v1/auth/login"},
		{http.MethodPost, "/api/v1/auth/logout"},
		{http.MethodPost, "/api/v1/auth/claim"},
	} {
		recorder := httptest.NewRecorder()
		// httptest's default peer is 192.0.2.1 — deliberately NOT loopback here.
		handler.ServeHTTP(recorder, httptest.NewRequest(probe.method, probe.path, nil))
		if recorder.Code == http.StatusUnauthorized {
			t.Errorf("%s %s returned 401 — an auth route cannot require the session it issues", probe.method, probe.path)
		}
		if recorder.Code == http.StatusForbidden {
			t.Errorf("%s %s returned 403 off-loopback — it has been mounted under the admin network guard, so the LAN could never sign in",
				probe.method, probe.path)
		}
		if recorder.Code == http.StatusNotFound {
			t.Errorf("%s %s is not mounted at all", probe.method, probe.path)
		}
	}
}

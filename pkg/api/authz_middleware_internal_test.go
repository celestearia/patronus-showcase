// Package api — the permission gate.
//
// BUSINESS PURPOSE: this file replaces a suite that tested elevation -- "does re-entering the passcode
// grant this?" -- with one that tests the seam ADR-0017 took: a role read off the authenticated user.
// The two most valuable tests here are the ones that assert the gate denies when it has NOTHING to go
// on, because those are the cases a plausible refactor gets wrong in the direction that grants access.
//
// CRITICALITY LEVEL: CRITICAL - every privileged route runs through RequirePermission.
package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"patronus/pkg/authz"
	"patronus/pkg/httpx"
)

// guard wraps a handler that records whether it ran.
func guard(resolver *PermissionResolver, perm authz.Permission) (http.HandlerFunc, *bool) {
	ran := false
	return resolver.RequirePermission(perm, func(w http.ResponseWriter, _ *http.Request) {
		ran = true
		w.WriteHeader(http.StatusOK)
	}), &ran
}

// TestRequirePermission_DeniesWhenRequireUserDidNotRun is the ordering invariant, and the single most
// important test in this file.
//
// RequireUser must be composed OUTSIDE RequirePermission. If somebody wires them the other way round,
// or forgets RequireUser entirely, this gate sees no user in the context. The tempting reading -- treat
// that as the default User role -- would hand an anonymous caller every permission the User role
// carries, and every structural route test would still be green while it happened.
func TestRequirePermission_DeniesWhenRequireUserDidNotRun(t *testing.T) {
	resolver := NewPermissionResolver(fullCatalog())
	// chat.use is deliberately the permission under test: it is one the User role DOES hold, so a
	// "default to User" implementation would pass this and only this kind of case.
	handler, ran := guard(resolver, authz.PermChatUse)

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/chat", nil))

	if *ran {
		t.Error("the handler RAN for a request with no authenticated user")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 — no identity is a sign-in problem, not a role problem", rec.Code)
	}
	if code := denialCode(t, rec); code != DenialUnauthenticated {
		t.Errorf("code = %q, want %q", code, DenialUnauthenticated)
	}
}

// TestRequirePermission_DeniesEveryUnresolvableRole collects the fail-closed cases. Each one is a
// plausible production state, and each must deny.
func TestRequirePermission_DeniesEveryUnresolvableRole(t *testing.T) {
	for _, tc := range []struct {
		name     string
		roles    RoleReader
		roleName string
	}{
		{"no role store at all", nil, authz.RoleAdmin},
		{"the role store cannot be read", fakeRoles{err: errRoleStoreDown}, authz.RoleAdmin},
		{"the role is not in the catalog", fullCatalog(), "Ghost"},
		{"the user's role_name is empty", fullCatalog(), ""},
		{"the role exists but lacks the permission", fullCatalog(), authz.RoleUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver := NewPermissionResolver(tc.roles)
			handler, ran := guard(resolver, authz.PermAdminAccess)
			rec := httptest.NewRecorder()
			handler(rec, requestAsUser(tc.roleName))

			if *ran {
				t.Error("the handler ran despite an unresolvable or insufficient role")
			}
			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403", rec.Code)
			}
			if code := denialCode(t, rec); code != DenialPermissionDenied {
				t.Errorf("code = %q, want %q", code, DenialPermissionDenied)
			}
		})
	}
}

// TestRequirePermission_AdmitsAUserWhoseRoleCarriesThePermission is the positive case. Without it every
// assertion above could be satisfied by a gate that denies unconditionally.
func TestRequirePermission_AdmitsAUserWhoseRoleCarriesThePermission(t *testing.T) {
	resolver := NewPermissionResolver(fullCatalog())
	for _, tc := range []struct {
		role string
		perm authz.Permission
	}{
		{authz.RoleAdmin, authz.PermAdminAccess},
		{authz.RoleAdmin, authz.PermRolesManage},
		{authz.RoleUser, authz.PermChatUse},
		{authz.RoleUser, authz.PermEntityDisclose},
		{authz.RoleUser, authz.PermSettingsManage},
	} {
		t.Run(tc.role+"/"+string(tc.perm), func(t *testing.T) {
			handler, ran := guard(resolver, tc.perm)
			rec := httptest.NewRecorder()
			handler(rec, requestAsUser(tc.role))
			if !*ran {
				t.Errorf("the handler did NOT run for %s holding %s (status %d)", tc.role, tc.perm, rec.Code)
			}
		})
	}
}

// TestRequirePermission_TheUserRoleDoesNotReachTheAdminSurface states the boundary the whole admin
// plane rests on, in the one direction that matters.
func TestRequirePermission_TheUserRoleDoesNotReachTheAdminSurface(t *testing.T) {
	resolver := NewPermissionResolver(fullCatalog())
	for _, perm := range []authz.Permission{
		authz.PermAdminAccess, authz.PermCleanerRun, authz.PermRolesManage,
		authz.PermCorpusManage, authz.PermSettingsInstance,
	} {
		handler, ran := guard(resolver, perm)
		rec := httptest.NewRecorder()
		handler(rec, requestAsUser(authz.RoleUser))
		if *ran {
			t.Errorf("the User role reached %s", perm)
		}
	}
}

// TestCan_IsTheSameDecisionTheGateMakes. The launcher calls Can directly to decide whether to show the
// Admin badge, so the two must not be able to disagree -- a badge computed from a different rule than
// the guard is a badge that eventually offers a door that 403s.
func TestCan_IsTheSameDecisionTheGateMakes(t *testing.T) {
	resolver := NewPermissionResolver(fullCatalog())
	ctx := context.Background()
	for _, tc := range []struct {
		role string
		perm authz.Permission
	}{
		{authz.RoleAdmin, authz.PermAdminAccess},
		{authz.RoleUser, authz.PermAdminAccess},
		{authz.RoleUser, authz.PermChatUse},
		{"Ghost", authz.PermChatUse},
		{"", authz.PermChatUse},
	} {
		want := resolver.Can(ctx, tc.role, tc.perm)
		handler, ran := guard(resolver, tc.perm)
		handler(httptest.NewRecorder(), requestAsUser(tc.role))
		if *ran != want {
			t.Errorf("Can(%q, %s) = %v but the gate %s", tc.role, tc.perm, want,
				map[bool]string{true: "admitted", false: "denied"}[*ran])
		}
	}
}

// TestRequirePermission_HammeredConcurrently. The resolver is shared across every in-flight request, so
// it is read from many goroutines at once; this is what keeps it free of mutable state.
func TestRequirePermission_HammeredConcurrently(t *testing.T) {
	resolver := NewPermissionResolver(fullCatalog())
	var wg sync.WaitGroup
	bad := make(chan string, 64)
	for i := range 16 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			role := authz.RoleUser
			perm := authz.PermChatUse
			wantRun := true
			if n%2 == 0 {
				role, perm, wantRun = authz.RoleUser, authz.PermAdminAccess, false
			}
			for range 25 {
				handler, ran := guard(resolver, perm)
				handler(httptest.NewRecorder(), requestAsUser(role))
				if *ran != wantRun {
					bad <- "concurrent decision disagreed with the sequential one"
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(bad)
	for msg := range bad {
		t.Error(msg)
	}
}

// denialCode reads the error envelope's code. The envelope shape matters as much as the status: the
// admin network guard's test asserts the same shape, because a 403 in a DIFFERENT shape means a
// different guard fired than the one under test.
func denialCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	body := decodeJSONBody[httpx.ErrorEnvelope](t, rec)
	if strings.TrimSpace(body.Error.Message) == "" {
		t.Error("the denial carries no message, so a surface has nothing to show")
	}
	if strings.TrimSpace(body.Error.SafeNextAction) == "" {
		t.Error("the denial carries no next action, so the person is told no and nothing else")
	}
	return body.Error.Code
}

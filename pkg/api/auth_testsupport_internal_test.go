package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"patronus/pkg/authz"
	"patronus/pkg/storage"
)

// These helpers are in an INTERNAL test (package api) rather than the external api_test package, which
// is a deliberate choice and the same one pkg/api already makes for admin_cleaner_upload: the user is
// carried in the request context under an unexported key, and the alternative to a white-box test is
// exporting a test-only seam from production code. The house rule is that a *_internal_test.go file is
// how you reach inside, not that production code grows a door for tests.

// requestAsUser builds a GET request carrying an authenticated user with the given role.
func requestAsUser(roleName string) *http.Request {
	return requestAsUserFull(storage.AuthSession{
		UserID:      "usr_0123456789abcdef0123456789abcdef",
		RoleName:    roleName,
		DisplayName: "Test Person",
		Email:       "test@example.test",
		ExpiresAt:   time.Now().Add(time.Hour),
	})
}

// requestAsUserFull builds a request carrying an exact session, for the cases where the id or the
// expiry matter.
func requestAsUserFull(session storage.AuthSession) *http.Request {
	return withUser(httptest.NewRequest(http.MethodGet, "/", nil), session)
}

// fakeRoles is a role catalog with no database behind it.
type fakeRoles struct {
	roles map[string]authz.Role
	err   error
}

func (f fakeRoles) GetRole(_ context.Context, name string) (authz.Role, error) {
	if f.err != nil {
		return authz.Role{}, f.err
	}
	role, ok := f.roles[name]
	if !ok {
		return authz.Role{}, storage.ErrRoleNotFound
	}
	return role, nil
}

// fullCatalog is the built-in pair, as ensureDefaultRoles seeds them.
func fullCatalog() fakeRoles {
	return fakeRoles{roles: map[string]authz.Role{
		authz.RoleAdmin: {Name: authz.RoleAdmin, Permissions: authz.AllPermissions, Builtin: true},
		authz.RoleUser: {Name: authz.RoleUser, Builtin: true, Permissions: []authz.Permission{
			authz.PermChatUse, authz.PermEntityDisclose, authz.PermSettingsManage,
		}},
	}}
}

var errRoleStoreDown = errors.New("role store unavailable")

// decodeJSONBody is a small reader for the assertions below.
func decodeJSONBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
	}
	return body
}

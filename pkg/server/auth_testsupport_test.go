package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"patronus/pkg/api"
	"patronus/pkg/authz"
	"patronus/pkg/config"
	"patronus/pkg/storage"
)

// Identity for the full-stack tests in this package.
//
// Before ADR-0017 a request needed no identity at all, or at most an escalation POST to pick up an
// elevated cookie. Now every route but /healthz and /api/v1/auth/* needs a signed-in user, so these
// helpers exist to produce one.
//
// THEY SEED THE STORE DIRECTLY RATHER THAN SIGNING IN THROUGH THE HTTP SURFACE, for a measured reason:
// a real login spends one PBKDF2 derivation, which is ~1.2s under the race detector, and these tests
// would then pay that for every case. The session they create is a genuine auth_sessions row resolved
// by the real gate on the real middleware stack, so what is skipped is the password check -- which
// pkg/auth and pkg/api test directly -- and not the authentication path.

// authTestToken is shape-valid, so the gate's pre-filter lets it reach the store.
const authTestToken = "pas_" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// signedInGateway builds the full handler over a fresh store and returns it with a cookie for a user
// holding the given role.
//
// The store is opened TWICE on purpose: once inside NewWithRuntime, which owns the handler's connection,
// and once here to seed the row. Both point at the same file, and WAL plus the DSN's busy_timeout make
// that safe -- which is itself worth knowing, because it is the same arrangement an operator gets when
// the TUI and the gateway are both running.
func signedInGateway(t *testing.T, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	cfg := testConfig(t)
	return signedInGatewayWithConfig(t, cfg, role)
}

func signedInGatewayWithConfig(t *testing.T, cfg config.Config, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	handler := NewWithRuntime(cfg, api.UnavailableChatRuntime{})
	return handler, seedSessionCookie(t, cfg.SQLitePath, role, authTestToken)
}

// seedSessionCookie creates a user with the given role plus a live session, and returns its cookie.
func seedSessionCookie(t *testing.T, sqlitePath, role, token string) *http.Cookie {
	t.Helper()
	store, err := storage.OpenSQLiteChatSessionStore(sqlitePath)
	if err != nil {
		t.Fatalf("open store to seed a session: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	user, err := store.CreateUser(ctx, storage.CreateUserInput{
		Email:       "seeded-" + role + "@example.test",
		DisplayName: "Seeded " + role,
		RoleName:    role,
		// A shape-valid PBKDF2 hash of a password no test knows. These tests never sign in with a
		// password, and deriving a real one would cost a second apiece under -race.
		PasswordHash: "$pbkdf2-sha256$i=600000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	})
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	// No NetworkID: a seeded session records no network, which LookupAuthSession treats as "nothing to
	// compare" and admits from anywhere. That is what these route tests want -- they are about routing
	// and permissions, and should not go red because the machine running them has a different IP today.
	if _, err := store.CreateAuthSession(ctx, storage.NewSessionInput{
		UserID: user.ID, Token: token, Now: time.Now().UTC(), Lifetime: storage.NoTimeExpiry,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	return &http.Cookie{Name: api.AuthCookieName, Value: token}
}

// asUser stamps a request with a session cookie. Combines with fromLoopback for admin routes.
func asUser(req *http.Request, cookie *http.Cookie) *http.Request {
	req.AddCookie(cookie)
	return req
}

// adminRole / userRole name the built-in roles these helpers take.
var (
	adminRole = authz.RoleAdmin
	userRole  = authz.RoleUser
)

// jsonUnmarshal is a thin alias so the assertion helpers read without an import in every file.
func jsonUnmarshal(data []byte, target any) error { return json.Unmarshal(data, target) }

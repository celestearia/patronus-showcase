package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"patronus/pkg/authz"
	"patronus/pkg/storage"
)

// TestLogin_BindsTheSessionToTheNetworkItWasOpenedFrom is the end of the wire for this feature: the
// fingerprint is taken at sign-in, stored, and compared on every later request.
//
// IT IS AN HTTP TEST, NOT A STORE TEST, deliberately. pkg/storage already proves the comparison is
// right; what no store test can prove is that pkg/api actually TAKES the fingerprint and passes it
// down. A startSession that computed the value and dropped it, or a RequireUser that looked it up with
// an empty string, would leave every storage test green and the feature entirely absent.
func TestLogin_BindsTheSessionToTheNetworkItWasOpenedFrom(t *testing.T) {
	const siteA = "192.168.1.0/24"
	const siteB = "10.20.30.0/24"

	fixture := newAuthFixture(t, "")
	user := fixture.seed(t, "mover@example.test", authz.RoleUser, storage.UserStatusActive)
	fixture.network = siteA

	login := postAuthJSON(t, fixture.handler.HandleLogin, "/api/v1/auth/login",
		loginRequest{Identifier: "mover@example.test", Password: goodPassword})
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d, want 200", login.Code)
	}
	var token string
	for _, cookie := range login.Result().Cookies() {
		if cookie.Name == AuthCookieName {
			token = cookie.Value
		}
	}
	if token == "" {
		t.Fatal("login issued no session cookie")
	}

	// The network reached the row. Read through the store rather than trusting the response, because
	// the response says nothing about it.
	resolved, err := fixture.store.LookupAuthSession(context.Background(), token, time.Now().UTC(), siteA)
	if err != nil || resolved.UserID != user.ID {
		t.Fatalf("the session does not resolve from the network it was opened on: %+v err=%v", resolved, err)
	}

	// A guarded handler, so this exercises the real gate rather than the store directly.
	guarded := fixture.gate.RequireUser(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	call := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/user/settings", nil)
		req.AddCookie(&http.Cookie{Name: AuthCookieName, Value: token})
		rec := httptest.NewRecorder()
		guarded(rec, req)
		return rec.Code
	}

	if code := call(); code != http.StatusNoContent {
		t.Fatalf("a request from the same network = %d, want 204 — the session must survive ordinary work", code)
	}

	fixture.network = siteB
	if code := call(); code != http.StatusUnauthorized {
		t.Errorf("a request after moving network = %d, want 401 — the session was not bound to its network", code)
	}

	// Back where it started, before any sweep: working again. The lookup refuses, it does not revoke.
	fixture.network = siteA
	if code := call(); code != http.StatusNoContent {
		t.Errorf("a request back on the original network = %d, want 204 — the gate must not revoke on read", code)
	}

	// The case that decides whether a dropped Wi-Fi signal signs an FSE out mid-job. An unreadable
	// routing table is "no change detected", never "a different network".
	fixture.network = ""
	if code := call(); code != http.StatusNoContent {
		t.Errorf("a request with an undeterminable network = %d, want 204 — a failed probe must not "+
			"log anybody out", code)
	}
}

// TestAuthGate_NetworkProbeIsNilSafe. The probe is a function field, so the zero AuthGate and a gate
// built without one both have a nil there, and the first authenticated request would panic on it.
// A panicking gate is strictly worse than one that cannot detect a move.
func TestAuthGate_NetworkProbeIsNilSafe(t *testing.T) {
	bare := &AuthGate{}
	if got := bare.currentNetwork(); got != "" {
		t.Errorf("currentNetwork() = %q on a zero gate, want \"\"", got)
	}
	var absent *AuthGate
	if got := absent.currentNetwork(); got != "" {
		t.Errorf("currentNetwork() = %q on a nil gate, want \"\"", got)
	}
	// WithNetworkProbe must refuse to install a nil, or a test helper calling it with a nil would
	// reintroduce the panic it exists to prevent.
	gate := NewAuthGate(nil, false).WithNetworkProbe(func() string { return "10.0.0.0/24" })
	gate.WithNetworkProbe(nil)
	if got := gate.currentNetwork(); got != "10.0.0.0/24" {
		t.Errorf("currentNetwork() = %q after WithNetworkProbe(nil), want the previous probe's value", got)
	}
	if absent.WithNetworkProbe(func() string { return "x" }) != nil {
		t.Error("WithNetworkProbe on a nil gate must stay nil rather than materialise one")
	}
}

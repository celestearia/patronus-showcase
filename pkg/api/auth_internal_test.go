// Package api — the four auth routes.
//
// BUSINESS PURPOSE: this is where a password becomes a session, so the tests here are about the failure
// directions rather than the happy path. The most valuable ones are the two that assert an ABSENCE of
// signal: that unknown-email and wrong-password are indistinguishable in body and in time.
//
// CRITICALITY: CRITICAL.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"patronus/pkg/httpx"
	"slices"
	"strings"
	"testing"
	"time"

	"patronus/pkg/auth"
	"patronus/pkg/authz"
	"patronus/pkg/storage"
)

const (
	testPasscode = "operator-passcode"
	goodPassword = "a-sufficiently-long-password"
)

// authFixture is a handler over a real store, plus the store itself for seeding and assertions.
type authFixture struct {
	handler *AuthHandler
	store   *storage.SQLiteChatSessionStore
	gate    *AuthGate
	// network is what the fixture's probe reports. Assign to it to move the machine between networks;
	// see TestLogin_BindsTheSessionToTheNetworkItWasOpenedFrom.
	network string
}

func newAuthFixture(t *testing.T, passcode string) *authFixture {
	t.Helper()
	store, err := storage.OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "auth.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fixture := &authFixture{store: store, network: "198.51.100.0/24"}
	// A FIXED PROBE, NOT netid.Current. Without this every test in this file would record whatever
	// network the machine running it happens to be on, which is both an untestable moving target and a
	// suite that goes red on a laptop with no route. The default is a TEST-NET-2 prefix so it cannot
	// collide with a real one if the override is ever forgotten.
	gate := NewAuthGate(store, false).WithNetworkProbe(func() string { return fixture.network })
	fixture.gate = gate
	fixture.handler = NewAuthHandler(gate, store, NewClaimPasscode(passcode))
	return fixture
}

// seed creates an account with a REAL hash of goodPassword. It is the only place these tests pay the
// key-derivation cost on the write side, so it is called once per test that needs an account.
func (f *authFixture) seed(t *testing.T, email, role, status string) storage.User {
	t.Helper()
	hash, err := auth.HashPassword(goodPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	user, err := f.store.CreateUser(context.Background(), storage.CreateUserInput{
		Email: email, DisplayName: "Seeded", RoleName: role, PasswordHash: hash,
	})
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if status != storage.UserStatusActive {
		if _, err := f.store.UpdateUser(context.Background(), user.ID, storage.UpdateUserInput{
			DisplayName: "Seeded", RoleName: role, Status: status,
		}, authz.RoleAdmin); err != nil {
			t.Fatalf("set status: %v", err)
		}
	}
	return user
}

func postAuthJSON(t *testing.T, h http.HandlerFunc, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
	return rec
}

// TestLogin_UnknownEmailAndWrongPasswordAreIndistinguishable is the account-enumeration guard.
//
// It compares the response BYTE FOR BYTE (modulo the request id) as well as the status, because a
// difference in wording is as good an oracle as a difference in code.
func TestLogin_UnknownEmailAndWrongPasswordAreIndistinguishable(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	f.seed(t, "known@example.test", authz.RoleUser, storage.UserStatusActive)
	f.seed(t, "suspended@example.test", authz.RoleUser, storage.UserStatusSuspended)

	// The one case that must succeed, so the comparisons below are not satisfied by a handler that
	// refuses everything.
	if rec := postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
		loginRequest{Identifier: "known@example.test", Password: goodPassword}); rec.Code != http.StatusOK {
		t.Fatalf("a correct sign-in was refused: %d %s", rec.Code, rec.Body.String())
	}

	var canonical string
	for _, tc := range []struct{ name, email, password string }{
		{"unknown email", "nobody@example.test", goodPassword},
		{"wrong password for a real account", "known@example.test", "wrong-but-long-enough"},
		{"suspended account, correct password", "suspended@example.test", goodPassword},
		{"malformed email", "not-an-email", goodPassword},
		{"empty email", "", goodPassword},
		{"empty password", "known@example.test", ""},
		{"password below the floor", "known@example.test", "short"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
				loginRequest{Identifier: tc.email, Password: tc.password})
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if cookies := rec.Result().Cookies(); len(cookies) != 0 {
				t.Errorf("a failed sign-in issued %d cookie(s)", len(cookies))
			}
			body := scrubID(t, rec.Body.Bytes())
			if canonical == "" {
				canonical = body
			} else if body != canonical {
				t.Errorf("this refusal differs from the others:\n got %s\nwant %s", body, canonical)
			}
		})
	}
}

// TestLogin_TheDominantTimingTermIsEqualised.
//
// An unknown email that returned before any key derivation would be a ~1000x faster answer than a wrong
// password -- measurable over a LAN from a handful of samples, no statistics required. The decoy hash is
// what closes that, and this is the test that notices if someone "optimises" the early return back in.
//
// THE TOLERANCE IS DELIBERATELY LOOSE and the sample count small. One derivation costs over a second
// under the race detector, so a 20-sample comparison would add a minute to the suite; the gap being
// caught is three orders of magnitude, so 3 samples and a 4x band separate it with room to spare. This
// is "the dominant term is equalised", not "constant time" -- the index hit-vs-miss still differs by
// microseconds, which no deployment can measure through network jitter.
func TestLogin_TheDominantTimingTermIsEqualised(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	f.seed(t, "known@example.test", authz.RoleUser, storage.UserStatusActive)

	measure := func(email, password string) time.Duration {
		samples := make([]time.Duration, 0, 3)
		for range 3 {
			start := time.Now()
			postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
				loginRequest{Identifier: email, Password: password})
			samples = append(samples, time.Since(start))
		}
		slices.Sort(samples)
		return samples[1] // the median of three
	}

	wrongPassword := measure("known@example.test", "wrong-but-long-enough")
	unknownEmail := measure("nobody@example.test", "wrong-but-long-enough")

	if wrongPassword <= 0 || unknownEmail <= 0 {
		t.Fatal("could not measure either path")
	}
	ratio := float64(wrongPassword) / float64(unknownEmail)
	if ratio > 4 || ratio < 0.25 {
		t.Errorf("wrong-password took %s and unknown-email took %s (ratio %.1fx) — one path is skipping the "+
			"key derivation, which is an account-enumeration oracle", wrongPassword, unknownEmail, ratio)
	}
}

// TestLogin_IssuesASessionAndExpiresTheRetiredCookie.
func TestLogin_IssuesASessionAndExpiresTheRetiredCookie(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	user := f.seed(t, "known@example.test", authz.RoleUser, storage.UserStatusActive)

	rec := postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
		loginRequest{Identifier: "KNOWN@Example.TEST", Password: goodPassword}) // folded email must match
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var session *http.Cookie
	var retired *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		switch cookie.Name {
		case AuthCookieName:
			session = cookie
		case LocalSessionCookieName:
			retired = cookie
		}
	}
	if session == nil {
		t.Fatalf("no session cookie: %#v", rec.Result().Cookies())
	}
	if !auth.LooksLikeSessionToken(session.Value) {
		t.Errorf("the session cookie is not a well-formed token: %q", session.Value)
	}
	if retired == nil || retired.MaxAge >= 0 {
		t.Error("login did not expire the retired patronus_local_session cookie")
	}

	// The token resolves to the right user through the real store.
	resolved, err := f.store.LookupAuthSession(context.Background(), session.Value, time.Now(), "")
	if err != nil || resolved.UserID != user.ID {
		t.Errorf("the issued token does not resolve to the signed-in user: %+v err=%v", resolved, err)
	}

	body := decodeJSONBody[sessionResponse](t, rec)
	if !body.Authenticated || body.User == nil || body.User.Role != authz.RoleUser {
		t.Errorf("unexpected login body: %+v", body)
	}
	// NO CLOCK EXPIRY IS REPORTED, AND THAT IS THE POLICY, not an omission. Sessions end when the
	// machine is seen on a different network; `omitempty` on a zero therefore drops the field entirely
	// rather than publishing a deadline the gateway will not enforce. This assertion is the inverse of
	// the one it replaced, which required a positive number — see NoTimeExpiry.
	//
	// It also guards a live arithmetic bug: ExpiresAt is the zero time.Time, and a naive
	// int(time.Until(zero).Seconds()) is -9223372036 (measured by deleting the guard), which omitempty
	// would happily serialise.
	if body.ExpiresInSeconds != 0 {
		t.Errorf("expires_in_seconds = %d, want it absent: a session is bounded by the network, not the clock",
			body.ExpiresInSeconds)
	}
}

// TestLogin_RejectsOversizeAndUnknownFields. The unknown-field check matters most on the claim route,
// where a tolerated "role" field would be a privilege-escalation bug waiting for a refactor, but it is
// the same decoder, so it is asserted on the cheaper route.
func TestLogin_RejectsOversizeAndUnknownFields(t *testing.T) {
	f := newAuthFixture(t, testPasscode)

	huge := strings.Repeat("a", 8*1024)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(huge))
	req.ContentLength = int64(len(huge))
	f.handler.HandleLogin(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversize body = %d, want 413", rec.Code)
	}

	rec = httptest.NewRecorder()
	f.handler.HandleLogin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"email":"a@b.test","password":"a-long-password","role":"Admin"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown field = %d, want 400 — a tolerated field is one a client can set", rec.Code)
	}

	rec = httptest.NewRecorder()
	f.handler.HandleLogin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`not json at all`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("malformed JSON = %d, want 400", rec.Code)
	}
}

// TestLogout_AlwaysSucceedsAndRevokesForReal.
//
// Logout is the one deliberate exception to this path's fail-closed habit: an unknown or expired token
// still returns 200. A sign-out that errors once the session has already gone is a dead end for the
// person pressing it, and refusing to confirm would reveal whether the token was real.
func TestLogout_AlwaysSucceedsAndRevokesForReal(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	f.seed(t, "known@example.test", authz.RoleUser, storage.UserStatusActive)

	login := postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
		loginRequest{Identifier: "known@example.test", Password: goodPassword})
	var token string
	for _, cookie := range login.Result().Cookies() {
		if cookie.Name == AuthCookieName {
			token = cookie.Value
		}
	}
	if token == "" {
		t.Fatal("no session to log out of")
	}

	logout := func(withToken string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
		if withToken != "" {
			req.AddCookie(&http.Cookie{Name: AuthCookieName, Value: withToken})
		}
		f.handler.HandleLogout(rec, req)
		return rec
	}

	if rec := logout(token); rec.Code != http.StatusOK {
		t.Fatalf("logout = %d, want 200", rec.Code)
	}
	if resolved, _ := f.store.LookupAuthSession(context.Background(), token, time.Now(), ""); resolved.Valid() {
		t.Error("the token still resolves after logout — the revocation was cosmetic")
	}
	// Twice more: a now-unknown token, and no cookie at all.
	if rec := logout(token); rec.Code != http.StatusOK {
		t.Errorf("a second logout = %d, want 200", rec.Code)
	}
	if rec := logout(""); rec.Code != http.StatusOK {
		t.Errorf("logout with no cookie = %d, want 200", rec.Code)
	}
}

// TestSession_AnswersAnonymouslyWithA200 is what lets the login screen choose between a sign-in form and
// a claim form without treating an expected state as an error.
func TestSession_AnswersAnonymouslyWithA200(t *testing.T) {
	f := newAuthFixture(t, testPasscode)

	get := func(cookie *http.Cookie) sessionResponse {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		f.handler.HandleSession(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("session = %d, want 200 — an anonymous caller is not an error here", rec.Code)
		}
		return decodeJSONBody[sessionResponse](t, rec)
	}

	t.Run("an unclaimed instance says so, and that it can be claimed", func(t *testing.T) {
		body := get(nil)
		if body.Authenticated || body.Claimed {
			t.Errorf("unexpected body on an unclaimed instance: %+v", body)
		}
		if !body.ClaimAvailable {
			t.Error("claim_available is false although a passcode is configured, so the UI would offer no way in")
		}
	})

	t.Run("a claimed instance stops advertising the claim form", func(t *testing.T) {
		f.seed(t, "known@example.test", authz.RoleAdmin, storage.UserStatusActive)
		body := get(nil)
		if !body.Claimed || body.ClaimAvailable {
			t.Errorf("a claimed instance still offers claiming: %+v", body)
		}
		if body.User != nil {
			t.Error("an anonymous session response carries a user")
		}
	})

	t.Run("a signed-in caller gets their own details and an expiry", func(t *testing.T) {
		login := postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
			loginRequest{Identifier: "known@example.test", Password: goodPassword})
		var token string
		for _, cookie := range login.Result().Cookies() {
			if cookie.Name == AuthCookieName {
				token = cookie.Value
			}
		}
		body := get(&http.Cookie{Name: AuthCookieName, Value: token})
		if !body.Authenticated || body.User == nil || body.User.Email != "known@example.test" {
			t.Errorf("unexpected signed-in body: %+v", body)
		}
		// Same inversion as on the login route, and asserted here too because the two responses are
		// built by different code paths: login reports the deadline CreateAuthSession returned, the
		// session endpoint reports the one it read back out of the row. A regression on either side
		// alone would publish a deadline nothing enforces.
		if body.ExpiresInSeconds != 0 {
			t.Errorf("expires_in_seconds = %d, want it absent: the session is bounded by the network",
				body.ExpiresInSeconds)
		}
	})
}

// TestClaim_RefusalOrderDoesNotLeakWhetherAnInstanceIsClaimable.
//
// A wrong passcode must be reported BEFORE the instance is examined. Otherwise a stranger could learn
// whether a gateway still has no accounts simply by posting a guess and reading which refusal came back.
func TestClaim_RefusalOrderDoesNotLeakWhetherAnInstanceIsClaimable(t *testing.T) {
	claimed := newAuthFixture(t, testPasscode)
	claimed.seed(t, "already@example.test", authz.RoleAdmin, storage.UserStatusActive)
	unclaimed := newAuthFixture(t, testPasscode)

	body := claimRequest{Passcode: "wrong", Email: "new@example.test", DisplayName: "New", Password: goodPassword}
	a := postJSON(t, claimed.handler.HandleClaim, "/api/v1/auth/claim", body)
	b := postJSON(t, unclaimed.handler.HandleClaim, "/api/v1/auth/claim", body)

	if a.Code != http.StatusUnauthorized || b.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong passcode = %d (claimed) and %d (unclaimed), want 401 for both", a.Code, b.Code)
	}
	if got, want := scrubID(t, a.Body.Bytes()), scrubID(t, b.Body.Bytes()); got != want {
		t.Errorf("the refusal differs between a claimed and an unclaimed instance:\n claimed: %s\n unclaimed: %s", got, want)
	}
}

// TestClaim_CreatesExactlyOneAdminAndThenRefuses.
func TestClaim_CreatesExactlyOneAdminAndThenRefuses(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	good := claimRequest{Passcode: testPasscode, Email: "first@example.test", DisplayName: "First", Password: goodPassword}

	rec := postJSON(t, f.handler.HandleClaim, "/api/v1/auth/claim", good)
	if rec.Code != http.StatusOK {
		t.Fatalf("claim = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := decodeJSONBody[sessionResponse](t, rec)
	if !body.Authenticated || body.User == nil || body.User.Role != authz.RoleAdmin {
		t.Errorf("claiming did not sign the new administrator in as Admin: %+v", body)
	}
	// Claiming signs you in; otherwise the first thing the new administrator does is retype the password
	// they chose ten seconds ago.
	if len(rec.Result().Cookies()) == 0 {
		t.Error("claiming issued no session cookie")
	}

	t.Run("a second claim is refused, with a different email too", func(t *testing.T) {
		if again := postJSON(t, f.handler.HandleClaim, "/api/v1/auth/claim", good); again.Code != http.StatusConflict {
			t.Errorf("a repeat claim = %d, want 409", again.Code)
		}
		other := good
		other.Email = "second@example.test"
		if again := postJSON(t, f.handler.HandleClaim, "/api/v1/auth/claim", other); again.Code != http.StatusConflict {
			t.Errorf("a claim with a new email = %d, want 409 — the instance is already claimed", again.Code)
		}
	})

	t.Run("exactly one account exists", func(t *testing.T) {
		users, err := f.store.ListUsers(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(users) != 1 {
			t.Errorf("the directory holds %d users after a contested claim, want 1", len(users))
		}
	})
}

// TestClaim_RefusesWithoutAConfiguredPasscode. Fail-closed: an operator who has not set a passcode has
// not opted into letting a browser create the first administrator.
func TestClaim_RefusesWithoutAConfiguredPasscode(t *testing.T) {
	f := newAuthFixture(t, "") // no passcode configured
	rec := postJSON(t, f.handler.HandleClaim, "/api/v1/auth/claim", claimRequest{
		Passcode: "", Email: "first@example.test", DisplayName: "First", Password: goodPassword,
	})
	if rec.Code != http.StatusForbidden {
		t.Errorf("claim with no configured passcode = %d, want 403", rec.Code)
	}
	// And an empty passcode must not match an unconfigured one.
	if users, _ := f.store.ListUsers(context.Background(), 0); len(users) != 0 {
		t.Error("an account was created on a gateway with no passcode configured")
	}
}

// TestClaim_RejectsAWeakPasswordBeforeCreatingAnything.
func TestClaim_RejectsAWeakPasswordBeforeCreatingAnything(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	for _, password := range []string{"", "short", strings.Repeat("a", auth.MinPasswordBytes-1)} {
		rec := postJSON(t, f.handler.HandleClaim, "/api/v1/auth/claim", claimRequest{
			Passcode: testPasscode, Email: "first@example.test", DisplayName: "First", Password: password,
		})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("claim with password %q = %d, want 400", password, rec.Code)
		}
	}
	if users, _ := f.store.ListUsers(context.Background(), 0); len(users) != 0 {
		t.Error("a weak password still created an account")
	}
}

// TestAuthRoutes_RejectWrongMethods keeps the method scoping honest; the mux also scopes these, so this
// guards the handlers being reachable another way.
func TestAuthRoutes_RejectWrongMethods(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		method  string
	}{
		{"login via GET", f.handler.HandleLogin, http.MethodGet},
		{"logout via GET", f.handler.HandleLogout, http.MethodGet},
		{"claim via GET", f.handler.HandleClaim, http.MethodGet},
		{"session via POST", f.handler.HandleSession, http.MethodPost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.handler(rec, httptest.NewRequest(tc.method, "/api/v1/auth/x", nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("status = %d, want 405", rec.Code)
			}
		})
	}
}

// scrubID blanks the per-request id so two envelopes can be compared byte for byte.
func scrubID(t *testing.T, raw []byte) string {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode envelope: %v (%s)", err, raw)
	}
	delete(envelope, "request_id")
	out, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestTemporaryPassword_GatesEverythingButTheChangeItself is the enforcement half of "you will be
// asked to choose a new one".
//
// It is asserted at the GATE, not in the client, because that is the only place it can be true: a
// forced change a UI implements is a forced change any other client skips. The exemption is deliberate
// and narrow — exactly one route, the one that fixes the condition.
func TestTemporaryPassword_GatesEverythingButTheChangeItself(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	user := f.seed(t, "handover@example.test", authz.RoleUser, storage.UserStatusActive)
	if err := f.store.SetUserPassword(context.Background(), storage.SetPasswordInput{
		UserID: user.ID, Hash: user.PasswordHash, Temporary: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Signing in WORKS — the credential is valid, it is just not theirs yet.
	login := postAuthJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
		loginRequest{Identifier: "handover@example.test", Password: goodPassword})
	if login.Code != http.StatusOK {
		t.Fatalf("a handover password must still sign in: %d %s", login.Code, login.Body.String())
	}
	body := decodeJSONBody[sessionResponse](t, login)
	if !body.PasswordChangeRequired {
		t.Error("the login response does not say a password change is required, so no client could know")
	}
	var token string
	for _, cookie := range login.Result().Cookies() {
		if cookie.Name == AuthCookieName {
			token = cookie.Value
		}
	}
	if token == "" {
		t.Fatal("no session cookie")
	}

	authed := func(method, path string) *http.Request {
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(&http.Cookie{Name: AuthCookieName, Value: token})
		return req
	}

	t.Run("an ordinary route is refused with a 403 naming the reason", func(t *testing.T) {
		ran := false
		handler := f.gate.RequireUser(func(w http.ResponseWriter, _ *http.Request) {
			ran = true
			w.WriteHeader(http.StatusOK)
		})
		rec := httptest.NewRecorder()
		handler(rec, authed(http.MethodGet, "/api/chat/sessions"))

		if ran {
			t.Error("the handler RAN for a session opened with a handover password")
		}
		// 403, not 401: the session is valid, so signing in again would change nothing — and api.ts
		// logs a caller out on 401, which would send them back to a form they just completed.
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want 403", rec.Code)
		}
		if code := decodeJSONBody[httpx.ErrorEnvelope](t, rec).Error.Code; code != DenialPasswordChangeRequired {
			t.Errorf("code = %q, want %q", code, DenialPasswordChangeRequired)
		}
	})

	t.Run("the change-password route is admitted", func(t *testing.T) {
		ran := false
		handler := f.gate.RequireUserEvenWithATemporaryPassword(func(w http.ResponseWriter, _ *http.Request) {
			ran = true
			w.WriteHeader(http.StatusOK)
		})
		handler(httptest.NewRecorder(), authed(http.MethodPost, "/api/v1/auth/password"))
		if !ran {
			t.Error("the route that fixes the condition is itself refused, so the condition is unfixable")
		}
	})

	t.Run("changing the password lifts the gate, and keeps this session", func(t *testing.T) {
		const chosen = "a-password-i-chose-myself"
		rec := httptest.NewRecorder()
		req := authed(http.MethodPost, "/api/v1/auth/password")
		req.Body = bodyOf(t, changePasswordRequest{CurrentPassword: goodPassword, NewPassword: chosen})
		f.gate.RequireUserEvenWithATemporaryPassword(f.handler.HandleChangePassword)(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("change = %d, body = %s", rec.Code, rec.Body.String())
		}

		// The same cookie now reaches an ordinary route. If the change had revoked this session, the
		// person would be bounced to sign-in to retype the password they just chose.
		ran := false
		f.gate.RequireUser(func(w http.ResponseWriter, _ *http.Request) {
			ran = true
			w.WriteHeader(http.StatusOK)
		})(httptest.NewRecorder(), authed(http.MethodGet, "/api/chat/sessions"))
		if !ran {
			t.Error("the gate still refuses after the password was changed")
		}

		// And the new password is the one that works from now on.
		if again := postAuthJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
			loginRequest{Identifier: "handover@example.test", Password: chosen}); again.Code != http.StatusOK {
			t.Errorf("the chosen password does not sign in: %d", again.Code)
		}
		if old := postAuthJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
			loginRequest{Identifier: "handover@example.test", Password: goodPassword}); old.Code == http.StatusOK {
			t.Error("the handover password still works after being replaced")
		}
	})
}

// TestChangePassword_RefusesTheWaysItCouldBeMisused.
func TestChangePassword_RefusesTheWaysItCouldBeMisused(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	user := f.seed(t, "owner@example.test", authz.RoleUser, storage.UserStatusActive)

	change := func(current, next string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", nil)
		req.Body = bodyOf(t, changePasswordRequest{CurrentPassword: current, NewPassword: next})
		f.handler.HandleChangePassword(rec, withUser(req, storage.AuthSession{
			UserID: user.ID, RoleName: authz.RoleUser, ExpiresAt: time.Now().Add(time.Hour),
		}))
		return rec
	}

	for _, tc := range []struct {
		name             string
		current, next    string
		wantStatus       int
		wantCodeFragment string
	}{
		// The session alone is not enough. Whoever borrowed a signed-in browser could otherwise change
		// the password and lock the owner out of their own account.
		{"a wrong current password", "not-the-password", "a-brand-new-password", http.StatusUnauthorized, "invalid_credentials"},
		{"an empty current password", "", "a-brand-new-password", http.StatusUnauthorized, "invalid_credentials"},
		{"a short new password", goodPassword, "short", http.StatusBadRequest, "weak_password"},
		{"an empty new password", goodPassword, "", http.StatusBadRequest, "weak_password"},
		// Retyping the same password is the most likely way somebody tries to escape a forced change,
		// and reporting success would leave them exactly where they were while saying otherwise.
		{"the same password again", goodPassword, goodPassword, http.StatusBadRequest, "password_unchanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := change(tc.current, tc.next)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if code := decodeJSONBody[httpx.ErrorEnvelope](t, rec).Error.Code; code != tc.wantCodeFragment {
				t.Errorf("code = %q, want %q", code, tc.wantCodeFragment)
			}
		})
	}

	t.Run("and with no identity at all", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", nil)
		req.Body = bodyOf(t, changePasswordRequest{CurrentPassword: goodPassword, NewPassword: "a-brand-new-password"})
		f.handler.HandleChangePassword(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", rec.Code)
		}
	})
}

// bodyOf marshals a payload into a request body.
func bodyOf(t *testing.T, payload any) io.ReadCloser {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return io.NopCloser(bytes.NewReader(raw))
}

// TestAdminSetPassword_IsTemporaryOnlyForSomebodyElse is the feature as asked for: a password an
// administrator types for another person is a handover credential, and one they type for themselves is
// simply their own new password.
//
// It drives the HANDLER, not the store, because the decision lives there — it compares the ACTOR's
// user id with the target's, so the answer cannot depend on how the surface routed the request. A
// store-level test of SetPasswordInput{Temporary: true} passes whatever the handler decides, which is
// why this test exists: the handler's choice was initially untested, and setting Temporary to a
// constant false broke nothing.
func TestAdminSetPassword_IsTemporaryOnlyForSomebodyElse(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	ctx := context.Background()
	admin := f.seed(t, "admin@example.test", authz.RoleAdmin, storage.UserStatusActive)
	other := f.seed(t, "other@example.test", authz.RoleUser, storage.UserStatusActive)
	handler := NewAdminUsersHandler(f.store)

	// setPasswordAs posts a reset for `target`, acting as `actor`.
	setPasswordAs := func(actorID, targetID string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/"+targetID+"/password", nil)
		req.SetPathValue("id", targetID)
		req.Body = bodyOf(t, setPasswordRequest{Password: "a-password-the-admin-typed"})
		handler.HandleSetPassword(rec, withUser(req, storage.AuthSession{
			UserID: actorID, RoleName: authz.RoleAdmin, ExpiresAt: time.Now().Add(time.Hour),
		}))
		return rec
	}

	t.Run("resetting somebody else's password marks it temporary", func(t *testing.T) {
		rec := setPasswordAs(admin.ID, other.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		after, err := f.store.GetUser(ctx, other.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !after.PasswordTemporary {
			t.Error("a password typed by an administrator for somebody else is not marked temporary, " +
				"so that person is never asked to replace it")
		}
		// And the surface is told, so it can show which handovers have not landed yet.
		if !decodeJSONBody[struct {
			Temporary bool `json:"temporary"`
		}](t, rec).Temporary {
			t.Error("the response does not report that the password is temporary")
		}
	})

	t.Run("resetting your OWN password does not", func(t *testing.T) {
		rec := setPasswordAs(admin.ID, admin.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		after, err := f.store.GetUser(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		if after.PasswordTemporary {
			t.Error("an administrator changing their own password was handed a temporary one — there is " +
				"nobody to hand it over to, and they would be forced to change it again immediately")
		}
	})

	t.Run("an account created by an administrator starts temporary", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/create", nil)
		req.Body = bodyOf(t, createUserRequest{
			Email: "fresh@example.test", DisplayName: "Fresh",
			Role: authz.RoleUser, Password: "a-password-the-admin-typed",
		})
		handler.HandleCreate(rec, withUser(req, storage.AuthSession{
			UserID: admin.ID, RoleName: authz.RoleAdmin, ExpiresAt: time.Now().Add(time.Hour),
		}))
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		created, found, err := f.store.FindByIdentifier(ctx, storage.FoldEmail("fresh@example.test"))
		if err != nil || !found {
			t.Fatalf("the created account cannot be found: %v", err)
		}
		if !created.PasswordTemporary {
			t.Error("an account created by an administrator does not start with a temporary password — " +
				"the person it belongs to never chose it, so they must be made to")
		}
	})

	// The claimed first administrator chose their own password at setup, so it must NOT be temporary —
	// otherwise the very first thing a new instance does is demand a password change from the person
	// who just set one.
	t.Run("but the first administrator's own claim does not", func(t *testing.T) {
		fresh := newAuthFixture(t, testPasscode)
		rec := postAuthJSON(t, fresh.handler.HandleClaim, "/api/v1/auth/claim", claimRequest{
			Passcode: testPasscode, Email: "first@example.test", DisplayName: "First", Password: goodPassword,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("claim = %d, body = %s", rec.Code, rec.Body.String())
		}
		if decodeJSONBody[sessionResponse](t, rec).PasswordChangeRequired {
			t.Error("claiming the instance demanded an immediate password change from the person who just chose one")
		}
	})
}

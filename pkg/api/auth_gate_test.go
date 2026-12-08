// Package api_test — the auth gate and its cookie.
//
// BUSINESS PURPOSE: this replaces local_session_test.go, which tested the retired anonymous identity
// cookie (generation, validation, and a process-global Secure/SameSite policy). The mechanism it
// covered is gone; what matters now is that the gate refuses everything except a live session, and that
// the cookie it issues has the attributes a credential needs rather than the ones a workspace id needed.
//
// CRITICALITY: CRITICAL - this is the authentication gate.
package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"patronus/pkg/api"
	"patronus/pkg/authz"
	"patronus/pkg/storage"
)

// countingSessions records whether the reader was consulted, so a test can prove the gate's shape
// pre-filter rejected a cookie BEFORE it became a store lookup.
type countingSessions struct {
	user    storage.AuthSession
	err     error
	called  int
	network string
}

// network records what the gate asked about, so a test can prove the fingerprint reaches the store
// rather than being computed and dropped.
func (c *countingSessions) LookupAuthSession(_ context.Context, _ string, _ time.Time, networkID string) (storage.AuthSession, error) {
	c.called++
	c.network = networkID
	return c.user, c.err
}

func liveUser() storage.AuthSession {
	return storage.AuthSession{
		UserID: "usr_0123456789abcdef0123456789abcdef", RoleName: authz.RoleUser,
		DisplayName: "Test Person", Email: "test@example.test", ExpiresAt: time.Now().Add(time.Hour),
	}
}

const validToken = "pas_" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func gateWith(reader api.AuthSessionReader, secure bool) *api.AuthGate {
	return api.NewAuthGate(reader, secure)
}

func probe(gate *api.AuthGate, cookie *http.Cookie) (*httptest.ResponseRecorder, *bool) {
	ran := false
	handler := gate.RequireUser(func(w http.ResponseWriter, _ *http.Request) {
		ran = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/chat", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec, &ran
}

// TestRequireUser_RefusesEverythingButALiveSession, with the SAME 401 every time.
//
// A difference a caller can see is a difference an attacker can measure, so the body is compared
// byte-for-byte across the cases rather than just the status.
func TestRequireUser_RefusesEverythingButALiveSession(t *testing.T) {
	reader := &countingSessions{user: liveUser()}
	gate := gateWith(reader, false)

	// The one case that must work. Without it everything below could pass on a gate that denies all.
	if rec, ran := probe(gate, &http.Cookie{Name: api.AuthCookieName, Value: validToken}); !*ran {
		t.Fatalf("a live session was refused (status %d)", rec.Code)
	}

	empty := &countingSessions{} // resolves to the zero value: an unknown or expired token
	var canonical string
	for _, tc := range []struct {
		name   string
		reader api.AuthSessionReader
		cookie *http.Cookie
		// prefiltered means the gate must reject on shape, without consulting the reader at all.
		prefiltered bool
	}{
		{name: "no cookie at all", reader: empty, cookie: nil, prefiltered: true},
		{name: "empty value", reader: empty, cookie: &http.Cookie{Name: api.AuthCookieName, Value: ""}, prefiltered: true},
		{name: "wrong prefix", reader: empty, cookie: &http.Cookie{Name: api.AuthCookieName, Value: "lus_0123456789abcdef"}, prefiltered: true},
		{name: "too short", reader: empty, cookie: &http.Cookie{Name: api.AuthCookieName, Value: "pas_abc"}, prefiltered: true},
		{name: "not hex", reader: empty, cookie: &http.Cookie{Name: api.AuthCookieName, Value: "pas_" + strings.Repeat("z", 64)}, prefiltered: true},
		{name: "a megabyte of junk", reader: empty, cookie: &http.Cookie{Name: api.AuthCookieName, Value: strings.Repeat("a", 1<<20)}, prefiltered: true},
		{name: "the retired cookie name", reader: empty, cookie: &http.Cookie{Name: api.LocalSessionCookieName, Value: validToken}, prefiltered: true},
		{name: "shape-valid but unknown", reader: empty, cookie: &http.Cookie{Name: api.AuthCookieName, Value: validToken}},
		{name: "the store is unreachable", reader: &countingSessions{err: context.DeadlineExceeded}, cookie: &http.Cookie{Name: api.AuthCookieName, Value: validToken}},
		{name: "no store at all", reader: nil, cookie: &http.Cookie{Name: api.AuthCookieName, Value: validToken}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counter, _ := tc.reader.(*countingSessions)
			before := 0
			if counter != nil {
				before = counter.called
			}
			rec, ran := probe(gateWith(tc.reader, false), tc.cookie)

			if *ran {
				t.Error("the handler RAN without a live session")
			}
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", rec.Code)
			}
			if tc.prefiltered && counter != nil && counter.called != before {
				t.Error("the reader was consulted for a cookie that fails the shape check — a hostile cookie should not become a database query")
			}
			// Byte-identical bodies, modulo the request id the envelope carries.
			body := scrubRequestID(t, rec.Body.Bytes())
			if canonical == "" {
				canonical = body
			} else if body != canonical {
				t.Errorf("this refusal differs from the others:\n got %s\nwant %s", body, canonical)
			}
		})
	}
}

// scrubRequestID blanks the per-request id so two envelopes can be compared.
func scrubRequestID(t *testing.T, raw []byte) string {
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

// TestAuthCookie_HasTheAttributesACredentialNeeds.
//
// Each of these differs from the cookie this one replaced, and each difference is the point:
//   - SameSite=Strict regardless of zone. Lax was right for a value that merely named a browser
//     workspace; this one authorizes an admin surface hosting a real PTY.
//   - No MaxAge, so it dies with the browser. The server-side expiry is the authority on lifetime, and
//     a persistent cookie only widens the window on a stolen cookie jar.
//   - Secure still follows the zone, because a loopback deployment is plain http and a Secure cookie
//     would simply never be sent.
func TestAuthCookie_HasTheAttributesACredentialNeeds(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "loopback zone"
		if secure {
			name = "non-local zone"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			gateWith(&countingSessions{}, secure).SetAuthCookie(rec, validToken)

			cookie := findSetCookie(t, rec, api.AuthCookieName)
			if cookie.Value != validToken {
				t.Errorf("cookie value = %q, want the token", cookie.Value)
			}
			if !cookie.HttpOnly {
				t.Error("the session cookie is readable from JavaScript")
			}
			if cookie.SameSite != http.SameSiteStrictMode {
				t.Errorf("SameSite = %v, want Strict in every zone", cookie.SameSite)
			}
			if cookie.Secure != secure {
				t.Errorf("Secure = %v, want %v for this zone", cookie.Secure, secure)
			}
			if cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
				t.Errorf("the cookie persists (MaxAge=%d Expires=%v); it must die with the browser", cookie.MaxAge, cookie.Expires)
			}
			if cookie.Path != "/" {
				t.Errorf("Path = %q, want /", cookie.Path)
			}
		})
	}
}

// TestSetAuthCookie_ExpiresTheRetiredIdentityCookie.
//
// A browser that visited before this change still holds a 365-day patronus_local_session. It keys
// nothing now, but leaving it there means any surviving code path that read it would recreate the exact
// orphan-ownership problem migration v8 exists to end.
func TestSetAuthCookie_ExpiresTheRetiredIdentityCookie(t *testing.T) {
	rec := httptest.NewRecorder()
	gateWith(&countingSessions{}, false).SetAuthCookie(rec, validToken)
	stale := findSetCookie(t, rec, api.LocalSessionCookieName)
	if stale.MaxAge >= 0 {
		t.Errorf("the retired cookie's MaxAge = %d, want a negative value so the browser drops it", stale.MaxAge)
	}
	if stale.Value != "" {
		t.Errorf("the retired cookie still carries a value: %q", stale.Value)
	}
}

// TestClearAuthCookie_ExpiresTheSession covers the client half of logout. The server half -- the row
// actually going away -- is pkg/storage's.
func TestClearAuthCookie_ExpiresTheSession(t *testing.T) {
	rec := httptest.NewRecorder()
	gateWith(&countingSessions{}, false).ClearAuthCookie(rec)
	cookie := findSetCookie(t, rec, api.AuthCookieName)
	if cookie.MaxAge >= 0 {
		t.Errorf("MaxAge = %d after clearing, want negative", cookie.MaxAge)
	}
	if cookie.Value != "" {
		t.Errorf("value = %q after clearing, want empty", cookie.Value)
	}
}

// TestResolveUser_AnswersWithoutRefusing is what lets the session endpoint return a 200 saying "nobody
// is signed in" instead of a 401 the login screen would have to treat as an error.
func TestResolveUser_AnswersWithoutRefusing(t *testing.T) {
	gate := gateWith(&countingSessions{}, false)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
	if session := gate.ResolveUser(req); session.Valid() {
		t.Error("ResolveUser reported a valid session for an anonymous request")
	}

	live := gateWith(&countingSessions{user: liveUser()}, false)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
	req.AddCookie(&http.Cookie{Name: api.AuthCookieName, Value: validToken})
	session := live.ResolveUser(req)
	if !session.Valid() || session.UserID != liveUser().UserID {
		t.Errorf("ResolveUser = %+v, want the live user", session)
	}
}

func findSetCookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	t.Fatalf("no %s cookie was set: %#v", name, rec.Result().Cookies())
	return nil
}

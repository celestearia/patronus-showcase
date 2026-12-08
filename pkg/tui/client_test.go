// Brutal table over the TUI's admin client, written as "assume it is wrong".
//
// This client carries an admin passcode — the credential that unlocks a real PTY shell — so the loopback
// refusal is tested as an adversary would probe it, not as a happy path. The rest is about failure shapes:
// each one needs a different sentence to the operator, and a client that collapses them into "request
// failed" sends someone to retype a passcode that was already correct.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func ctx() context.Context { return context.Background() }

// gateway spins a fake admin API. handler decides each response; calls records what arrived.
func gateway(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL) // httptest binds 127.0.0.1, so this is loopback
	if err != nil {
		t.Fatalf("NewClient(%q) = %v", server.URL, err)
	}
	return client, server
}

// TestNewClient_RefusesAnythingButThisMachine. The gateway's own guard protects the GATEWAY; this one
// protects the PASSCODE, which leaves the machine before any gateway guard could see it.
func TestNewClient_RefusesAnythingButThisMachine(t *testing.T) {
	for _, ok := range []string{
		"http://127.0.0.1:8000", "http://localhost:8000", "https://127.0.0.1:8000",
		"http://[::1]:8000", "http://127.8.9.10:8000", // the whole 127/8 block is this machine
		"  http://127.0.0.1:8000/  ",
	} {
		if _, err := NewClient(ok); err != nil {
			t.Errorf("NewClient(%q) = %v, want it accepted", ok, err)
		}
	}
	for _, bad := range []string{
		"http://192.168.0.20:8000", // the LAN
		"http://10.0.0.5:8000",
		"https://patronus.example.com", // a real host
		"http://evil.localhost:8000",   // merely ENDING in localhost resolves anywhere
		"http://localhost.evil.com",
		"http://0.0.0.0:8000", // not a loopback address
		"http://[::]:8000",
		"ftp://127.0.0.1", // only http(s) carry the session cookie we expect
		"file:///etc/passwd",
		"127.0.0.1:8000", // no scheme: url.Parse yields no host
		"", "   ", "not a url",
	} {
		if _, err := NewClient(bad); !errors.Is(err, ErrNotLoopback) {
			t.Errorf("NewClient(%q) = %v, want ErrNotLoopback", bad, err)
		}
	}
}

// TestLogin_HitsTheRealRouteAndDistinguishesEveryRefusal.
//
// THE PATH ASSERTION IS THE POINT OF THIS TEST. Its predecessor drove /api/v1/admin/nav/escalate, and
// when ADR-0017 deleted that route the test kept passing -- it answers from a local stub, which will
// happily serve any path asked of it. The binary was broken against a real gateway and the suite was
// green. Pinning the path is what makes that class of drift visible here rather than in the field.
func TestLogin_HitsTheRealRouteAndDistinguishesEveryRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"accepted", http.StatusOK, nil},
		{"bad credentials", http.StatusUnauthorized, ErrBadCredentials},
		{"rate limited", http.StatusTooManyRequests, nil}, // a distinct message, checked below
		{"the gateway cannot sign anyone in", http.StatusServiceUnavailable, ErrUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := gateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/auth/login" || r.Method != http.MethodPost {
					t.Errorf("login hit %s %s, want POST /api/v1/auth/login", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
			})
			err := client.Login(ctx(), "a@example.test", "pw")
			switch {
			case tc.status == http.StatusOK:
				if err != nil {
					t.Fatalf("Login = %v, want nil", err)
				}
			case tc.want == nil: // rate limited: no sentinel, but it must say to wait
				if err == nil || !strings.Contains(err.Error(), "rate limited") {
					t.Fatalf("Login = %v, want a rate-limit message", err)
				}
			default:
				if !errors.Is(err, tc.want) {
					t.Fatalf("Login = %v, want %v", err, tc.want)
				}
			}
		})
	}
}

// TestClaim_HitsTheRealRouteAndDistinguishesEveryRefusal. Claiming is the operator passcode's one
// remaining job, and its three refusals need three different actions: retype, set an environment
// variable and restart, or sign in instead.
func TestClaim_HitsTheRealRouteAndDistinguishesEveryRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"accepted", http.StatusOK, nil},
		{"wrong passcode", http.StatusUnauthorized, ErrWrongPasscode},
		{"the surface is switched off", http.StatusForbidden, ErrAdminDisabled},
		{"already claimed", http.StatusConflict, ErrAlreadyClaimed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := gateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/auth/claim" || r.Method != http.MethodPost {
					t.Errorf("claim hit %s %s, want POST /api/v1/auth/claim", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
			})
			err := client.Claim(ctx(), "pw", "a@example.test", "Admin", "a-long-enough-password")
			if tc.want == nil {
				if err != nil {
					t.Fatalf("Claim = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Claim = %v, want %v", err, tc.want)
			}
		})
	}
	// Each refusal must remain its own sentinel: one means retype, one means set an environment variable
	// and restart, one means sign in instead.
	for _, pair := range [][2]error{
		{ErrWrongPasscode, ErrAdminDisabled},
		{ErrAdminDisabled, ErrAlreadyClaimed},
		{ErrAlreadyClaimed, ErrWrongPasscode},
	} {
		if errors.Is(pair[0], pair[1]) || errors.Is(pair[1], pair[0]) {
			t.Errorf("%v and %v are indistinguishable", pair[0], pair[1])
		}
	}
}

// TestLogin_SendsTheCredentialsAndKeepsTheSession: the password goes once, and the SESSION COOKIE is
// what every later call carries. A client that re-sent the password per request would keep a credential
// in memory for the life of a long-running terminal.
func TestLogin_SendsTheCredentialsAndKeepsTheSession(t *testing.T) {
	var gotEmail, gotPassword string
	var sawCookie bool
	client, _ := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotEmail, gotPassword = body["identifier"], body["password"]
			http.SetCookie(w, &http.Cookie{Name: "patronus_auth", Value: "session", Path: "/"})
			w.WriteHeader(http.StatusOK)
			return
		}
		for _, cookie := range r.Cookies() {
			if cookie.Name == "patronus_auth" && cookie.Value == "session" {
				sawCookie = true
			}
		}
		_, _ = w.Write([]byte(`{"ok":true,"sources":[]}`))
	})
	if err := client.Login(ctx(), "operator@example.test", "hunter2hunter2"); err != nil {
		t.Fatal(err)
	}
	if gotEmail != "operator@example.test" || gotPassword != "hunter2hunter2" {
		t.Errorf("the gateway received email=%q password=%q", gotEmail, gotPassword)
	}
	if _, err := client.Sources(ctx()); err != nil {
		t.Fatal(err)
	}
	if !sawCookie {
		t.Error("the elevated session did not carry to the next call — the cookie jar is not working")
	}
}

func TestSources_ParsesTheGatewaysAnswer(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"sources":[
			{"id":"salesforce","label":"Salesforce","kind":"case","implemented":true,"active":true,"base_url":"","reason":"","self_hosted":false},
			{"id":"zendesk","label":"Zendesk","kind":"case","implemented":false,"active":false,"base_url":"","reason":"needs a connector","self_hosted":false},
			{"id":"zammad","label":"Zammad","kind":"case","implemented":true,"active":false,"base_url":"","reason":"","self_hosted":true}
		]}`))
	})
	rows, err := client.Sources(ctx())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	if !rows[0].Active || !rows[0].Implemented || rows[0].ID != "salesforce" {
		t.Errorf("salesforce row wrong: %+v", rows[0])
	}
	// Every field the model branches on must survive the hop, or the TUI makes decisions on zero values.
	if rows[1].Implemented || rows[1].Reason != "needs a connector" {
		t.Errorf("zendesk row lost its reason: %+v", rows[1])
	}
	if !rows[2].SelfHosted {
		t.Errorf("zammad row lost self_hosted: %+v", rows[2])
	}
}

// TestNotElevatedIsItsOwnError: a 403 on a read means "escalate", not "this is broken".
func TestNotElevatedIsItsOwnError(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	if _, err := client.Sources(ctx()); !errors.Is(err, ErrNotElevated) {
		t.Errorf("Sources with no elevation = %v, want ErrNotElevated", err)
	}
	if _, err := client.Corpora(ctx()); !errors.Is(err, ErrNotElevated) {
		t.Errorf("Corpora with no elevation = %v, want ErrNotElevated", err)
	}
	if err := client.SetSource(ctx(), "salesforce", true); !errors.Is(err, ErrNotElevated) {
		t.Errorf("SetSource with no elevation = %v, want ErrNotElevated", err)
	}
}

// TestUnparseableBodyIsAFailureNotAnEmptyListing is the one that matters most for honesty: rendering an
// empty pane for a body we could not read tells the operator there are no sources when we simply do not know.
func TestUnparseableBodyIsAFailureNotAnEmptyListing(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html>not json</html>`))
	})
	rows, err := client.Sources(ctx())
	if err == nil {
		t.Fatalf("an unreadable body returned %d rows and no error", len(rows))
	}
	if rows != nil {
		t.Errorf("rows = %v, want nil on failure", rows)
	}
	if !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("err = %v, want it to say the response could not be read", err)
	}
}

// TestSetSource_PrefersTheGatewaysOwnReason. The gateway explains refusals precisely; replacing that with a
// status code throws away the only actionable part.
func TestSetSource_PrefersTheGatewaysOwnReason(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"error":"this source has no connector yet: Zendesk — needs API-token auth"}`))
	})
	err := client.SetSource(ctx(), "zendesk", true)
	if err == nil || !strings.Contains(err.Error(), "no connector yet") {
		t.Fatalf("SetSource = %v, want the gateway's own sentence", err)
	}

	// With no explanation, it must still fail — never silently succeed.
	bare, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	if err := bare.SetSource(ctx(), "x", true); err == nil {
		t.Error("an unexplained 400 reported success")
	}
}

func TestSetSource_SendsWhatWasAsked(t *testing.T) {
	var got map[string]any
	client, _ := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("SetSource used %s, want POST — a mutation must not be a GET", r.Method)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	if err := client.SetSource(ctx(), "salesforce", false); err != nil {
		t.Fatal(err)
	}
	if got["id"] != "salesforce" || got["active"] != false {
		t.Errorf("the gateway received %+v", got)
	}
}

// TestUnreachableGatewayIsNamedAsSuch: "did not answer" and "refused" need different operator responses.
func TestUnreachableGatewayIsNamedAsSuch(t *testing.T) {
	client, server := gateway(t, func(http.ResponseWriter, *http.Request) {})
	server.Close() // nothing is listening now
	if _, err := client.Sources(ctx()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("Sources against a dead gateway = %v, want ErrUnreachable", err)
	}
	if err := client.Login(ctx(), "a@example.test", "pw"); !errors.Is(err, ErrUnreachable) {
		t.Errorf("Login against a dead gateway = %v, want ErrUnreachable", err)
	}
}

// TestRedirectsAreNotFollowed: a redirect could carry the elevated session cookie to a host the loopback
// check never saw.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed = true
		_, _ = w.Write([]byte(`{"ok":true,"sources":[]}`))
	}))
	t.Cleanup(elsewhere.Close)
	client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Redirect(w, &http.Request{}, elsewhere.URL+"/api/v1/admin/sources", http.StatusFound)
	})
	_, err := client.Sources(ctx())
	if followed {
		t.Fatal("the client followed a redirect — the session cookie could leave the loopback host")
	}
	if err == nil {
		t.Error("a redirect was treated as a successful read")
	}
}

func TestCorporaAndSettingsParse(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/corpora"):
			_, _ = w.Write([]byte(`{"ok":true,"corpora":[
				{"id":"corpus-docs","role":"primary","kind":"docs","available":true,"detail":"6256 chunks","chunks":6256}]}`))
		case strings.HasSuffix(r.URL.Path, "/settings"):
			_, _ = w.Write([]byte(`{"ok":true,
				"settings":[{"key":"retrieval.hier_text_k","running_value":"8","source":"default"}],
				"locked":[{"key":"admin_passcode","value":"configured"}]}`))
		}
	})
	corpora, err := client.Corpora(ctx())
	if err != nil || len(corpora) != 1 || corpora[0].Chunks != 6256 || !corpora[0].Available {
		t.Fatalf("Corpora = (%+v, %v)", corpora, err)
	}
	settings, err := client.Settings(ctx())
	if err != nil || len(settings) != 2 {
		t.Fatalf("Settings = (%+v, %v)", settings, err)
	}
	// A locked floor must be MARKED locked, or the pane invites an edit the gateway will refuse.
	var locked *SettingLine
	for i := range settings {
		if settings[i].Key == "admin_passcode" {
			locked = &settings[i]
		}
	}
	if locked == nil || !locked.Locked {
		t.Fatalf("the deployment floor was not marked locked: %+v", settings)
	}
	// And a secret's VALUE must never arrive — the gateway renders presence only.
	if locked.Value != "configured" {
		t.Errorf("a secret's value leaked into the TUI: %q", locked.Value)
	}
}

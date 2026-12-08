package tui

import (
	"errors"
	"net/http"
	"testing"
)

// THE REPORTED DEFECT: the TUI refused correct sign-in details. The details were right — the account's
// password had been set BY an administrator, which every created account and every reset produces, and
// the gateway refuses admin routes with `password_change_required` until the owner replaces it.
//
// The sign-in returned 200, so the TUI reported success and then drew empty panes, each one saying "this
// session may not reach the admin surface" — which reads as the account not holding the Admin role. It
// does hold it. Nothing in the terminal named the password, and the terminal cannot change one.
func TestLogin_ReportsATemporaryPasswordRatherThanSuccess(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"authenticated":true,"claimed":true,` +
			`"password_change_required":true,"user":{"id":"usr_1","role":"Admin"}}`))
	})
	err := client.Login(ctx(), "aria", "the-correct-password")
	if !errors.Is(err, ErrPasswordChangeRequired) {
		t.Fatalf("Login = %v, want ErrPasswordChangeRequired", err)
	}
	// It must not read as a rejected identifier or a missing role — those send you to the wrong place.
	if errors.Is(err, ErrBadCredentials) || errors.Is(err, ErrNotElevated) {
		t.Errorf("a correct sign-in with a temporary password reported %v", err)
	}
}

// The ordinary 200: a password the owner chose. This is the case that must stay silent, or every
// sign-in would fail.
func TestLogin_AChosenPasswordStillSucceeds(t *testing.T) {
	for name, body := range map[string]string{
		"flag absent":             `{"ok":true,"authenticated":true,"claimed":true}`,
		"flag false":              `{"ok":true,"authenticated":true,"password_change_required":false}`,
		"empty body":              ``,
		"unreadable body":         `not json at all`,
		"flag in the wrong place": `{"user":{"password_change_required":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(body))
			})
			if err := client.Login(ctx(), "aria", "the-correct-password"); err != nil {
				t.Fatalf("Login = %v, want nil — a 200 whose body says nothing is a usable session", err)
			}
		})
	}
}

// A session can acquire the flag mid-run: an administrator resets the password while the TUI is open.
// The refusal then arrives as a 403 on a pane read, where the SAME status also means "no role" — so the
// body's code is what has to separate them.
func TestForbiddenOnAPaneSeparatesTheTwoReasons(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"temporary password": {`{"error":{"code":"password_change_required"}}`, ErrPasswordChangeRequired},
		"missing role":       {`{"error":{"code":"forbidden"}}`, ErrNotElevated},
		"unauthenticated":    {`{"error":{"code":"unauthenticated"}}`, ErrNotElevated},
		"no body":            {``, ErrNotElevated},
		"unreadable body":    {`<html>403</html>`, ErrNotElevated},
		"code nested wrong":  {`{"code":"password_change_required"}`, ErrNotElevated},
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := client.Sources(ctx())
			if !errors.Is(err, tc.want) {
				t.Fatalf("Sources = %v, want %v", err, tc.want)
			}
		})
	}
}

// The write path classifies it the same way — an operator toggling a source must be told the same thing
// as one reading a pane, not a generic refusal.
func TestSetSourceSeparatesTheTwoReasons(t *testing.T) {
	client, _ := gateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"password_change_required"}}`))
	})
	if err := client.SetSource(ctx(), "corpus-docs", true); !errors.Is(err, ErrPasswordChangeRequired) {
		t.Fatalf("SetSource = %v, want ErrPasswordChangeRequired", err)
	}
}

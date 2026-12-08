package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"patronus/pkg/auth"
	"patronus/pkg/authz"
	"patronus/pkg/storage"
	"patronus/pkg/tui"
)

// Drives the REAL tui.Client against the REAL gateway handler, which is the seam the reported defect
// lived in: pkg/tui's own tests answer from a stub (and so cannot see what the gateway really sends),
// and pkg/api's tests drive the handler directly (and so never exercise the terminal's client). Both
// were green while the terminal refused correct sign-in details.
//
// BUSINESS PURPOSE: the operator terminal is a non-browser client of the same auth surface; nothing
// else proves the two agree. CRITICALITY: HIGH (it is the only way into the admin panes).
const tuiTestPassword = "a-correct-horse-battery-staple"

func tuiGateway(t *testing.T, temporary bool) *tui.Client {
	t.Helper()
	cfg := testConfig(t)
	server := httptest.NewServer(New(cfg)) // httptest binds 127.0.0.1, which tui.NewClient requires
	t.Cleanup(server.Close)

	store, err := storage.OpenSQLiteChatSessionStore(cfg.SQLitePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	hash, err := auth.HashPassword(tuiTestPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := store.CreateUser(context.Background(), storage.CreateUserInput{
		Email: "aria@example.test", Username: "aria", DisplayName: "Aria",
		RoleName: authz.RoleAdmin, PasswordHash: hash, PasswordTemporary: temporary,
	}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	client, err := tui.NewClient(server.URL)
	if err != nil {
		t.Fatalf("NewClient(%q): %v", server.URL, err)
	}
	return client
}

// The terminal must sign in by username, by email, and regardless of the case typed — and the session
// it gets must actually reach a pane. Asserting the pane read is the half that matters: a Login that
// returns nil proves nothing if the cookie it stored is never sent back.
func TestTUISignsInByUsernameOrEmailAndReachesAPane(t *testing.T) {
	for _, identifier := range []string{"aria", "aria@example.test", "Aria", "ARIA"} {
		client := tuiGateway(t, false)
		if err := client.Login(context.Background(), identifier, tuiTestPassword); err != nil {
			t.Errorf("Login(%q) = %v, want nil", identifier, err)
			continue
		}
		sources, err := client.Sources(context.Background())
		if err != nil {
			t.Errorf("Login(%q) succeeded but the pane read failed: %v", identifier, err)
			continue
		}
		if len(sources) == 0 {
			t.Errorf("Login(%q): the sources pane came back empty", identifier)
		}
	}
}

// THE REPORTED DEFECT. Every account an administrator creates, and every password an administrator
// resets, is temporary (admin_users.go). The gateway answers the sign-in 200 and then refuses every
// admin route with `password_change_required` — so the terminal reported success and drew empty panes
// blaming the account's ROLE, for an account that holds Admin and whose details were correct.
func TestTUIReportsATemporaryPasswordAtSignInNotAsAPermissionProblem(t *testing.T) {
	client := tuiGateway(t, true)
	err := client.Login(context.Background(), "aria", tuiTestPassword)
	if !errors.Is(err, tui.ErrPasswordChangeRequired) {
		t.Fatalf("Login = %v, want ErrPasswordChangeRequired", err)
	}
	if errors.Is(err, tui.ErrBadCredentials) {
		t.Error("a correct username and password were reported as bad credentials")
	}
	if errors.Is(err, tui.ErrNotElevated) {
		t.Error("reported as a role problem; the account holds Admin and the remedy is the password")
	}
	// And a pane read, if one were attempted anyway, says the same thing rather than the role sentence.
	if _, paneErr := client.Sources(context.Background()); !errors.Is(paneErr, tui.ErrPasswordChangeRequired) {
		t.Errorf("the pane read reported %v, want ErrPasswordChangeRequired", paneErr)
	}
}

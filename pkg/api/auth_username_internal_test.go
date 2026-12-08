package api

import (
	"context"
	"net/http"
	"testing"

	"patronus/pkg/auth"
	"patronus/pkg/authz"
	"patronus/pkg/storage"
)

// COVERAGE GAP, not a new feature. Sign-in has accepted a username since the directory landed, and
// every test in this package seeded accounts with an email only — so nothing anywhere proved a username
// could sign in, and the one surface that got it wrong (the terminal) looked like the gateway's fault.
//
// Folding is asserted alongside, because FoldUsername lowercases and trims: a username typed with the
// capital it was created with has to match the stored folded form, or "correct details" are refused.
func TestLogin_AcceptsAUsernameAsWellAsAnEmail(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	hash, err := auth.HashPassword(goodPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := f.store.CreateUser(context.Background(), storage.CreateUserInput{
		Email: "aria@example.test", Username: "Aria", DisplayName: "Aria",
		RoleName: authz.RoleUser, PasswordHash: hash,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	for _, identifier := range []string{
		"aria@example.test", "ARIA@EXAMPLE.TEST", // email, either case
		"Aria", "aria", "ARIA", // username, as created and folded
		"  aria  ", // the terminal trims, but the gateway must not depend on it
	} {
		rec := postJSON(t, f.handler.HandleLogin, "/api/v1/auth/login",
			loginRequest{Identifier: identifier, Password: goodPassword})
		if rec.Code != http.StatusOK {
			t.Errorf("identifier %q was refused (%d): %s", identifier, rec.Code, rec.Body.String())
		}
	}
}

// The disjointness property foldLoginIdentifier rests on: an identifier carrying "@" is validated as an
// email and can never be read as a username, so one account's username cannot be made to collide with
// another's address. If ValidateUsername ever stopped forbidding "@", this is what notices.
func TestLogin_AUsernameCannotImpersonateAnEmail(t *testing.T) {
	f := newAuthFixture(t, testPasscode)
	hash, err := auth.HashPassword(goodPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := f.store.CreateUser(context.Background(), storage.CreateUserInput{
		Email: "victim@example.test", Username: "victim@example.test", DisplayName: "Impostor",
		RoleName: authz.RoleUser, PasswordHash: hash,
	}); err == nil {
		t.Fatal("an account was created with an '@' in its username — the two namespaces can now overlap")
	}
}

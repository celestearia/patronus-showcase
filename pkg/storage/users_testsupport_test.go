package storage

import (
	"context"
	"testing"

	"patronus/pkg/authz"
)

// seedUser creates (or reuses) a test account and returns its user_id.
//
// Every per-user table gained a foreign key to users in migration v8, so a test that wants a chat
// session, a preference row or a profile must own a user first — an insert with a made-up owner is
// now correctly refused by the database. This helper is what lets the existing tests keep reading as
// tests about sessions rather than tests about identity.
//
// It is IDEMPOTENT on the label: calling it twice with "alice" returns the same id, so a test that
// needs two sessions for one person can simply ask twice. That matters for the ownership tests, where
// the whole point is that two rows share an owner and a third does not.
//
// The hash is a literal, not a call to pkg/auth: these tests never verify a password, and running a
// 600k-iteration KDF once per seeded user would add seconds to the storage suite for no coverage. It
// is still a well-formed hash so that nothing here depends on a malformed one being accepted.
func seedUser(t *testing.T, store *SQLiteChatSessionStore, label string) string {
	t.Helper()
	ctx := context.Background()
	email := label + "@example.test"
	if existing, found, err := store.FindByIdentifier(ctx, FoldEmail(email)); err != nil {
		t.Fatalf("seed user %q lookup: %v", label, err)
	} else if found {
		return existing.ID
	}
	user, err := store.CreateUser(ctx, CreateUserInput{
		Email:        email,
		DisplayName:  label,
		RoleName:     authz.RoleUser,
		PasswordHash: testPasswordHash,
	})
	if err != nil {
		t.Fatalf("seed user %q: %v", label, err)
	}
	return user.ID
}

// testPasswordHash is a syntactically valid PBKDF2 hash over a password no test knows. Shape-correct
// so pkg/auth's strict parser would accept it; useless as a credential.
const testPasswordHash = "$pbkdf2-sha256$i=600000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

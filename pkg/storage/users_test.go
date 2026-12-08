package storage

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"patronus/pkg/authz"
)

// TestFoldEmail_IsUnicodeAwareCaseMappingNotCaseFolding pins the two decisions behind the
// email_folded column, both of which are easy to "simplify" into a bug.
func TestFoldEmail_IsUnicodeAwareCaseMappingNotCaseFolding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, a, b string
		same       bool
	}{
		// The reason the column exists at all: SQLite's COLLATE NOCASE folds ASCII A-Z only, so under
		// it these two would be separate accounts for one human.
		{"non-ascii case differs", "Ärger@x.de", "ärger@x.de", true},
		{"ascii case differs", "Alice@Example.COM", "alice@example.com", true},
		{"surrounding whitespace", "  bob@x.de  ", "bob@x.de", true},
		// The reason it is ToLower and not a full case fold: folding maps ß to ss, and these are two
		// real mailboxes. Merging them would hand one person the other's threads.
		{"eszett is not ss", "strasse@x.de", "straße@x.de", false},
		// The reason no local-part cleverness is applied: which transformations are safe is provider
		// policy, and guessing wrong merges real mailboxes.
		{"gmail dots are significant here", "a.b@x.de", "ab@x.de", false},
		{"plus tags are significant here", "a+tag@x.de", "a@x.de", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := FoldEmail(tc.a) == FoldEmail(tc.b); got != tc.same {
				t.Errorf("FoldEmail(%q)==FoldEmail(%q) = %v, want %v", tc.a, tc.b, got, tc.same)
			}
		})
	}
}

// TestCreateUser_BoundsEveryInput covers the degenerate and adversarial edges of each field, on both
// sides of every threshold.
func TestCreateUser_BoundsEveryInput(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	valid := func(mut func(*CreateUserInput)) CreateUserInput {
		in := CreateUserInput{
			Email: "ok@example.test", DisplayName: "Ok Person",
			RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
		}
		mut(&in)
		return in
	}
	long := func(n int) string { return strings.Repeat("a", n) }

	for _, tc := range []struct {
		name    string
		in      CreateUserInput
		wantErr bool
	}{
		{"baseline", valid(func(*CreateUserInput) {}), false},

		{"email empty", valid(func(i *CreateUserInput) { i.Email = "" }), true},
		{"email whitespace only", valid(func(i *CreateUserInput) { i.Email = "   " }), true},
		{"email two bytes", valid(func(i *CreateUserInput) { i.Email = "a@" }), true},
		{"email no at sign", valid(func(i *CreateUserInput) { i.Email = "nobody" }), true},
		{"email two at signs", valid(func(i *CreateUserInput) { i.Email = "a@b@c" }), true},
		{"email empty local part", valid(func(i *CreateUserInput) { i.Email = "@x.de" }), true},
		{"email empty domain", valid(func(i *CreateUserInput) { i.Email = "a@" }), true},
		{"email with a space", valid(func(i *CreateUserInput) { i.Email = "a b@x.de" }), true},
		{"email with a newline", valid(func(i *CreateUserInput) { i.Email = "a@x.de\ninjected: header" }), true},
		{"email with a NUL", valid(func(i *CreateUserInput) { i.Email = "a@x\x00.de" }), true},
		// RFC 5321's limit is 254; 254 must pass and 255 must not.
		{"email at the 254-byte limit", valid(func(i *CreateUserInput) { i.Email = long(254-len("@x.de")) + "@x.de" }), false},
		{"email one byte over", valid(func(i *CreateUserInput) { i.Email = long(255-len("@x.de")) + "@x.de" }), true},
		{"email is a megabyte", valid(func(i *CreateUserInput) { i.Email = long(1<<20) + "@x.de" }), true},

		{"name empty", valid(func(i *CreateUserInput) { i.DisplayName = "" }), true},
		{"name whitespace only", valid(func(i *CreateUserInput) { i.DisplayName = " \t " }), true},
		{"name one byte", valid(func(i *CreateUserInput) { i.DisplayName = "A" }), false},
		{"name at the 128-byte limit", valid(func(i *CreateUserInput) { i.DisplayName = long(128) }), false},
		{"name one byte over", valid(func(i *CreateUserInput) { i.DisplayName = long(129) }), true},
		// A newline in a display name would let it inject a line into the audit log or an email header.
		{"name with CRLF", valid(func(i *CreateUserInput) { i.DisplayName = "Real Name\r\nX-Injected: yes" }), true},
		{"name with a NUL", valid(func(i *CreateUserInput) { i.DisplayName = "Real\x00Name" }), true},
		{"name with unicode", valid(func(i *CreateUserInput) { i.DisplayName = "Aria Céleste 日本" }), false},

		{"role empty", valid(func(i *CreateUserInput) { i.RoleName = "" }), true},
		{"role unknown", valid(func(i *CreateUserInput) { i.RoleName = "Wizard" }), true},

		// An empty hash is the one bad value a verifier could plausibly be talked into accepting, so it
		// is refused at the write side as well as the read side.
		{"password hash empty", valid(func(i *CreateUserInput) { i.PasswordHash = "" }), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Each case gets its own email so the unique index does not mask a validation result.
			in := tc.in
			if !tc.wantErr && in.Email == "ok@example.test" {
				in.Email = strings.ReplaceAll(tc.name, " ", "-") + "@example.test"
			}
			_, err := store.CreateUser(ctx, in)
			if tc.wantErr && err == nil {
				t.Errorf("CreateUser accepted %s", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("CreateUser rejected a valid input (%s): %v", tc.name, err)
			}
		})
	}
}

// TestCreateUser_ConcurrentSameEmailDifferingOnlyInCase is the concrete proof of the folded-column
// design, and the race the UNIQUE index has to settle.
//
// Two accounts for one human is not a cosmetic duplicate: each carries its own role, so the owner of
// the de-privileged one hits a 403 wall with no way to explain it. The Ärger pair is the case a
// COLLATE NOCASE implementation would let through.
func TestCreateUser_ConcurrentSameEmailDifferingOnlyInCase(t *testing.T) {
	for _, group := range []struct {
		name     string
		variants []string
	}{
		{"ascii", []string{
			"Ada@Example.COM", "ada@example.com", "ADA@EXAMPLE.COM", "aDa@ExAmPlE.cOm",
			"  ada@example.com  ", "Ada@example.com", "ada@Example.com", "ADA@example.com",
		}},
		{"non-ascii", []string{
			"Ärger@x.de", "ärger@x.de", "ÄRGER@X.DE", "ärger@X.de",
			" Ärger@x.de ", "äRGER@x.DE", "ÄrGeR@x.de", "ärger@x.DE",
		}},
	} {
		t.Run(group.name, func(t *testing.T) {
			store := openTestStore(t)
			ctx := context.Background()

			var wg sync.WaitGroup
			var mu sync.Mutex
			created, exists, other := 0, 0, []error{}
			start := make(chan struct{})
			for _, variant := range group.variants {
				wg.Add(1)
				go func(email string) {
					defer wg.Done()
					<-start
					_, err := store.CreateUser(ctx, CreateUserInput{
						Email: email, DisplayName: "Ada", RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
					})
					mu.Lock()
					defer mu.Unlock()
					switch {
					case err == nil:
						created++
					case errors.Is(err, ErrUserExists):
						exists++
					default:
						other = append(other, err)
					}
				}(variant)
			}
			close(start)
			wg.Wait()

			for _, err := range other {
				t.Errorf("unexpected error: %v — a duplicate must surface as ErrUserExists, not raw constraint text", err)
			}
			if created != 1 {
				t.Errorf("%d accounts were created for one human, want exactly 1", created)
			}
			if exists != len(group.variants)-1 {
				t.Errorf("%d attempts reported ErrUserExists, want %d", exists, len(group.variants)-1)
			}
			if n, err := store.CountUsers(ctx); err != nil || n != 1 {
				t.Errorf("CountUsers = %d (err %v), want 1", n, err)
			}
		})
	}
}

// TestFindByIdentifier_DoesNotFilterSuspended guards a second-order timing oracle.
//
// Filtering status in SQL is the obvious thing to do and it is wrong: a suspended account would then
// return at "unknown email" speed, leaking both that the account exists and that it is suspended. The
// caller must spend the password cost first and check Active() afterwards.
func TestFindByIdentifier_DoesNotFilterSuspended(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	id := seedUser(t, store, "suspendedlookup")
	if _, err := store.UpdateUser(ctx, id, UpdateUserInput{
		DisplayName: "Suspended", RoleName: authz.RoleUser, Status: UserStatusSuspended,
	}, authz.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	user, found, err := store.FindByIdentifier(ctx, FoldEmail("suspendedlookup@example.test"))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("a suspended account must still be FOUND, or the login path returns at unknown-email speed and leaks that it exists")
	}
	if user.Active() {
		t.Error("Active() is true for a suspended user")
	}

	t.Run("a genuinely unknown email is simply not found", func(t *testing.T) {
		if _, found, err := store.FindByIdentifier(ctx, "nobody@example.test"); err != nil || found {
			t.Errorf("found=%v err=%v, want false/nil", found, err)
		}
	})
	t.Run("an empty folded email is not a wildcard", func(t *testing.T) {
		if _, found, err := store.FindByIdentifier(ctx, ""); err != nil || found {
			t.Errorf("found=%v err=%v for an empty email, want false/nil", found, err)
		}
	})
}

// TestClaimFirstUser_ConcurrentAttemptsYieldExactlyOneAdmin.
//
// SetMaxOpenConns(1) makes a Go-level check-then-insert very hard to FAIL today, which is exactly why
// the assertion is on the RESULT rather than on the implementation: it keeps its value on the day
// somebody raises the pool size, when a check-then-insert would become a live double-admin bug.
func TestClaimFirstUser_ConcurrentAttemptsYieldExactlyOneAdmin(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	const attempts = 32
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimed, refused, other := 0, 0, []error{}
	start := make(chan struct{})
	for i := range attempts {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			<-start
			_, err := store.ClaimFirstUser(ctx, CreateUserInput{
				Email:        "claimer" + string(rune('a'+n%26)) + string(rune('a'+n/26)) + "@example.test",
				DisplayName:  "Claimer",
				RoleName:     authz.RoleAdmin,
				PasswordHash: testPasswordHash,
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				claimed++
			case errors.Is(err, ErrUserExists):
				refused++
			default:
				other = append(other, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	for _, err := range other {
		t.Errorf("unexpected claim error: %v", err)
	}
	if claimed != 1 {
		t.Errorf("%d claims succeeded, want exactly 1 — an instance with two admins was never agreed to", claimed)
	}
	if refused != attempts-1 {
		t.Errorf("%d claims were refused, want %d", refused, attempts-1)
	}
	users, err := store.ListUsers(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Fatalf("the directory holds %d users after a contested claim, want 1", len(users))
	}
	if users[0].RoleName != authz.RoleAdmin {
		t.Errorf("the claimed account holds role %q, want %q", users[0].RoleName, authz.RoleAdmin)
	}
}

// TestClaimFirstUser_RefusesOnceClaimed, including the same-email retry, which must hit the uniqueness
// backstop rather than panicking or reporting something a client should not see.
func TestClaimFirstUser_RefusesOnceClaimed(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	in := CreateUserInput{
		Email: "first@example.test", DisplayName: "First",
		RoleName: authz.RoleAdmin, PasswordHash: testPasswordHash,
	}
	if _, err := store.ClaimFirstUser(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimFirstUser(ctx, in); !errors.Is(err, ErrUserExists) {
		t.Errorf("a second claim with the same email = %v, want ErrUserExists", err)
	}
	other := in
	other.Email = "second@example.test"
	if _, err := store.ClaimFirstUser(ctx, other); !errors.Is(err, ErrUserExists) {
		t.Errorf("a second claim with a different email = %v, want ErrUserExists — the instance is already claimed", err)
	}
}

// TestUserDirectory_RefusesToStrandTheInstanceWithoutAnAdmin.
//
// Demoting, suspending or deleting the last Admin would lock everyone out of a surface only an Admin
// can reach, with no recovery path short of editing the database by hand.
func TestUserDirectory_RefusesToStrandTheInstanceWithoutAnAdmin(t *testing.T) {
	ctx := context.Background()
	newStoreWithOneAdmin := func(t *testing.T) (*SQLiteChatSessionStore, string) {
		store := openTestStore(t)
		admin, err := store.ClaimFirstUser(ctx, CreateUserInput{
			Email: "admin@example.test", DisplayName: "Admin",
			RoleName: authz.RoleAdmin, PasswordHash: testPasswordHash,
		})
		if err != nil {
			t.Fatal(err)
		}
		return store, admin.ID
	}

	t.Run("demoting the last admin is refused", func(t *testing.T) {
		store, admin := newStoreWithOneAdmin(t)
		_, err := store.UpdateUser(ctx, admin, UpdateUserInput{
			DisplayName: "Admin", RoleName: authz.RoleUser, Status: UserStatusActive,
		}, authz.RoleAdmin)
		if !errors.Is(err, ErrLastAdmin) {
			t.Errorf("demoting the last admin = %v, want ErrLastAdmin", err)
		}
	})
	t.Run("suspending the last admin is refused", func(t *testing.T) {
		store, admin := newStoreWithOneAdmin(t)
		_, err := store.UpdateUser(ctx, admin, UpdateUserInput{
			DisplayName: "Admin", RoleName: authz.RoleAdmin, Status: UserStatusSuspended,
		}, authz.RoleAdmin)
		if !errors.Is(err, ErrLastAdmin) {
			t.Errorf("suspending the last admin = %v, want ErrLastAdmin", err)
		}
	})
	t.Run("deleting the last admin is refused", func(t *testing.T) {
		store, admin := newStoreWithOneAdmin(t)
		if err := store.DeleteUser(ctx, admin, authz.RoleAdmin); !errors.Is(err, ErrLastAdmin) {
			t.Errorf("deleting the last admin = %v, want ErrLastAdmin", err)
		}
	})
	t.Run("a SECOND admin makes all three allowed", func(t *testing.T) {
		store, admin := newStoreWithOneAdmin(t)
		if _, err := store.CreateUser(ctx, CreateUserInput{
			Email: "admin2@example.test", DisplayName: "Admin Two",
			RoleName: authz.RoleAdmin, PasswordHash: testPasswordHash,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.UpdateUser(ctx, admin, UpdateUserInput{
			DisplayName: "Admin", RoleName: authz.RoleUser, Status: UserStatusActive,
		}, authz.RoleAdmin); err != nil {
			t.Errorf("demoting one of two admins must be allowed: %v", err)
		}
	})
	t.Run("a SUSPENDED second admin does not count as cover", func(t *testing.T) {
		store, admin := newStoreWithOneAdmin(t)
		second, err := store.CreateUser(ctx, CreateUserInput{
			Email: "admin3@example.test", DisplayName: "Admin Three",
			RoleName: authz.RoleAdmin, PasswordHash: testPasswordHash,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.UpdateUser(ctx, second.ID, UpdateUserInput{
			DisplayName: "Admin Three", RoleName: authz.RoleAdmin, Status: UserStatusSuspended,
		}, authz.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		if err := store.DeleteUser(ctx, admin, authz.RoleAdmin); !errors.Is(err, ErrLastAdmin) {
			t.Errorf("deleting the only ACTIVE admin = %v, want ErrLastAdmin — a suspended admin cannot sign in to fix anything", err)
		}
	})
}

// TestUserStore_MissingIdsAreRefusedNotTreatedAsWildcards. An empty owner reaching a WHERE clause is
// the one mistake in this package that would be catastrophic rather than merely wrong.
func TestUserStore_MissingIdsAreRefusedNotTreatedAsWildcards(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedUser(t, store, "present")

	if _, err := store.GetUser(ctx, ""); !errors.Is(err, ErrUserIDRequired) {
		t.Errorf("GetUser(\"\") = %v, want ErrUserIDRequired", err)
	}
	if _, err := store.ListChatSessions(ctx, "", 0); !errors.Is(err, ErrUserIDRequired) {
		t.Errorf("ListChatSessions with no owner = %v, want ErrUserIDRequired; returning every session would be a cross-user leak", err)
	}
	if _, err := store.CreateChatSession(ctx, ""); !errors.Is(err, ErrUserIDRequired) {
		t.Errorf("CreateChatSession with no owner = %v, want ErrUserIDRequired", err)
	}
	if err := store.UpsertUserPrefs(ctx, "", DefaultUserPrefs()); !errors.Is(err, ErrUserIDRequired) {
		t.Errorf("UpsertUserPrefs with no owner = %v, want ErrUserIDRequired", err)
	}
	if err := store.UpsertFSEProfile(ctx, "", FSEProfile{DisplayName: "x"}); !errors.Is(err, ErrUserIDRequired) {
		t.Errorf("UpsertFSEProfile with no owner = %v, want ErrUserIDRequired", err)
	}
	if _, err := store.GetUser(ctx, "usr_does_not_exist"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("GetUser on a missing id = %v, want ErrUserNotFound", err)
	}
}

// TestListChatSessions_IsScopedToOneOwner is the cross-user leak check. It is cheap and it is the thing
// the whole re-key exists to make true.
func TestListChatSessions_IsScopedToOneOwner(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	alice := seedUser(t, store, "scopealice")
	bob := seedUser(t, store, "scopebob")
	for range 3 {
		if _, err := store.CreateChatSession(ctx, alice); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateChatSession(ctx, bob); err != nil {
		t.Fatal(err)
	}

	mine, err := store.ListChatSessions(ctx, alice, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 3 {
		t.Errorf("alice sees %d sessions, want 3", len(mine))
	}
	for _, s := range mine {
		if s.UserID != alice {
			t.Errorf("alice's listing contains a session owned by %q", s.UserID)
		}
	}
	theirs, err := store.ListChatSessions(ctx, bob, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(theirs) != 1 {
		t.Errorf("bob sees %d sessions, want 1", len(theirs))
	}
}

// TestNewUserID_IsOpaqueAndShapedForTheAuditAllowlist. The shape is not cosmetic: pkg/obs shape-checks
// a KindID value, so an id outside this form would be dropped from the audit trail -- silently losing
// the actor on exactly the records where it matters.
func TestNewUserID_IsOpaqueAndShapedForTheAuditAllowlist(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 500 {
		id, err := NewUserID()
		if err != nil {
			t.Fatal(err)
		}
		if seen[id] {
			t.Fatalf("NewUserID repeated a value: %q", id)
		}
		seen[id] = true
		if !strings.HasPrefix(id, "usr_") || len(id) != len("usr_")+32 {
			t.Fatalf("NewUserID shape = %q, want usr_ + 32 hex", id)
		}
		for _, r := range strings.TrimPrefix(id, "usr_") {
			if !strings.ContainsRune("0123456789abcdef", r) {
				t.Fatalf("NewUserID is not lowercase hex: %q", id)
			}
		}
	}
}

// TestValidateUsername_EnforcesTheRuleThatKeepsNamespacesDisjoint.
//
// The "@" prohibition is the load-bearing one. Without it a username could be made equal to somebody
// else's email, and then one typed identifier would resolve to two accounts — which one won would
// depend on query-plan order. Everything else here is ordinary bounding.
func TestValidateUsername_EnforcesTheRuleThatKeepsNamespacesDisjoint(t *testing.T) {
	t.Parallel()
	long := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name    string
		input   string
		wantErr bool
		folded  string
	}{
		{name: "empty means none", input: "", folded: ""},
		{name: "whitespace only means none", input: "   ", folded: ""},
		{name: "folded to lower", input: "AdaL", folded: "adal"},
		{name: "trimmed", input: "  adal  ", folded: "adal"},
		{name: "unicode folds too", input: "Ärger", folded: "ärger"},
		{name: "dots and dashes are fine", input: "ada.lovelace-1", folded: "ada.lovelace-1"},
		{name: "two bytes", input: "ab", folded: "ab"},
		{name: "one byte", input: "a", wantErr: true},
		{name: "at the ceiling", input: long(64), folded: long(64)},
		{name: "one over the ceiling", input: long(65), wantErr: true},

		// The rule that matters.
		{name: "an at-sign is refused", input: "ada@example.test", wantErr: true},
		{name: "an at-sign anywhere is refused", input: "a@b", wantErr: true},

		{name: "a space is refused", input: "ada lovelace", wantErr: true},
		{name: "a newline is refused", input: "ada\nlovelace", wantErr: true},
		{name: "a NUL is refused", input: "ada\x00l", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folded, err := ValidateUsername(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Errorf("ValidateUsername(%q) was accepted", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateUsername(%q) = %v", tc.input, err)
			}
			if folded != tc.folded {
				t.Errorf("folded = %q, want %q", folded, tc.folded)
			}
		})
	}
}

// TestIdentifierNamespacesCannotCollide is the invariant that lets FindByIdentifier be ONE query.
//
// If a username could equal an email, a single predicate over both columns could match two rows and
// the winner would be whichever the query plan reached first. The two validators are complementary on
// exactly one character, and this asserts that rather than trusting it.
func TestIdentifierNamespacesCannotCollide(t *testing.T) {
	t.Parallel()
	for _, candidate := range []string{
		"ada@example.test", "a@b", "x@y.z", "UPPER@EXAMPLE.TEST", "first.last+tag@sub.example.co.uk",
	} {
		if _, err := ValidateUsername(candidate); err == nil {
			t.Errorf("%q is valid as BOTH a username and an email shape — the namespaces overlap", candidate)
		}
	}
	for _, candidate := range []string{"ada", "ada.lovelace", "ada-1", "ärger"} {
		if _, err := ValidateEmail(candidate); err == nil {
			t.Errorf("%q is valid as an email although it has no at-sign", candidate)
		}
	}
}

// TestFindByIdentifier_ResolvesEitherIdentifierAndNothingElse.
func TestFindByIdentifier_ResolvesEitherIdentifierAndNothingElse(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	created, err := store.CreateUser(ctx, CreateUserInput{
		Email: "Ada@Example.TEST", Username: "AdaL", DisplayName: "Ada",
		RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// An account with NO username, to prove the optional case still resolves by email and that a NULL
	// username does not match an empty lookup.
	if _, err := store.CreateUser(ctx, CreateUserInput{
		Email: "grace@example.test", DisplayName: "Grace",
		RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
	}); err != nil {
		t.Fatalf("create without a username: %v", err)
	}

	for _, tc := range []struct {
		name   string
		typed  string
		wantID string
	}{
		{"the email as typed", "Ada@Example.TEST", created.ID},
		{"the email in another case", "ada@example.test", created.ID},
		{"the username as typed", "AdaL", created.ID},
		{"the username in another case", "adal", created.ID},
		{"the username with padding", "  adal  ", created.ID},
		{"an account with no username, by email", "grace@example.test", ""},
		{"an unknown identifier", "nobody", ""},
		{"an unknown email", "nobody@example.test", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folded := FoldUsername(tc.typed)
			user, found, err := store.FindByIdentifier(ctx, folded)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.wantID != "":
				if !found || user.ID != tc.wantID {
					t.Errorf("found=%v id=%q, want %q", found, user.ID, tc.wantID)
				}
			case tc.name == "an account with no username, by email":
				if !found {
					t.Error("an account without a username must still resolve by its email")
				}
			default:
				if found {
					t.Errorf("%q resolved to %q", tc.typed, user.ID)
				}
			}
		})
	}

	// THE CASE A NULL USERNAME EXISTS TO PREVENT: a second account with no username must not collide
	// with the first on the unique index.
	t.Run("many accounts may share having no username", func(t *testing.T) {
		for _, email := range []string{"a@example.test", "b@example.test", "c@example.test"} {
			if _, err := store.CreateUser(ctx, CreateUserInput{
				Email: email, DisplayName: "X", RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
			}); err != nil {
				t.Fatalf("create %s without a username: %v", email, err)
			}
		}
	})

	t.Run("but a username is unique, case-insensitively", func(t *testing.T) {
		_, err := store.CreateUser(ctx, CreateUserInput{
			Email: "other@example.test", Username: "ADAL", DisplayName: "Other",
			RoleName: authz.RoleUser, PasswordHash: testPasswordHash,
		})
		if !errors.Is(err, ErrUsernameTaken) {
			t.Errorf("a duplicate username = %v, want ErrUsernameTaken", err)
		}
	})

	// An empty lookup must never resolve to the account that has no username.
	t.Run("an empty identifier resolves to nobody", func(t *testing.T) {
		if _, found, err := store.FindByIdentifier(ctx, ""); err != nil || found {
			t.Errorf("found=%v err=%v for an empty identifier", found, err)
		}
	})
}

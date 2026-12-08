package storage

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"patronus/pkg/authz"
)

// createTimedSession opens a session with a CLOCK DEADLINE, which is what the expiry tests below need.
//
// PRODUCTION DOES NOT DO THIS ANY MORE -- pkg/api passes NoTimeExpiry, and the network is what bounds a
// session. The mechanism is kept because reinstating a time cap must stay one constant away, and these
// tests are the only thing that keeps it working. TestCreateAuthSession_NoTimeExpiryNeverExpires covers
// what production actually issues.
func createTimedSession(ctx context.Context, store *SQLiteChatSessionStore,
	userID, token, replacing string, issued time.Time) (time.Time, error) {
	return store.CreateAuthSession(ctx, NewSessionInput{
		UserID: userID, Token: token, Replacing: replacing, Now: issued, Lifetime: AuthSessionTTL,
	})
}

// lookup resolves a token with NO network constraint on either side, which is how every test in this
// file but the network ones wants it: they are about expiry, caps and fixation, and must not go red
// because the machine running them is on a different Wi-Fi today. The network rule has its own tests.
func lookup(ctx context.Context, store *SQLiteChatSessionStore,
	token string, now time.Time) (AuthSession, error) {
	return store.LookupAuthSession(ctx, token, now, "")
}

func mustToken(t *testing.T) string {
	t.Helper()
	token, err := newTestToken()
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	return token
}

// TestLookupAuthSession_EveryFailureIsIndistinguishable is the central contract of the auth path.
//
// Unknown, garbage, expired, deleted and suspended must all produce the SAME result, because any
// difference becomes something a caller can branch on, log differently, or time. The zero value plus a
// nil error is the only answer; in particular sql.ErrNoRows must never escape, because a caller that
// sees an error where another sees a clean miss has been handed an oracle.
func TestLookupAuthSession_EveryFailureIsIndistinguishable(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)

	live := seedUser(t, store, "live")
	liveToken := mustToken(t)
	if _, err := createTimedSession(ctx, store, live, liveToken, "", now); err != nil {
		t.Fatal(err)
	}

	expiredUser := seedUser(t, store, "expired")
	expiredToken := mustToken(t)
	if _, err := createTimedSession(ctx, store, expiredUser, expiredToken, "", now.Add(-AuthSessionTTL-time.Hour)); err != nil {
		t.Fatal(err)
	}

	deletedUser := seedUser(t, store, "deleted")
	deletedToken := mustToken(t)
	if _, err := createTimedSession(ctx, store, deletedUser, deletedToken, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `DELETE FROM users WHERE user_id = ?`, deletedUser); err != nil {
		t.Fatal(err)
	}

	suspendedUser := seedUser(t, store, "suspended")
	suspendedToken := mustToken(t)
	if _, err := createTimedSession(ctx, store, suspendedUser, suspendedToken, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE users SET status = ? WHERE user_id = ?`,
		UserStatusSuspended, suspendedUser); err != nil {
		t.Fatal(err)
	}

	// Sanity: the one token that should work, works. Without this the table below could pass because
	// nothing ever resolves.
	if got, err := lookup(ctx, store, liveToken, now); err != nil || got.UserID != live {
		t.Fatalf("a live token must resolve: got %+v err %v", got, err)
	}

	for _, tc := range []struct{ name, token string }{
		{"unknown token", "pas_" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		{"empty token", ""},
		{"garbage", "not-a-token-at-all"},
		{"whitespace", "   "},
		{"right prefix wrong length", "pas_abc"},
		{"huge", string(make([]byte, 1<<20))},
		{"unicode", "pas_ÿÿÿÿ"},
		{"sql-ish", "pas_' OR 1=1 --"},
		{"expired by an hour", expiredToken},
		{"owner deleted", deletedToken},
		{"owner suspended", suspendedToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookup(ctx, store, tc.token, now)
			if err != nil {
				t.Fatalf("err = %v, want nil — a failed lookup is not a storage fault, and an error here is an oracle", err)
			}
			if !reflect.DeepEqual(got, AuthSession{}) {
				t.Errorf("session = %+v, want the zero value", got)
			}
			if got.Valid() {
				t.Error("Valid() is true for a session that does not exist")
			}
		})
	}
}

// TestLookupAuthSession_ExpiryBoundary pins both sides of the comparison, and carries the one case that
// justifies expires_at being an INTEGER column.
//
// The round-fraction case is the important one. formatSQLiteTime writes RFC3339Nano, which TRIMS
// trailing zeros, so as text "...T12:00:00Z" compares GREATER than "...T12:00:00.5Z" — 'Z' (0x5A) beats
// '.' (0x2E). A string-compared expiry would therefore read a long-dead session as live whenever its
// expiry happened to land on a whole second. chat_archive.go's SweepForCompression still has that bug,
// where the cost is compressing the wrong session; here it would be an authentication bypass.
func TestLookupAuthSession_ExpiryBoundary(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "boundary")

	// A login at this instant expires exactly AuthSessionTTL later.
	issued := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
	token := mustToken(t)
	expiresAt, err := createTimedSession(ctx, store, user, token, "", issued)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		now  time.Time
		want bool
	}{
		{"one nanosecond before expiry", expiresAt.Add(-time.Nanosecond), true},
		{"exactly at expiry", expiresAt, false},
		{"one nanosecond after expiry", expiresAt.Add(time.Nanosecond), false},
		{"long after expiry", expiresAt.Add(72 * time.Hour), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookup(ctx, store, token, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			if got.Valid() != tc.want {
				t.Errorf("Valid() = %v at %s, want %v", got.Valid(), tc.now, tc.want)
			}
		})
	}

	t.Run("a whole-second expiry is not readable after it passes", func(t *testing.T) {
		// Force an expiry with a zero fraction, which is what RFC3339Nano would render without any
		// decimal part at all, and then ask half a second later.
		roundExpiry := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
		roundToken := mustToken(t)
		if _, err := createTimedSession(ctx, store, user, roundToken, "", roundExpiry.Add(-AuthSessionTTL)); err != nil {
			t.Fatal(err)
		}
		got, err := lookup(ctx, store, roundToken, roundExpiry.Add(500*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		if got.Valid() {
			t.Error("a session whose expiry fell on a whole second read as LIVE half a second later — expires_at is being compared as text, which is an authentication bypass")
		}
	})
}

// TestLookupAuthSession_DoesNotWriteOnRead guards two things at once: that an expired row is filtered
// rather than deleted, and that resolving identity never turns a GET into a write. On a
// SetMaxOpenConns(1) database a read-path write serializes every request behind a write lock.
func TestLookupAuthSession_DoesNotWriteOnRead(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "readonly")
	now := time.Now().UTC()
	token := mustToken(t)
	if _, err := createTimedSession(ctx, store, user, token, "", now.Add(-AuthSessionTTL-time.Minute)); err != nil {
		t.Fatal(err)
	}

	dataVersion := func() int {
		var v int
		if err := store.db.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v); err != nil {
			t.Fatalf("data_version: %v", err)
		}
		return v
	}
	before := dataVersion()
	for range 100 {
		if _, err := lookup(ctx, store, token, now); err != nil {
			t.Fatal(err)
		}
	}
	if after := dataVersion(); after != before {
		t.Errorf("data_version moved %d -> %d: looking a session up wrote to the database", before, after)
	}
	if got, err := store.CountAuthSessionsForUser(ctx, user); err != nil || got != 1 {
		t.Errorf("the expired row was deleted on read (count=%d, err=%v); expiry must be a filter, not a write", got, err)
	}
}

// TestAuthSession_UserDeletedMidFlight is the race the single-JOIN lookup exists to make
// unrepresentable.
//
// A two-query implementation — resolve the session, then resolve the user — has a window in which the
// user vanishes between the two. Both natural handlings of that are wrong: returning a partially filled
// struct hands the caller a blank RoleName, which anything that "defaults" an empty role to User would
// turn into chat access for a deleted account; returning an error turns a routine race into a 500.
func TestAuthSession_UserDeletedMidFlight(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const workers = 8
	users := make([]string, workers)
	tokens := make([]string, workers)
	for i := range workers {
		users[i] = seedUser(t, store, "racer"+string(rune('a'+i)))
		tokens[i] = mustToken(t)
		if _, err := createTimedSession(ctx, store, users[i], tokens[i], "", now); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	bad := make(chan string, workers*64)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			for range 40 {
				got, err := lookup(ctx, store, tokens[idx], now)
				if err != nil {
					bad <- "lookup returned an error during a delete race: " + err.Error()
					return
				}
				// The ONLY two acceptable shapes.
				if got.Valid() {
					if got.RoleName == "" || got.DisplayName == "" {
						bad <- "a valid session came back with an empty role or name — the user was resolved separately from the session"
						return
					}
				} else if !reflect.DeepEqual(got, AuthSession{}) {
					bad <- "an invalid session came back partially populated"
					return
				}
			}
		}(i)
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, _ = store.db.ExecContext(ctx, `DELETE FROM users WHERE user_id = ?`, users[idx])
		}(i)
	}
	close(start)
	wg.Wait()
	close(bad)
	for msg := range bad {
		t.Error(msg)
	}
}

// TestDeleteAuthSession_RevokesForRealAndIsIdempotent covers the capability the old cookie could not
// have at all: Revoke() existed in pkg/api/admin_auth.go and no route ever called it, because with no
// server-side record there was nothing to revoke against.
//
// Logout is also the ONE deliberate exception to this package's fail-closed habit: it must succeed on
// an unknown token. A sign-out that errors once the session has already expired is a dead end for the
// person pressing the button, and refusing to confirm would reveal whether the token was real.
func TestDeleteAuthSession_RevokesForRealAndIsIdempotent(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "logout")
	now := time.Now().UTC()
	token := mustToken(t)
	if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
		t.Fatal(err)
	}
	if got, _ := lookup(ctx, store, token, now); !got.Valid() {
		t.Fatal("the fixture session does not resolve")
	}

	if err := store.DeleteAuthSession(ctx, token); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if got, err := lookup(ctx, store, token, now); err != nil || got.Valid() {
		t.Error("the token still resolves after logout — the revocation was cosmetic")
	}
	// Twice more: once on a now-unknown token, once on an empty one.
	if err := store.DeleteAuthSession(ctx, token); err != nil {
		t.Errorf("a second logout must not error: %v", err)
	}
	if err := store.DeleteAuthSession(ctx, ""); err != nil {
		t.Errorf("logging out with no cookie must not error: %v", err)
	}
}

// TestCreateAuthSession_ReplacesThePresentedToken covers session fixation.
//
// Signing in while the browser still holds a live session for someone else must not leave that session
// alive, or the browser ends up holding valid credentials for an account it is no longer signed in as.
func TestCreateAuthSession_ReplacesThePresentedToken(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	alice := seedUser(t, store, "alice")
	bob := seedUser(t, store, "bob")

	aliceToken := mustToken(t)
	if _, err := createTimedSession(ctx, store, alice, aliceToken, "", now); err != nil {
		t.Fatal(err)
	}
	bobToken := mustToken(t)
	if _, err := createTimedSession(ctx, store, bob, bobToken, aliceToken, now); err != nil {
		t.Fatal(err)
	}

	if got, _ := lookup(ctx, store, aliceToken, now); got.Valid() {
		t.Error("alice's session survived bob signing in from the same browser")
	}
	if got, _ := lookup(ctx, store, bobToken, now); got.UserID != bob {
		t.Error("bob's new session does not resolve")
	}
}

// TestCreateAuthSession_CapsSessionsPerUserAndEvictsTheOldest replaces the bound that
// maxElevatedSessions used to provide.
//
// The eviction DIRECTION is the point. The old cap failed the wrong way — at 256 elevated sessions a
// NEW escalation was refused, indistinguishably from a wrong passcode — so this one drops the oldest
// instead. An ORDER BY typo here would delete the session that was just created and log the user out at
// the instant they logged in, which no functional test of login would notice.
func TestCreateAuthSession_CapsSessionsPerUserAndEvictsTheOldest(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "many")
	base := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)

	tokens := make([]string, 0, maxSessionsPerUser+5)
	for i := range maxSessionsPerUser + 5 {
		token := mustToken(t)
		tokens = append(tokens, token)
		// Distinct created_at values so "oldest" is well defined.
		if _, err := createTimedSession(ctx, store, user, token, "", base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("create session %d: %v", i, err)
		}
	}

	count, err := store.CountAuthSessionsForUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if count != maxSessionsPerUser {
		t.Errorf("user holds %d sessions, want the cap of %d", count, maxSessionsPerUser)
	}

	// The newest must still work; the five oldest must be gone.
	newest := tokens[len(tokens)-1]
	at := base.Add(time.Duration(len(tokens)) * time.Minute)
	if got, _ := lookup(ctx, store, newest, at); !got.Valid() {
		t.Error("the most recently created session was evicted — the cap is dropping the wrong end")
	}
	for i := range 5 {
		if got, _ := lookup(ctx, store, tokens[i], at); got.Valid() {
			t.Errorf("session %d should have been evicted as oldest but still resolves", i)
		}
	}
}

// TestPruneExpiredAuthSessions_KeepsLiveOnes. A sign inversion here would be a self-inflicted mass
// logout, and nothing else in the suite would notice because the lookup filters expiry independently.
func TestPruneExpiredAuthSessions_KeepsLiveOnes(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)

	liveTokens := make([]string, 0, 5)
	for i := range 5 {
		user := seedUser(t, store, "livepruner"+string(rune('a'+i)))
		token := mustToken(t)
		if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
			t.Fatal(err)
		}
		liveTokens = append(liveTokens, token)
	}
	for i := range 12 {
		user := seedUser(t, store, "deadpruner"+string(rune('a'+i)))
		if _, err := createTimedSession(ctx, store, user, mustToken(t), "", now.Add(-AuthSessionTTL-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := store.PruneExpiredAuthSessions(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 12 {
		t.Errorf("pruned %d rows, want 12", removed)
	}
	for i, token := range liveTokens {
		if got, _ := lookup(ctx, store, token, now); !got.Valid() {
			t.Errorf("live session %d was pruned", i)
		}
	}

	// Idempotent: a second prune with nothing to do removes nothing.
	if again, err := store.PruneExpiredAuthSessions(ctx, now); err != nil || again != 0 {
		t.Errorf("second prune removed %d rows (err %v), want 0", again, err)
	}
}

// TestSuspendAndPasswordChange_RevokeSessions. Both of these are advisory unless they end the sessions
// the credential already opened: an operator who suspends somebody reasonably believes their access is
// cut, and a password changed BECAUSE it leaked must not leave the leaked session alive.
func TestSuspendAndPasswordChange_RevokeSessions(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("suspension", func(t *testing.T) {
		user := seedUser(t, store, "tosuspend")
		token := mustToken(t)
		if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
			t.Fatal(err)
		}
		if _, err := store.UpdateUser(ctx, user, UpdateUserInput{
			DisplayName: "To Suspend", RoleName: authz.RoleUser, Status: UserStatusSuspended,
		}, authz.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		if n, _ := store.CountAuthSessionsForUser(ctx, user); n != 0 {
			t.Errorf("a suspended user still holds %d session rows", n)
		}
		if got, _ := lookup(ctx, store, token, now); got.Valid() {
			t.Error("a suspended user's token still resolves")
		}
	})

	t.Run("password change", func(t *testing.T) {
		user := seedUser(t, store, "torotate")
		token := mustToken(t)
		if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
			t.Fatal(err)
		}
		if err := store.SetUserPassword(ctx, SetPasswordInput{
			UserID: user, Hash: testPasswordHash, Temporary: true,
		}); err != nil {
			t.Fatal(err)
		}
		if got, _ := lookup(ctx, store, token, now); got.Valid() {
			t.Error("a session opened with the old password still resolves after a password change")
		}
	})
}

// TestAuthSessions_HammeredConcurrently runs the shared-state paths under the race detector. Anything
// in this package touching auth_sessions is reachable from many in-flight requests at once.
func TestAuthSessions_HammeredConcurrently(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const workers = 12
	users := make([]string, workers)
	for i := range workers {
		users[i] = seedUser(t, store, "hammer"+string(rune('a'+i)))
	}

	var wg sync.WaitGroup
	errs := make(chan error, workers*8)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for range 10 {
				token, err := newTestToken()
				if err != nil {
					errs <- err
					return
				}
				if _, err := createTimedSession(ctx, store, users[idx], token, "", now); err != nil {
					errs <- err
					return
				}
				if _, err := lookup(ctx, store, token, now); err != nil {
					errs <- err
					return
				}
				if err := store.DeleteAuthSession(ctx, token); err != nil {
					errs <- err
					return
				}
				if _, err := store.PruneExpiredAuthSessions(ctx, now); err != nil {
					errs <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

package storage

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// openNetworkSession is the counterpart of createTimedSession for the policy production actually uses:
// no clock deadline, a recorded network. Kept separate so neither helper quietly acquires the other's
// lifetime -- the two differ in exactly the field that decides when a session ends.
func openNetworkSession(t *testing.T, store *SQLiteChatSessionStore,
	userID, token, networkID string) {
	t.Helper()
	if _, err := store.CreateAuthSession(context.Background(), NewSessionInput{
		UserID: userID, Token: token, Now: time.Now().UTC(),
		Lifetime: NoTimeExpiry, NetworkID: networkID,
	}); err != nil {
		t.Fatalf("open session on %q: %v", networkID, err)
	}
}

// TestCreateAuthSession_NoTimeExpiryNeverExpires covers what production issues, which no other test in
// this package does -- every one of them asks for AuthSessionTTL.
//
// THE FAR-FUTURE CASES ARE THE POINT. "Never" is stored as a zero in an INTEGER column, and zero is
// less than every real timestamp, so the obvious predicate (`expires_at > ?`) rejects a
// never-expiring session on the very first request. A test that only looked one hour ahead would
// still pass against a store that expired these sessions in 1970.
func TestCreateAuthSession_NoTimeExpiryNeverExpires(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "immortal")
	token := mustToken(t)
	openNetworkSession(t, store, user, token, "192.168.1.0/24")

	for _, tc := range []struct {
		name string
		now  time.Time
	}{
		{"the instant it was issued", time.Now().UTC()},
		{"an hour later", time.Now().UTC().Add(time.Hour)},
		{"past the retired twelve-hour window", time.Now().UTC().Add(AuthSessionTTL + time.Hour)},
		{"a year later", time.Now().UTC().AddDate(1, 0, 0)},
		{"a century later", time.Now().UTC().AddDate(100, 0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.LookupAuthSession(ctx, token, tc.now, "192.168.1.0/24")
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if !got.Valid() || got.UserID != user {
				t.Fatalf("session = %+v, want the owner: a NoTimeExpiry session must not expire", got)
			}
			if !got.ExpiresAt.IsZero() {
				t.Errorf("ExpiresAt = %v, want the zero time — a non-zero value here is a deadline "+
					"the gateway will publish and never enforce", got.ExpiresAt)
			}
		})
	}
}

// TestLookupAuthSession_NetworkRule is the full truth table, both axes, including the two "cannot tell"
// rows that decide whether a Wi-Fi blip signs an FSE out mid-job.
//
// THE TWO EMPTY-STRING ROWS ARE THE WHOLE REASON THE PREDICATE IS THREE CLAUSES AND NOT ONE EQUALITY.
// A plain `s.network_id = ?` would refuse both of them, which means: every session opened before this
// feature existed stops working, and every request made while the routing table is unreadable fails.
// Both would read in production as a mass logout with no cause in any log.
func TestLookupAuthSession_NetworkRule(t *testing.T) {
	const siteA = "192.168.1.0/24"
	const siteB = "10.20.30.0/24"

	for _, tc := range []struct {
		name          string
		stored, asked string
		wantValid     bool
	}{
		{"same network", siteA, siteA, true},
		{"moved to another network", siteA, siteB, false},
		{"session predates the feature, request knows its network", "", siteA, true},
		{"session knows its network, request cannot tell", siteA, "", true},
		{"neither side knows", "", "", true},
		// A prefix that merely CONTAINS the other is still a different network. This guards against
		// somebody "improving" the comparison into a prefix match, which would make a /16 and a /24
		// inside it compare equal and silently stop detecting half of all moves.
		{"a containing prefix is not the same network", "192.168.0.0/16", siteA, false},
		{"case and spacing are not normalised away", siteA, " 192.168.1.0/24", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openTestStore(t)
			ctx := context.Background()
			user := seedUser(t, store, "mover")
			token := mustToken(t)
			openNetworkSession(t, store, user, token, tc.stored)

			got, err := store.LookupAuthSession(ctx, token, time.Now().UTC(), tc.asked)
			if err != nil {
				t.Fatalf("err = %v, want nil — a network mismatch is not a storage fault", err)
			}
			if got.Valid() != tc.wantValid {
				t.Fatalf("Valid() = %v, want %v (stored %q, asked %q)",
					got.Valid(), tc.wantValid, tc.stored, tc.asked)
			}
			// A refusal must be the SAME refusal every other failure produces. If a network mismatch
			// returned a half-populated struct, a caller reading RoleName off it would see "" and
			// anything that defaults an empty role to User would hand out chat access.
			if !tc.wantValid && !reflect.DeepEqual(got, AuthSession{}) {
				t.Errorf("session = %+v, want the zero value", got)
			}
		})
	}
}

// TestLookupAuthSession_RefusalIsNotPermanentUntilTheSweepRuns states a consequence of enforcing the
// rule in the WHERE clause rather than by deleting on read, so nobody later reads the refusal as a
// revocation it is not.
//
// A machine that leaves a network and comes back before the hourly sweep finds its session working
// again. For the purpose asked for -- keep me signed in while I work, sign me out when I leave --
// that is harmless. It is asserted rather than merely documented because the alternative (delete on
// read) is a tempting "simplification" that would make an authenticated GET write to a
// SetMaxOpenConns(1) database.
func TestLookupAuthSession_RefusalIsNotPermanentUntilTheSweepRuns(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "returner")
	token := mustToken(t)
	now := time.Now().UTC()
	openNetworkSession(t, store, user, token, "192.168.1.0/24")

	if got, _ := store.LookupAuthSession(ctx, token, now, "10.0.0.0/24"); got.Valid() {
		t.Fatal("a session must be refused from another network")
	}
	if got, _ := store.LookupAuthSession(ctx, token, now, "192.168.1.0/24"); !got.Valid() {
		t.Error("coming back to the same network before the sweep ran must not have cost the session — " +
			"the lookup must not delete on read")
	}
}

// TestPruneExpiredAuthSessions_KeepsNeverExpiringSessions is the regression for the `expires_at <> 0`
// guard, and it is the single most destructive bug this feature could have shipped.
//
// Every production session now stores zero for "never". Zero is less than every real timestamp, so a
// prune written as `expires_at <= ?` -- which is exactly what it was before this change -- deletes
// EVERY SESSION ON THE INSTANCE the first time the sweeper runs. The symptom is "everybody was logged
// out an hour after the deploy" with a cheerful log line reporting how many rows it cleaned up.
func TestPruneExpiredAuthSessions_KeepsNeverExpiringSessions(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	user := seedUser(t, store, "kept")
	live := mustToken(t)
	openNetworkSession(t, store, user, live, "192.168.1.0/24")

	// One genuinely expired, time-bounded session, so the prune has something real to do and the test
	// cannot pass by pruning nothing at all.
	stale := mustToken(t)
	if _, err := createTimedSession(ctx, store, user, stale, "", now.Add(-AuthSessionTTL-time.Hour)); err != nil {
		t.Fatal(err)
	}

	removed, err := store.PruneExpiredAuthSessions(ctx, now)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if removed != 1 {
		t.Errorf("pruned %d rows, want exactly 1 — the never-expiring session must survive", removed)
	}
	if got, _ := store.LookupAuthSession(ctx, live, now, "192.168.1.0/24"); !got.Valid() {
		t.Error("the never-expiring session was pruned: every signed-in person on the instance would " +
			"have been logged out by the first sweep")
	}
	if got, _ := lookup(ctx, store, stale, now); got.Valid() {
		t.Error("the expired session survived the prune")
	}
}

// TestPruneForeignNetworkSessions covers what the sweeper collects and, more importantly, what it must
// leave alone. The destructive direction is a prune that deletes rows it should not: an inverted
// comparison, or treating "cannot tell" as a network of its own, logs out everybody on the instance.
func TestPruneForeignNetworkSessions(t *testing.T) {
	const here = "192.168.1.0/24"
	const elsewhere = "10.20.30.0/24"

	t.Run("collects sessions from another network and keeps the rest", func(t *testing.T) {
		store := openTestStore(t)
		ctx := context.Background()
		user := seedUser(t, store, "swept")

		mine := mustToken(t)
		openNetworkSession(t, store, user, mine, here)
		theirs := mustToken(t)
		openNetworkSession(t, store, user, theirs, elsewhere)
		unknown := mustToken(t)
		openNetworkSession(t, store, user, unknown, "")

		removed, err := store.PruneForeignNetworkSessions(ctx, here)
		if err != nil {
			t.Fatalf("prune: %v", err)
		}
		if removed != 1 {
			t.Errorf("pruned %d rows, want 1", removed)
		}
		now := time.Now().UTC()
		if got, _ := store.LookupAuthSession(ctx, mine, now, here); !got.Valid() {
			t.Error("the session on THIS network was collected — an inverted comparison")
		}
		// The no-network row survives on purpose: it is a session from before the feature, or one
		// opened while the routing table was unreadable, and neither is evidence of a move.
		if got, _ := store.LookupAuthSession(ctx, unknown, now, here); !got.Valid() {
			t.Error("a session with no recorded network was collected — \"cannot tell\" is not a move")
		}
		if got, _ := store.LookupAuthSession(ctx, theirs, now, ""); got.Valid() {
			t.Error("the foreign session survived; asked with no network constraint, so this is the row itself")
		}
	})

	t.Run("an unknown current network collects nothing", func(t *testing.T) {
		store := openTestStore(t)
		ctx := context.Background()
		user := seedUser(t, store, "unknown-now")
		for _, network := range []string{here, elsewhere, ""} {
			openNetworkSession(t, store, user, mustToken(t), network)
		}

		// This is the failure mode that matters: the sweeper runs while the probe cannot read the
		// routing table. Treating "" as a network would make every stored network foreign and delete
		// the lot.
		removed, err := store.PruneForeignNetworkSessions(ctx, "")
		if err != nil {
			t.Fatalf("prune: %v", err)
		}
		if removed != 0 {
			t.Fatalf("pruned %d rows with an unknown current network, want 0 — a probe failure must "+
				"not log out the whole instance", removed)
		}
		if count, err := store.CountAuthSessionsForUser(ctx, user); err != nil || count != 3 {
			t.Errorf("sessions = %d err=%v, want all 3 intact", count, err)
		}
	})

	t.Run("is idempotent", func(t *testing.T) {
		store := openTestStore(t)
		ctx := context.Background()
		user := seedUser(t, store, "twice")
		openNetworkSession(t, store, user, mustToken(t), elsewhere)

		if removed, err := store.PruneForeignNetworkSessions(ctx, here); err != nil || removed != 1 {
			t.Fatalf("first prune = %d err=%v, want 1", removed, err)
		}
		if removed, err := store.PruneForeignNetworkSessions(ctx, here); err != nil || removed != 0 {
			t.Errorf("second prune = %d err=%v, want 0", removed, err)
		}
	})
}

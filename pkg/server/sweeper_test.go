package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"patronus/pkg/authz"
	"patronus/pkg/netid"
	"patronus/pkg/storage"
)

// TestStartRetentionSweeper_CollectsForeignNetworkSessionsOnBoot tests the WIRING, which is the only
// thing pkg/storage's own tests cannot.
//
// WHY IT GOES THROUGH startRetentionSweeper AND THE REAL netid.Current. PruneForeignNetworkSessions has
// thorough unit tests in pkg/storage, and all of them would stay green if runSweep called it with an
// empty string, or did not call it at all — an empty current network is defined to collect nothing, so
// a dead call site looks exactly like a quiet one. Measured: breaking the call site to pass "" left
// every other test in the repo green. This test is the one that goes red.
//
// BOOT, NOT A TICK, is also deliberate: a laptop that moved is most likely to be noticed at boot, and
// the boot run is a separate call from the ticker's.
func TestStartRetentionSweeper_CollectsForeignNetworkSessionsOnBoot(t *testing.T) {
	if netid.Current() == "" {
		// No route, so the sweeper is defined to collect nothing and there is nothing to observe. This
		// is a skip rather than a pass: a pass here would hide the regression on a CI box with no
		// network, which is precisely where this is most likely to run.
		t.Skip("no network fingerprint available, so the collection rule is a no-op by design")
	}

	store, err := storage.OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "sweeper.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	user, err := store.CreateUser(ctx, storage.CreateUserInput{
		Email: "sweeper@example.test", DisplayName: "Sweeper", RoleName: authz.RoleUser,
		PasswordHash: "$pbkdf2-sha256$i=600000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	})
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// TEST-NET-3 (RFC 5737). It is reserved for documentation and can never be a real interface
	// prefix, so this session is guaranteed foreign no matter what network the test machine is on —
	// which is what lets the assertion be unconditional rather than dependent on the host.
	foreign := newSweeperToken(t)
	if _, err := store.CreateAuthSession(ctx, storage.NewSessionInput{
		UserID: user.ID, Token: foreign, Now: time.Now().UTC(),
		Lifetime: storage.NoTimeExpiry, NetworkID: "203.0.113.0/24",
	}); err != nil {
		t.Fatalf("seed foreign session: %v", err)
	}
	// A session with no recorded network, which the sweeper must leave alone. Without it this test
	// would also pass against a prune that deleted every row.
	local := newSweeperToken(t)
	if _, err := store.CreateAuthSession(ctx, storage.NewSessionInput{
		UserID: user.ID, Token: local, Now: time.Now().UTC(), Lifetime: storage.NoTimeExpiry,
	}); err != nil {
		t.Fatalf("seed local session: %v", err)
	}

	stop := startRetentionSweeper(store)
	t.Cleanup(stop)

	// The boot sweep runs in its own goroutine, so poll rather than sleep a fixed interval: a sleep
	// long enough to be reliable is a slow test, and one short enough to be fast is a flake.
	deadline := time.Now().Add(5 * time.Second)
	for {
		count, err := store.CountAuthSessionsForUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("count sessions: %v", err)
		}
		if count == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sessions = %d after the boot sweep, want 1: the sweeper never collected the "+
				"session opened on another network", count)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if got, _ := store.LookupAuthSession(ctx, local, time.Now().UTC(), netid.Current()); !got.Valid() {
		t.Error("the sweeper collected the session with no recorded network — it must only collect " +
			"sessions whose network is KNOWN and different")
	}
}

// TestRunSweep_OneFailingJobDoesNotSkipTheOthers. The three jobs are independent by intent, and the
// cheapest way to get that wrong is an early return on the first error. A closed store makes all three
// fail, so what is asserted is that the call completes rather than panicking or hanging — the loop must
// survive a broken database and retry next tick.
func TestRunSweep_SurvivesABrokenStore(t *testing.T) {
	store, err := storage.OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "broken.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runSweep(context.Background(), store)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runSweep did not return against a closed store — a sweep error must be logged and " +
			"retried, never block the loop")
	}
}

func newSweeperToken(t *testing.T) string {
	t.Helper()
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("mint token: %v", err)
	}
	return "pas_" + hex.EncodeToString(raw[:])
}

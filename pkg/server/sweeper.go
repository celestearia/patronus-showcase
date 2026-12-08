// Background housekeeping sweeper.
//
// BUSINESS PURPOSE: enforce policies that must not touch a request path. A background ticker compresses
// aged chats into cold storage (active after 30 days idle, user-archived after 7), deletes auth sessions
// past a clock deadline, and collects sessions opened on a network this machine has since left. Runs
// once on boot, then on an interval, until shutdown.
//
// IT IS ONE TICKER, NOT THREE. A second goroutine writing to a SetMaxOpenConns(1) SQLite would contend
// with this one for nothing, and hourly is the right cadence for all three jobs. The boot run matters
// most: after a long shutdown the tables are at their stalest — and for the network job, boot is
// precisely when a laptop has most likely woken up somewhere else.
//
// NEITHER EXPIRY NOR THE NETWORK RULE IS ENFORCED HERE. LookupAuthSession filters on both, so an
// uncollected row still fails to authenticate. That separation is deliberate: collection is hygiene,
// and a sweeper that silently stopped running must not become an authentication failure — nor, in the
// other direction, the thing that holds the only copy of a security decision.
// CRITICALITY: LOW — best-effort housekeeping; a sweep error is logged and retried next tick, never
// fatal. DEPENDS ON: pkg/storage (SweepForCompression, PruneExpiredAuthSessions,
// PruneForeignNetworkSessions), pkg/netid (Current).
package server

import (
	"context"
	"log"
	"time"

	"patronus/pkg/netid"
	"patronus/pkg/storage"
)

const (
	chatRetentionActive   = 30 * 24 * time.Hour // active chats: hot for 30 days idle, then cold storage
	chatRetentionArchived = 7 * 24 * time.Hour  // user-archived chats: hot for 7 days idle, then cold storage
	sweepInterval         = time.Hour           // sweep cadence (also runs once on boot)
)

// startRetentionSweeper launches the cold-storage sweep loop and returns a stop func for graceful shutdown. A
// nil store (SQLite unavailable) is a no-op. The loop owns its own context so shutdown is prompt.
func startRetentionSweeper(store *storage.SQLiteChatSessionStore) func() {
	if store == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		runSweep(ctx, store) // catch up anything already aged, at boot
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runSweep(ctx, store)
			}
		}
	}()
	return cancel
}

// runSweep does one pass of every background job, logging outcomes (never panics the loop).
//
// It is exported-to-the-package rather than inlined into the ticker so a test can drive one pass
// directly. A sweeper that can only be exercised by waiting an hour is a sweeper whose wiring is
// untested, which is exactly how a store method ends up passing its own unit test while never being
// called in production.
func runSweep(ctx context.Context, store *storage.SQLiteChatSessionStore) {
	now := time.Now().UTC()

	compressed, err := store.SweepForCompression(ctx, now.Add(-chatRetentionActive), now.Add(-chatRetentionArchived))
	switch {
	case err != nil:
		log.Printf("gateway: chat retention sweep error: %v", err)
	case compressed > 0:
		log.Printf("gateway: chat retention sweep moved %d session(s) to cold storage", compressed)
	}

	// Independent of the outcome above: one job failing must not skip the others.
	expired, err := store.PruneExpiredAuthSessions(ctx, now)
	switch {
	case err != nil:
		log.Printf("gateway: auth session prune error: %v", err)
	case expired > 0:
		log.Printf("gateway: pruned %d expired auth session(s)", expired)
	}

	// Sessions opened on a network this machine has left. netid.Current returns "" when the network
	// cannot be determined, and the store treats that as "collect nothing" -- so a probe failure
	// during a sweep leaves every session alone rather than deleting all of them, which is the
	// direction a bug here has to fail in.
	foreign, err := store.PruneForeignNetworkSessions(ctx, netid.Current())
	switch {
	case err != nil:
		log.Printf("gateway: foreign-network session prune error: %v", err)
	case foreign > 0:
		log.Printf("gateway: pruned %d auth session(s) opened on another network", foreign)
	}
}

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"patronus/pkg/obsctl"
)

// silentDaemon accepts the subscription and then says nothing, which is what a healthy daemon watching an
// idle gateway looks like.
func silentDaemon(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			http.Error(w, "nope", status)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

// REGRESSION: the console inferred its connection from TRAFFIC, so a healthy daemon attached to an idle
// gateway rendered as [disconnected] — indistinguishable from a daemon that was not running at all. An
// operator who opens the console before asking Patronus anything sees a broken-looking screen, which is
// exactly when they stop trusting it.
func TestTheSubscriptionIsReportedLiveBeforeAnyEventArrives(t *testing.T) {
	events, ready, cancel := stream(context.Background(), silentDaemon(t, http.StatusOK), obsctl.New(10), 10)
	defer cancel()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("a quiet but healthy subscription never reported itself connected")
	}
	select {
	case e := <-events:
		t.Fatalf("no event should have arrived: %+v", e)
	default:
	}
}

// The other direction: a REFUSED subscription must not be reported as connected. The daemon's loopback
// guard answers 403, and a console that showed [live] against it would be lying.
func TestARefusedSubscriptionIsNotReportedLive(t *testing.T) {
	_, ready, cancel := stream(context.Background(), silentDaemon(t, http.StatusForbidden), obsctl.New(10), 10)
	defer cancel()

	select {
	case <-ready:
		t.Fatal("a 403 was reported as a live subscription")
	case <-time.After(400 * time.Millisecond):
	}
}

// Cancelling must not close ready — the run loop selects on it, and a close would be read as "connected".
func TestCancellingDoesNotLookLikeConnecting(t *testing.T) {
	_, ready, cancel := stream(context.Background(), "127.0.0.1:1", obsctl.New(10), 10)
	cancel()
	select {
	case <-ready:
		t.Fatal("a failed dial reported itself as connected")
	case <-time.After(400 * time.Millisecond):
	}
}

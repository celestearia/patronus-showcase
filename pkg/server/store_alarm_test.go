// The degraded-store boot must be LOUD on both channels.
//
// BUSINESS PURPOSE: when the SQLite store cannot open, the gateway deliberately keeps serving — grounded
// answers come from the corpus snapshot and need no store. The defect was never the degradation, it was
// the SILENCE around it: one log line, after which every admin route 403s (a nil role store fails each
// permission check closed), no chat history is saved, no FSE profile loads, and the retention sweeper
// never runs. These tests assert the alarm, because an alarm nobody sees is the bug.
// CRITICALITY LEVEL: HIGH - this is the seam where a wide, silent degradation used to hide.
package server

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/obs"
)

// unopenableStorePath returns a path whose PARENT is a regular file, so MkdirAll must fail. Chosen over
// an unwritable directory because that one quietly succeeds when the tests run as root.
func unopenableStorePath(t *testing.T) string {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(blocker, "store.sqlite3")
}

// captureBoth redirects the obs sink and the std logger, restoring both afterwards.
func captureBoth(t *testing.T) (events, logs *lockedBuf) {
	t.Helper()
	events, logs = &lockedBuf{}, &lockedBuf{}
	previousFlags := log.Flags()
	log.SetOutput(logs)
	obs.SetOutput(events)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		log.SetFlags(previousFlags)
		obs.SetOutput(os.Stderr)
	})
	return events, logs
}

func TestOpenStore_RaisesAnAlarmWhenTheStoreIsUnavailable(t *testing.T) {
	events, logs := captureBoth(t)
	cfg := testConfig(t)
	cfg.SQLitePath = unopenableStorePath(t)

	if store := openStore(cfg); store != nil {
		t.Fatal("an unopenable store must yield nil, so callers fail closed")
	}

	emitted := events.String()
	// The console assembles "what is live" from subsystem.state, so the alarm has to speak that vocabulary
	// rather than only being a line of prose.
	for _, want := range []string{"subsystem.state", "component=session_store", "state=unavailable"} {
		if !strings.Contains(emitted, want) {
			t.Errorf("the obs event should contain %q so the console shows the subsystem as down; got:\n%s",
				want, emitted)
		}
	}
	// ERROR level is what trips the console's error filter — an INFO event would be just as invisible as
	// the log line it replaces.
	if !strings.Contains(emitted, "level=ERROR") {
		t.Errorf("the alarm must be ERROR level to trip the console's filter; got:\n%s", emitted)
	}
	// And it must never carry the raw error text: obs.Err reduces an error to a stable code on purpose.
	if strings.Contains(emitted, "not a directory") {
		t.Errorf("the event leaked the raw error message instead of a code; got:\n%s", emitted)
	}

	// The stderr line is for the human at the machine, so it must name the CONSEQUENCES, not just the fault.
	written := logs.String()
	for _, want := range []string{"ALARM", "403"} {
		if !strings.Contains(written, want) {
			t.Errorf("the operator log line should mention %q so the degradation is self-explaining; got:\n%s",
				want, written)
		}
	}
}

// TestOpenStore_AnnouncesHealthToo matters as much as the alarm: if only failure is announced, a console
// showing nothing for session_store is ambiguous between "healthy" and "this build never reports".
func TestOpenStore_AnnouncesHealthToo(t *testing.T) {
	events, _ := captureBoth(t)
	cfg := testConfig(t)

	store := openStore(cfg)
	if store == nil {
		t.Fatal("a valid path must yield a store")
	}
	defer store.Close()

	emitted := events.String()
	for _, want := range []string{"subsystem.state", "component=session_store", "state=active"} {
		if !strings.Contains(emitted, want) {
			t.Errorf("a healthy store should still announce itself with %q; got:\n%s", want, emitted)
		}
	}
	if strings.Contains(emitted, "level=ERROR") {
		t.Errorf("a healthy store must not emit an error event; got:\n%s", emitted)
	}
}

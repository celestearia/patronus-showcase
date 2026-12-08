package obsd

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"patronus/pkg/obs"
)

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "obsd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func ev(name string, at time.Time) obs.Event {
	return obs.Event{Time: at, Level: "INFO", Event: name, Attrs: map[string]string{"request_id": "req_" + name}}
}

// The end-to-end shape: a producer connects over the socket, and events land in BOTH the ring the
// console reads and the file that safeguards them.
func TestSocketIngestReachesRingAndFile(t *testing.T) {
	dir := shortDir(t)
	sock, file := filepath.Join(dir, "d.sock"), filepath.Join(dir, "events")
	daemon, err := New(Config{SocketPath: sock, FilePath: file, MaxBytes: 1 << 20, Capacity: 100})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = daemon.Serve(ctx) }()
	defer func() { cancel(); daemon.Close() }()

	waitForSocket(t, sock)
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two", "three"} {
		if err := obs.WriteFrame(conn, ev(name, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	_ = conn.Close()

	waitFor(t, func() bool { held, _ := daemon.store.Stats(); return held == 3 })

	result := daemon.store.Select(Query{Limit: 10})
	if len(result.Events) != 3 || result.Events[0].Event != "three" {
		t.Errorf("ring holds %d events, newest %q", len(result.Events), result.Events[0].Event)
	}
	daemon.Close()
	if frames := countFrames(t, file); frames != 3 {
		t.Errorf("file holds %d events, want 3", frames)
	}
}

// The reason this is a separate process at all: the history must outlive a gateway restart. Replay is
// what rebuilds it, and it must also pick up whatever the GATEWAY wrote to the file while obsd was down.
func TestReplayRebuildsHistoryIncludingGatewayFallbackWrites(t *testing.T) {
	dir := shortDir(t)
	file := filepath.Join(dir, "events")

	// Simulate: obsd wrote two events, then died; the gateway's fallback wrote two more.
	handle, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Minute)
	for i, name := range []string{"daemon_a", "daemon_b", "fallback_a", "fallback_b"} {
		if err := obs.WriteFrame(handle, ev(name, base.Add(time.Duration(i)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	_ = handle.Close()

	daemon, err := New(Config{SocketPath: filepath.Join(dir, "d.sock"), FilePath: file, Capacity: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	if loaded := daemon.Replay(file, 100); loaded != 4 {
		t.Fatalf("replayed %d events, want 4", loaded)
	}
	names := map[string]bool{}
	for _, e := range daemon.store.Select(Query{Limit: 100}).Events {
		names[e.Event] = true
	}
	for _, want := range []string{"daemon_a", "daemon_b", "fallback_a", "fallback_b"} {
		if !names[want] {
			t.Errorf("replay lost %q", want)
		}
	}
}

// DEDUPE is what makes the at-risk flush affordable. The gateway deliberately rewrites events the daemon
// had already taken, preferring a duplicate to a hole — and that trade only holds if the duplicate is
// removed on the way back in. Otherwise every restart shows the same events twice.
func TestReplayDeduplicatesRescuedEvents(t *testing.T) {
	dir := shortDir(t)
	file := filepath.Join(dir, "events")
	handle, _ := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)

	at := time.Now().Add(-time.Minute)
	duplicated := ev("answer.complete", at)
	// Written once by the daemon, then again by the gateway's rescue flush.
	_ = obs.WriteFrame(handle, duplicated)
	_ = obs.WriteFrame(handle, ev("other", at.Add(time.Second)))
	_ = obs.WriteFrame(handle, duplicated)
	_ = handle.Close()

	daemon, _ := New(Config{SocketPath: filepath.Join(dir, "d.sock"), FilePath: file, Capacity: 100})
	defer daemon.Close()
	loaded := daemon.Replay(file, 100)

	if loaded != 2 {
		t.Errorf("replayed %d events, want 2 — the duplicate survived", loaded)
	}
	if daemon.Health().Duplicates != 1 {
		t.Errorf("Duplicates = %d, want 1", daemon.Health().Duplicates)
	}
}

// A gateway killed mid-frame leaves a truncated tail. Everything before the damage is still good, so the
// file must not be discarded wholesale.
func TestReplaySurvivesATruncatedFinalFrame(t *testing.T) {
	dir := shortDir(t)
	file := filepath.Join(dir, "events")
	handle, _ := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	_ = obs.WriteFrame(handle, ev("good_one", time.Now()))
	_ = obs.WriteFrame(handle, ev("good_two", time.Now()))
	// A header promising more bytes than follow.
	_, _ = handle.Write([]byte{0, 0, 1, 0, 'x', 'y'})
	_ = handle.Close()

	daemon, _ := New(Config{SocketPath: filepath.Join(dir, "d.sock"), FilePath: file, Capacity: 100})
	defer daemon.Close()
	if loaded := daemon.Replay(file, 100); loaded != 2 {
		t.Errorf("replayed %d events, want the 2 intact ones before the truncation", loaded)
	}
}

// Replay must NOT re-append what it reads, or the file doubles on every restart until it fills the disk.
func TestReplayDoesNotRewriteTheFile(t *testing.T) {
	dir := shortDir(t)
	file := filepath.Join(dir, "events")
	handle, _ := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	for i := 0; i < 5; i++ {
		_ = obs.WriteFrame(handle, ev("x", time.Now().Add(time.Duration(i)*time.Millisecond)))
	}
	_ = handle.Close()
	before := countFrames(t, file)

	daemon, _ := New(Config{SocketPath: filepath.Join(dir, "d.sock"), FilePath: file, Capacity: 100})
	daemon.Replay(file, 100)
	daemon.Close()

	if after := countFrames(t, file); after != before {
		t.Errorf("file grew from %d to %d frames during replay", before, after)
	}
}

// A ring that has wrapped must say so: "holds 3" and "received 10" are different facts, and a console
// that conflated them would imply it is showing everything.
func TestRingReportsWrapHonestly(t *testing.T) {
	store := NewStore(3)
	for i := 0; i < 10; i++ {
		store.Add(ev("e", time.Now().Add(time.Duration(i)*time.Millisecond)))
	}
	result := store.Select(Query{Limit: 100})
	if result.Held != 3 {
		t.Errorf("Held = %d, want 3", result.Held)
	}
	if result.Received != 10 {
		t.Errorf("Received = %d, want 10", result.Received)
	}
}

// Matched counts everything that satisfied the filter, which may exceed the page returned.
func TestMatchedExceedsPageWhenMoreQualify(t *testing.T) {
	store := NewStore(100)
	for i := 0; i < 20; i++ {
		store.Add(ev("answer.complete", time.Now().Add(time.Duration(i)*time.Millisecond)))
	}
	result := store.Select(Query{Event: "answer.complete", Limit: 5})
	if len(result.Events) != 5 || result.Matched != 20 {
		t.Errorf("returned %d of %d matched, want 5 of 20", len(result.Events), result.Matched)
	}
}

func TestQueryFilters(t *testing.T) {
	store := NewStore(100)
	base := time.Now().Add(-time.Hour)
	store.Add(obs.Event{Time: base, Level: "INFO", Event: "http.request", Attrs: map[string]string{"request_id": "req_a"}})
	store.Add(obs.Event{Time: base.Add(time.Minute), Level: "ERROR", Event: "answer.failed", Attrs: map[string]string{"request_id": "req_b"}})
	store.Add(obs.Event{Time: base.Add(2 * time.Minute), Level: "INFO", Event: "answer.complete", Attrs: map[string]string{"request_id": "req_b"}})

	for name, tc := range map[string]struct {
		q    Query
		want int
	}{
		"all":        {Query{}, 3},
		"by event":   {Query{Event: "answer.complete"}, 1},
		"by request": {Query{RequestID: "req_b"}, 2},
		"error only": {Query{Level: "ERROR"}, 1},
		"since":      {Query{Since: base.Add(90 * time.Second)}, 1},
		"no match":   {Query{Event: "nope"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if got := len(store.Select(tc.q).Events); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// sockaddr_un.sun_path is 104 bytes on Darwin; the kernel reports only "invalid argument". A named error
// beats a mystery.
func TestOverlongSocketPathIsReportedClearly(t *testing.T) {
	long := filepath.Join(shortDir(t), string(make([]byte, 200))+".sock")
	daemon, err := New(Config{SocketPath: long, Capacity: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	err = daemon.Serve(context.Background())
	if err == nil {
		t.Fatal("an over-long socket path was accepted")
	}
	if !strings.Contains(err.Error(), "socket path") {
		t.Errorf("error does not name the cause: %v", err)
	}
}

func waitForSocket(t *testing.T, path string) {
	t.Helper()
	waitFor(t, func() bool { _, err := os.Stat(path); return err == nil })
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within 3s")
}

func countFrames(t *testing.T, path string) int {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	n := 0
	for {
		if _, err := obs.ReadFrame(reader); err != nil {
			return n
		}
		n++
	}
}

// REGRESSION: a second daemon used to unlink the first one's socket and bind its own. Both processes
// then ran: the newcomer received every gateway event but had no console port, while the original kept
// serving a console that would never show another event. Nothing anywhere reported a problem.
func TestASecondDaemonRefusesToStealALiveSocket(t *testing.T) {
	socket := fmt.Sprintf("/tmp/obsd-steal-%d.sock", os.Getpid())
	t.Cleanup(func() { _ = os.Remove(socket) })

	first, err := New(Config{SocketPath: socket, FilePath: filepath.Join(t.TempDir(), "a.events"), Capacity: 10})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- first.Serve(ctx) }()

	waitForListener(t, socket)

	second, err := New(Config{SocketPath: socket, FilePath: filepath.Join(t.TempDir(), "b.events"), Capacity: 10})
	if err != nil {
		t.Fatal(err)
	}
	// Closed EXPLICITLY, before the assertions below. Deferring it hid a second, identical sabotage:
	// the refusing daemon unlinked the winner's socket on its way out, and a deferred Close ran after
	// the test had already checked the winner was healthy.
	// Serve is called on a goroutine deliberately. If the refusal regresses, Serve BINDS and then blocks
	// in its accept loop forever — a hang, which wedges the suite instead of reporting a failure. The
	// timeout turns that regression back into a fast, legible failure.
	served2 := make(chan error, 1)
	go func() { served2 <- second.Serve(context.Background()) }()
	select {
	case err = <-served2:
	case <-time.After(3 * time.Second):
		t.Fatal("the second daemon bound a live socket instead of refusing — it is now stealing ingest")
	}
	if err == nil {
		t.Fatal("the second daemon took over a socket a live daemon was listening on")
	}
	if !strings.Contains(err.Error(), "already listening") {
		t.Errorf("the refusal should name the cause, got: %v", err)
	}

	second.Close()

	// ...and the first daemon must still own a WORKING socket, not a path the loser unlinked on its way out.
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("the original daemon lost its socket: %v", err)
	}
	if err := obs.WriteFrame(conn, obs.Event{Time: time.Now(), Level: "INFO", Event: "after.contention"}); err != nil {
		t.Fatalf("writing to the surviving daemon failed: %v", err)
	}
	_ = conn.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, received := first.store.Stats(); received == 1 {
			cancel()
			<-served
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the surviving daemon never received the event")
}

// A stale socket file (owner gone) must still be cleared, or a daemon could never restart after a crash.
func TestAStaleSocketFileIsStillReclaimed(t *testing.T) {
	socket := fmt.Sprintf("/tmp/obsd-stale-%d.sock", os.Getpid())
	t.Cleanup(func() { _ = os.Remove(socket) })
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{SocketPath: socket, FilePath: filepath.Join(t.TempDir(), "c.events"), Capacity: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() { serveErr <- d.Serve(ctx) }()
	select {
	case err := <-serveErr:
		t.Fatalf("Serve refused a stale socket file: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	waitForListener(t, socket)
}

// waitForListener waits until something actually ACCEPTS on the path. os.Stat is not enough: a stale
// socket file satisfies it immediately, so a stat-based wait would pass even if the bind had failed.
func waitForListener(t *testing.T, path string) {
	t.Helper()
	waitFor(t, func() bool {
		conn, err := net.Dial("unix", path)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})
}

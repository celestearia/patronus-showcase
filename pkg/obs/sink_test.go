package obs

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// readAllFrames decodes every event a file holds.
func readAllFrames(t *testing.T, path string) []Event {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	var out []Event
	for {
		event, err := ReadFrame(reader)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("frame decode failed mid-file: %v", err)
			}
			return out
		}
		out = append(out, event)
	}
}

// shortDir gives a socket path under the sun_path limit. t.TempDir() on macOS returns a
// /var/folders/... path that is already close to 104 bytes before a filename is added.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "obs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// fakeDaemon is a collector that decodes frames until stopped.
//
// stop() closes the listener AND every accepted connection. Closing only the listener does not kill an
// established connection — writes to it keep succeeding into the socket buffer — so a "daemon died"
// simulation that closed only the listener would never trigger the fallback it was written to test.
type fakeDaemon struct {
	mu    sync.Mutex
	got   []Event
	conns []net.Conn
	ln    net.Listener
}

func (f *fakeDaemon) events() []Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Event(nil), f.got...)
}

func (f *fakeDaemon) stop() {
	f.mu.Lock()
	conns, ln := f.conns, f.ln
	f.conns, f.ln = nil, nil
	f.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
}

func listenUnix(t *testing.T, path string) *fakeDaemon {
	t.Helper()
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDaemon{ln: listener}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			d.mu.Lock()
			d.conns = append(d.conns, conn)
			d.mu.Unlock()
			go func() {
				reader := bufio.NewReader(conn)
				for {
					event, err := ReadFrame(reader)
					if err != nil {
						return
					}
					d.mu.Lock()
					d.got = append(d.got, event)
					d.mu.Unlock()
				}
			}()
		}
	}()
	return d
}

func event(name string) Event {
	return Event{Time: time.Now(), Level: "INFO", Event: name, Attrs: map[string]string{"request_id": "req_" + name}}
}

func TestEventsGoToTheDaemonWhenItIsUp(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "obsd.sock")
	daemon := listenUnix(t, sock)
	defer daemon.stop()

	StartSink(SinkOptions{SocketPath: sock, FallbackFile: filepath.Join(dir, "events")})
	defer StopSink()

	activeSink.send(event("a"))
	activeSink.send(event("b"))
	time.Sleep(100 * time.Millisecond)

	if got := daemon.events(); len(got) != 2 {
		t.Fatalf("daemon received %d events, want 2", len(got))
	}
	// Nothing should have reached the file while the daemon was healthy.
	if frames := readAllFrames(t, filepath.Join(dir, "events")); len(frames) != 0 {
		t.Errorf("%d events went to the file while the daemon was up", len(frames))
	}
}

// THE HANDOFF. A socket write succeeding means the bytes left this process, NOT that the daemon wrote
// them down. When the link breaks, everything the daemon took but did not confirm must reach the file —
// otherwise those events exist nowhere, and the plain fallback cannot save them because the failure only
// becomes visible on the NEXT event.
func TestUnconfirmedEventsAreRescuedToTheFileWhenTheLinkBreaks(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "obsd.sock")
	file := filepath.Join(dir, "events")
	daemon := listenUnix(t, sock)

	StartSink(SinkOptions{SocketPath: sock, FallbackFile: file})
	defer StopSink()
	rescuedBefore := Stats().Rescued

	// Three events the daemon accepted but whose durability is unknown.
	for _, name := range []string{"first", "second", "third"} {
		activeSink.send(event(name))
	}
	if frames := readAllFrames(t, file); len(frames) != 0 {
		t.Fatalf("fallback wrote %d events while the daemon was up", len(frames))
	}

	// The link breaks. INJECTED rather than provoked by killing the daemon: a write to a unix socket whose
	// peer has closed frequently succeeds a few times before EPIPE, so "kill it and send one more" passed
	// or failed on kernel timing — this test failed roughly a third of runs. The rescue path only cares
	// that the next write fails, so that is what the test arranges.
	daemon.stop()
	_ = os.Remove(sock)
	activeSink.mu.Lock()
	if activeSink.conn == nil {
		activeSink.mu.Unlock()
		t.Fatal("the sink never connected, so nothing was ever at risk")
	}
	_ = activeSink.conn.Close()
	activeSink.conn = brokenConn{}
	activeSink.mu.Unlock()

	// The next event finds the link broken. It, AND the three unconfirmed ones, must land in the file.
	activeSink.send(event("fourth"))

	frames := readAllFrames(t, file)
	names := map[string]bool{}
	for _, f := range frames {
		names[f.Event] = true
	}
	for _, want := range []string{"first", "second", "third", "fourth"} {
		if !names[want] {
			t.Errorf("event %q was lost in the handoff: file holds %v", want, names)
		}
	}
	if got := Stats().Rescued - rescuedBefore; got < 3 {
		t.Errorf("Rescued = %d, want at least the 3 unconfirmed events", got)
	}
}

// Order is not cosmetic: the file is what the daemon replays into the console, so a scrambled tail
// renders as a scrambled history.
func TestRescuedEventsKeepTheirArrivalOrder(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "obsd.sock")
	file := filepath.Join(dir, "events")
	daemon := listenUnix(t, sock)
	defer daemon.stop()

	StartSink(SinkOptions{SocketPath: sock, FallbackFile: file})
	defer StopSink()
	for _, name := range []string{"e1", "e2", "e3"} {
		activeSink.send(event(name))
	}

	// THE BREAK IS INJECTED, NOT PROVOKED — and the previous version of this test is why.
	//
	// It killed the daemon and then sent events hoping the kernel would report the dead peer. Writing to a
	// unix socket whose peer has closed often SUCCEEDS several times (bytes accepted and discarded) before
	// EPIPE, and how many takes vary per run. Bounding the attempts at five made it fail roughly half the
	// time — asserted as fixed on a clean ten-run sweep that simply got lucky. Any test whose pass depends
	// on when the OS notices something is not a test of this code.
	//
	// Substituting a connection that always fails to write makes the property deterministic: the sink sees
	// a broken link on the very next send, which is the only condition the rescue path cares about.
	activeSink.mu.Lock()
	if activeSink.conn == nil {
		activeSink.mu.Unlock()
		t.Fatal("the sink never connected, so nothing was ever at risk")
	}
	_ = activeSink.conn.Close()
	activeSink.conn = brokenConn{}
	activeSink.mu.Unlock()

	activeSink.send(event("e4"))

	frames := readAllFrames(t, file)
	var order []string
	for _, f := range frames {
		order = append(order, f.Event)
	}
	// e1-e3 were handed over but unconfirmed, so they are rescued ahead of e4 — which could not be handed
	// over at all and goes straight to the file.
	want := []string{"e1", "e2", "e3", "e4"}
	if len(order) != len(want) {
		t.Fatalf("file holds %v, want exactly %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("file order %v, want %v", order, want)
		}
	}
}

// brokenConn is a net.Conn whose every write fails, standing in for a peer that has gone away. Only Write
// and Close are reachable from the sink; the rest satisfy the interface.
type brokenConn struct{}

func (brokenConn) Read([]byte) (int, error)         { return 0, syscall.EPIPE }
func (brokenConn) Write([]byte) (int, error)        { return 0, syscall.EPIPE }
func (brokenConn) Close() error                     { return nil }
func (brokenConn) LocalAddr() net.Addr              { return nil }
func (brokenConn) RemoteAddr() net.Addr             { return nil }
func (brokenConn) SetDeadline(time.Time) error      { return nil }
func (brokenConn) SetReadDeadline(time.Time) error  { return nil }
func (brokenConn) SetWriteDeadline(time.Time) error { return nil }

// A clean shutdown is the last chance to write down whatever the daemon has not confirmed.
func TestStopSinkFlushesUnconfirmedEvents(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "obsd.sock")
	file := filepath.Join(dir, "events")
	daemon := listenUnix(t, sock)
	defer daemon.stop()

	StartSink(SinkOptions{SocketPath: sock, FallbackFile: file})
	activeSink.send(event("in-flight"))
	if frames := readAllFrames(t, file); len(frames) != 0 {
		t.Fatal("event reached the file before shutdown")
	}
	StopSink()

	frames := readAllFrames(t, file)
	if len(frames) == 0 || frames[0].Event != "in-flight" {
		t.Errorf("shutdown did not flush the unconfirmed event: %v", frames)
	}
}

// With no daemon at all, every event takes the file path — a gateway running without obsd still keeps a
// complete record.
func TestNoDaemonMeansEverythingGoesToTheFile(t *testing.T) {
	dir := shortDir(t)
	file := filepath.Join(dir, "events")
	droppedBefore := Stats().Dropped
	StartSink(SinkOptions{SocketPath: filepath.Join(dir, "absent.sock"), FallbackFile: file})
	defer StopSink()

	for i := 0; i < 5; i++ {
		activeSink.send(event("x"))
	}
	if frames := readAllFrames(t, file); len(frames) != 5 {
		t.Errorf("file holds %d events, want 5", len(frames))
	}
	if got := Stats().Dropped - droppedBefore; got != 0 {
		t.Errorf("dropped %d events while a fallback file was configured", got)
	}
}

// With neither daemon nor file, events are DROPPED — and counted, so the gap is visible rather than
// silent. A gateway that quietly discarded telemetry would be worse than one that says so.
func TestNoSinkAtAllCountsDrops(t *testing.T) {
	StartSink(SinkOptions{})
	defer StopSink()
	before := Stats().Dropped
	activeSink.send(event("y"))
	if Stats().Dropped != before+1 {
		t.Errorf("a dropped event was not counted")
	}
}

// INVARIANT 1 of the two-writer design: one write() per frame. A split write would let a concurrent
// producer interleave bytes mid-frame and lose the O_APPEND atomicity the fallback rests on.
func TestWriteFrameIsASingleWrite(t *testing.T) {
	counter := &writeCounter{}
	if err := WriteFrame(counter, event("only-one")); err != nil {
		t.Fatal(err)
	}
	if counter.calls != 1 {
		t.Errorf("WriteFrame made %d write calls; the O_APPEND guarantee needs exactly 1", counter.calls)
	}
}

type writeCounter struct{ calls int }

func (w *writeCounter) Write(p []byte) (int, error) { w.calls++; return len(p), nil }

// Two processes appending to one file is the shape the fallback creates. Simulated here with concurrent
// writers on separate handles: every frame must survive intact and decodable.
func TestConcurrentAppendersDoNotCorruptFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events")
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			for i := 0; i < 50; i++ {
				if err := WriteFrame(file, event("concurrent")); err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	wg.Wait()

	frames := readAllFrames(t, path)
	if len(frames) != 200 {
		t.Errorf("decoded %d frames from 200 concurrent appends — frames were interleaved", len(frames))
	}
}

// A wedged daemon must not hold the answer path. The write deadline is what guarantees that.
func TestASlowDaemonDoesNotBlockTheAnswerPath(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "obsd.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// Accept and then never read, so the socket buffer eventually fills.
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn // deliberately never read
		}
	}()

	StartSink(SinkOptions{SocketPath: sock, FallbackFile: filepath.Join(dir, "events"), DialTimeout: 50 * time.Millisecond})
	defer StopSink()

	done := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			activeSink.send(event("flood"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("sending blocked on a daemon that never reads — the answer path is exposed")
	}
}

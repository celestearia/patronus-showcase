package obsd

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"patronus/pkg/obs"
)

// streamFor opens a live stream against a test server and returns a line reader plus a stop func.
func streamFor(t *testing.T, d *Daemon, query string) (*bufio.Reader, func()) {
	t.Helper()
	server := httptest.NewServer(d.Handler())
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/stream"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	// httptest serves on 127.0.0.1, so the loopback guard is satisfied naturally.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream returned %d", resp.StatusCode)
	}
	return bufio.NewReader(resp.Body), func() { cancel(); resp.Body.Close(); server.Close() }
}

// readLine reads one non-empty line, or fails. Empty lines are the heartbeat.
func readLine(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended: %v", err)
		}
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	t.Fatal("no line within 3s")
	return ""
}

func newDaemon(t *testing.T) *Daemon {
	t.Helper()
	d, err := New(Config{SocketPath: "/tmp/unused-stream.sock", Capacity: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

// The terminal case: connect, and watch events arrive as they happen.
func TestStreamDeliversLiveEvents(t *testing.T) {
	d := newDaemon(t)
	reader, stop := streamFor(t, d, "")
	defer stop()

	d.Ingest(obs.Event{Time: time.Now(), Level: "INFO", Event: "http.request",
		Attrs: map[string]string{"route": "/api/chat", "status": "200"}})

	line := readLine(t, reader)
	for _, want := range []string{"http.request", "route=/api/chat", "status=200"} {
		if !strings.Contains(line, want) {
			t.Errorf("want %q in the streamed line: %s", want, line)
		}
	}
}

// A terminal that just connected wants recent context, oldest first, so it reads like a log rather than
// backwards.
func TestStreamReplaysBacklogOldestFirst(t *testing.T) {
	d := newDaemon(t)
	base := time.Now().Add(-time.Minute)
	for i, name := range []string{"first", "second", "third"} {
		d.Ingest(obs.Event{Time: base.Add(time.Duration(i) * time.Second), Level: "INFO", Event: name})
	}
	reader, stop := streamFor(t, d, "?backlog=10")
	defer stop()

	var order []string
	for i := 0; i < 3; i++ {
		line := readLine(t, reader)
		for _, name := range []string{"first", "second", "third"} {
			if strings.Contains(line, name) {
				order = append(order, name)
			}
		}
	}
	want := []string{"first", "second", "third"}
	for i := range want {
		if i >= len(order) || order[i] != want[i] {
			t.Fatalf("backlog order %v, want %v", order, want)
		}
	}
}

// Filters must narrow the LIVE stream, not just the history — a terminal watching one event type should
// not have to read past everything else.
func TestStreamFiltersLiveEvents(t *testing.T) {
	d := newDaemon(t)
	reader, stop := streamFor(t, d, "?event=answer.complete")
	defer stop()

	d.Ingest(obs.Event{Time: time.Now(), Level: "INFO", Event: "http.request", Attrs: map[string]string{"route": "/x"}})
	d.Ingest(obs.Event{Time: time.Now(), Level: "INFO", Event: "answer.complete", Attrs: map[string]string{"intent": "procedural"}})

	line := readLine(t, reader)
	if strings.Contains(line, "http.request") {
		t.Errorf("a filtered-out event reached the stream: %s", line)
	}
	if !strings.Contains(line, "answer.complete") {
		t.Errorf("the matching event did not arrive: %s", line)
	}
}

func TestStreamJSONFormat(t *testing.T) {
	d := newDaemon(t)
	reader, stop := streamFor(t, d, "?format=json")
	defer stop()

	d.Ingest(obs.Event{Time: time.Now(), Level: "INFO", Event: "answer.complete",
		Attrs: map[string]string{"intent": "procedural"}})

	line := readLine(t, reader)
	if !strings.HasPrefix(strings.TrimSpace(line), "{") {
		t.Errorf("format=json did not produce a JSON line: %s", line)
	}
	if !strings.Contains(line, `"event":"answer.complete"`) {
		t.Errorf("the JSON line lost its event name: %s", line)
	}
}

// THE PROPERTY THAT PROTECTS THE GATEWAY: a terminal that stops reading must never apply backpressure
// back through the daemon to the producer. A full subscriber buffer is skipped, not waited on.
func TestASlowTerminalNeverBlocksIngest(t *testing.T) {
	d := newDaemon(t)
	// Subscribe but never read.
	_, unsubscribe := d.subscribe(Query{})
	defer unsubscribe()

	done := make(chan struct{})
	go func() {
		// Far more than the 256-slot buffer.
		for i := 0; i < 5000; i++ {
			d.Ingest(obs.Event{Time: time.Now(), Level: "INFO", Event: "flood"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("ingest blocked on a subscriber that stopped reading")
	}
	// ...and the ring still got everything, so a stalled terminal costs only its own lines.
	if _, received := d.store.Stats(); received != 5000 {
		t.Errorf("store received %d of 5000 events while a subscriber stalled", received)
	}
}

// A disconnected terminal must not leave its subscription behind, or every reconnect leaks a channel and
// fan-out slows down for everyone.
func TestDisconnectRemovesTheSubscriber(t *testing.T) {
	d := newDaemon(t)
	reader, stop := streamFor(t, d, "")
	d.Ingest(obs.Event{Time: time.Now(), Level: "INFO", Event: "before"})
	readLine(t, reader)

	d.subMu.RLock()
	during := len(d.subs)
	d.subMu.RUnlock()
	if during != 1 {
		t.Fatalf("%d subscribers while one stream is open", during)
	}

	stop()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		d.subMu.RLock()
		n := len(d.subs)
		d.subMu.RUnlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the subscriber outlived its connection")
}

// Attribute order must be stable between lines, or the columns a terminal reader relies on wander.
func TestRenderedLinesKeepAStableColumnOrder(t *testing.T) {
	a := renderText(obs.Event{Time: time.Now(), Level: "INFO", Event: "http.request",
		Attrs: map[string]string{"status": "200", "route": "/x", "bytes": "10", "request_id": "req_1"}})
	b := renderText(obs.Event{Time: time.Now(), Level: "INFO", Event: "http.request",
		Attrs: map[string]string{"bytes": "20", "request_id": "req_2", "route": "/y", "status": "404"}})

	keysOf := func(line string) []string {
		var keys []string
		for _, field := range strings.Fields(line)[3:] {
			if i := strings.Index(field, "="); i > 0 {
				keys = append(keys, field[:i])
			}
		}
		return keys
	}
	ka, kb := keysOf(a), keysOf(b)
	if len(ka) != len(kb) {
		t.Fatalf("different key counts: %v vs %v", ka, kb)
	}
	for i := range ka {
		if ka[i] != kb[i] {
			t.Fatalf("column order differs between lines: %v vs %v", ka, kb)
		}
	}
	// The long identifier goes last, where it cannot push the readable fields off the left.
	if ka[len(ka)-1] != "request_id" {
		t.Errorf("request_id is not last: %v", ka)
	}
}

// The loopback guard must cover the stream as well — it is the endpoint that returns the most data.
func TestStreamIsBehindTheLoopbackGuard(t *testing.T) {
	d := newDaemon(t)
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	req.Host = "evil.test"
	rec := httptest.NewRecorder()
	d.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("/stream answered a rebinding Host with %d", rec.Code)
	}
}

// Brutal table over the admin PTY client, written as "assume it is wrong".
//
// This runs commands on the gateway host, so the cases here are about not losing or misdirecting bytes: a
// session that starts before it has an id writes keystrokes into a 404, an SSE parser that is too strict
// ends a working session over a keep-alive, and a detach that is forwarded instead of intercepted strands
// the operator in a shell they can only leave by killing it.
package tui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// sseGateway serves a scripted shell stream plus the input/resize endpoints.
type sseGateway struct {
	frames      []string // written to the stream in order
	mu          sync.Mutex
	input       [][]byte
	resize      []string
	inputStatus int
}

func (g *sseGateway) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/shell/stream"):
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("the test server cannot stream")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for _, frame := range g.frames {
				fmt.Fprint(w, frame)
				flusher.Flush()
			}
			<-r.Context().Done()
		case strings.HasSuffix(r.URL.Path, "/shell/input"):
			var body struct{ ID, B64 string }
			_ = decodeJSON(r, &body)
			decoded, _ := base64.StdEncoding.DecodeString(body.B64)
			g.mu.Lock()
			g.input = append(g.input, decoded)
			g.mu.Unlock()
			if g.inputStatus != 0 {
				w.WriteHeader(g.inputStatus)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/shell/resize"):
			var body struct {
				ID         string
				Cols, Rows int
			}
			_ = decodeJSON(r, &body)
			g.mu.Lock()
			g.resize = append(g.resize, fmt.Sprintf("%s:%dx%d", body.ID, body.Cols, body.Rows))
			g.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (g *sseGateway) sent() [][]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([][]byte(nil), g.input...)
}

func decodeJSON(r *http.Request, into any) error {
	return json.NewDecoder(r.Body).Decode(into)
}

func frame(event, data string) string { return "event: " + event + "\ndata: " + data + "\n\n" }

func dataFrame(payload string) string {
	return frame("data", `{"b64":"`+base64.StdEncoding.EncodeToString([]byte(payload))+`"}`)
}

func shellClient(t *testing.T, g *sseGateway) *Client {
	t.Helper()
	server := httptest.NewServer(g.handler(t))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// TestAttachShell_WaitsForTheSessionID. Writing keystrokes before the gateway has named the session sends
// them to a 404, and the operator watches their first characters vanish.
func TestAttachShell_WaitsForTheSessionID(t *testing.T) {
	g := &sseGateway{frames: []string{frame("session", `{"id":"sess-1"}`), dataFrame("$ ")}}
	session, err := shellClient(t, g).AttachShell(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if session.ID() != "sess-1" {
		t.Fatalf("session id = %q, want the gateway's", session.ID())
	}
	chunk, err := session.Read()
	if err != nil || string(chunk) != "$ " {
		t.Fatalf("Read = (%q, %v), want the PTY's output", chunk, err)
	}
}

// TestAttachShell_RefusalsAreDistinct: "not elevated" and "the gateway would not open one" need different
// responses from the operator.
func TestAttachShell_RefusalsAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusForbidden, ErrNotElevated},
		{http.StatusServiceUnavailable, ErrShellUnavailable},
		{http.StatusInternalServerError, ErrShellUnavailable},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
		}))
		client, _ := NewClient(server.URL)
		_, err := client.AttachShell(context.Background())
		if !errors.Is(err, tc.want) {
			t.Errorf("HTTP %d = %v, want %v", tc.status, err, tc.want)
		}
		server.Close()
	}

	// A stream that opens but never names a session is unusable and must be refused, not returned.
	g := &sseGateway{frames: []string{dataFrame("output with no session")}}
	if _, err := shellClient(t, g).AttachShell(context.Background()); !errors.Is(err, ErrShellUnavailable) {
		t.Errorf("a nameless session = %v, want ErrShellUnavailable", err)
	}
}

// TestShellRead_ToleratesFramesItDoesNotNeed: a strict parser would end a working session over a comment.
func TestShellRead_ToleratesFramesItDoesNotNeed(t *testing.T) {
	g := &sseGateway{frames: []string{
		frame("session", `{"id":"s"}`),
		": keep-alive\n\n",                          // an SSE comment
		frame("unknown", `{"whatever":true}`),       // a future event type
		frame("data", `{"b64":"!!!not base64!!!"}`), // one bad frame costs a chunk, not the session
		dataFrame("hello"),
		frame("exit", `{}`),
	}}
	session, err := shellClient(t, g).AttachShell(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	chunk, err := session.Read()
	if err != nil || string(chunk) != "hello" {
		t.Fatalf("Read = (%q, %v); the session must survive frames it does not need", chunk, err)
	}
	// exit must surface as EOF so the caller detaches rather than hanging on a dead session.
	if _, err := session.Read(); !errors.Is(err, io.EOF) {
		t.Errorf("after exit, Read = %v, want io.EOF", err)
	}
}

// TestShellRead_EmptyChunksAreNotReturnedAsOutput: an empty write would look like a closed stream to a
// caller that checks len().
func TestShellRead_SkipsEmptyChunks(t *testing.T) {
	g := &sseGateway{frames: []string{
		frame("session", `{"id":"s"}`),
		frame("data", `{"b64":""}`),
		dataFrame("real"),
	}}
	session, _ := shellClient(t, g).AttachShell(context.Background())
	defer session.Close()
	chunk, err := session.Read()
	if err != nil || string(chunk) != "real" {
		t.Fatalf("Read = (%q, %v), want it to skip the empty frame", chunk, err)
	}
}

func TestShellWrite_SendsKeystrokesBase64Encoded(t *testing.T) {
	g := &sseGateway{frames: []string{frame("session", `{"id":"sess-9"}`)}}
	session, err := shellClient(t, g).AttachShell(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Write([]byte("ls -la\n")); err != nil {
		t.Fatal(err)
	}
	sent := g.sent()
	if len(sent) != 1 || string(sent[0]) != "ls -la\n" {
		t.Fatalf("the gateway received %q", sent)
	}
	// Bytes a shell legitimately carries — control characters, high bytes — must survive the round trip.
	if err := session.Write([]byte{0x03, 0x1b, 0xC3, 0xA9, 0x00}); err != nil {
		t.Fatal(err)
	}
	if got := g.sent()[1]; string(got) != string([]byte{0x03, 0x1b, 0xC3, 0xA9, 0x00}) {
		t.Errorf("control bytes were mangled: %q", got)
	}
	// An empty write must not become a request at all.
	if err := session.Write(nil); err != nil {
		t.Fatal(err)
	}
	if len(g.sent()) != 2 {
		t.Errorf("an empty write produced a request: %q", g.sent())
	}
}

// TestShellWrite_AGoneSessionReportsEOF so the caller detaches instead of retrying into nothing.
func TestShellWrite_AGoneSessionReportsEOF(t *testing.T) {
	g := &sseGateway{frames: []string{frame("session", `{"id":"s"}`)}, inputStatus: http.StatusNotFound}
	session, _ := shellClient(t, g).AttachShell(context.Background())
	defer session.Close()
	if err := session.Write([]byte("x")); !errors.Is(err, io.EOF) {
		t.Errorf("writing to a gone session = %v, want io.EOF", err)
	}
}

func TestShellResize(t *testing.T) {
	g := &sseGateway{frames: []string{frame("session", `{"id":"sz"}`)}}
	session, _ := shellClient(t, g).AttachShell(context.Background())
	defer session.Close()
	if err := session.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	got := append([]string(nil), g.resize...)
	g.mu.Unlock()
	if len(got) != 1 || got[0] != "sz:120x40" {
		t.Fatalf("resize sent %v", got)
	}
	// A degenerate size must not be sent: the gateway rejects zero, and sending it wastes a round trip to
	// be told what we already knew.
	if err := session.Resize(0, 40); err != nil {
		t.Fatal(err)
	}
	if err := session.Resize(120, -1); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.resize) != 1 {
		t.Errorf("a degenerate resize was sent: %v", g.resize)
	}
}

// TestDetachKeyIsNotSomethingAShellBinds. Ctrl-] is the telnet convention precisely because no shell uses
// it, so intercepting it cannot steal a keystroke the operator meant for the remote session.
func TestDetachKeyIsTheTelnetConvention(t *testing.T) {
	if DetachKey != 29 {
		t.Errorf("DetachKey = %d, want 29 (ctrl-])", DetachKey)
	}
	// It must not collide with keys a terminal session uses constantly.
	for name, b := range map[string]byte{"ctrl-c": 3, "tab": 9, "enter": 13, "esc": 27, "ctrl-d": 4, "ctrl-z": 26} {
		if DetachKey == b {
			t.Errorf("the detach key collides with %s", name)
		}
	}
	// The operator must be told how to leave, or a passthrough is a trap.
	if !strings.Contains(DetachHint, "ctrl-]") {
		t.Errorf("DetachHint = %q, want it to name the key", DetachHint)
	}
}

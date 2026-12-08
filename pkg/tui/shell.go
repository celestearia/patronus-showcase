// The admin PTY, driven from the terminal.
//
// BUSINESS PURPOSE: the shell pane said "not wired into this terminal yet — use the web admin", which meant
// the one surface an operator is already sitting in could not do the thing they most often open the admin
// for. This is that, over the same three endpoints the web terminal uses: an SSE stream of PTY output,
// base64 keystrokes in, and a resize.
//
// IT IS A BYTE PASSTHROUGH, NOT A PANE. PTY output is raw terminal bytes — cursor moves, colours, a full
// screen editor — so it is written straight through rather than rendered as rows. The shell owns the screen
// while attached, which is why attaching and detaching both repaint.
//
// WHAT THIS IS: remote code execution on the gateway host, by design. It is reachable only because the
// caller already proved loopback and a passcode, and the gateway audits every open and close.
//
// DETACHING ENDS THE SESSION, AND THE EXACT MEANING OF THAT MATTERS. Closing the stream is what the gateway
// watches (HandleStream defers sess.Close()), and that Close kills the shell PROCESS — but with
// cmd.Process.Kill(), which signals the process and not its group. Measured: after a detach, a `sleep` the
// shell had started was still running, in the foreground case as well as the background one.
//
// So the honest statement, and the one the pane now makes, is: the session cannot be resumed, the shell is
// killed, and anything it launched is orphaned to init. Two earlier versions of this copy were wrong in
// opposite directions — "leaving the shell running" and then "ends the session" — and only running a real
// detach against a real gateway and then looking for the child process settled it.
//
// CRITICALITY: HIGH — it runs commands on the host.
// DEPENDENCIES: net/http only; the session protocol mirrors pkg/api/shell.go.
package tui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DetachKey is Ctrl-] — the telnet convention, and chosen because no shell binds it, so it cannot collide
// with something the operator meant for the remote session.
const DetachKey = 29

// DetachHint is what the operator is told on attaching. It names the key, because a passthrough with no
// visible way out is a trap.
const DetachHint = "ctrl-] detaches"

// ShellSession is one attached PTY.
type ShellSession struct {
	client *Client
	id     string
	body   io.ReadCloser
	reader *bufio.Reader
}

// ErrShellUnavailable reports a gateway that would not open a session — the cap is reached, or spawning
// failed. The gateway deliberately does not say which, so neither does this.
var ErrShellUnavailable = errors.New("the gateway could not open a shell session")

// AttachShell opens a PTY session and returns it once the gateway has named it.
//
// It blocks until the session id arrives, so a caller never writes keystrokes into a session that does not
// exist yet — the input endpoint would 404 them and the operator would see their first characters vanish.
func (c *Client) AttachShell(ctx context.Context) (*ShellSession, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/admin/shell/stream", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "text/event-stream")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		response.Body.Close()
		return nil, ErrNotElevated
	default:
		response.Body.Close()
		return nil, ErrShellUnavailable
	}

	session := &ShellSession{client: c, body: response.Body, reader: bufio.NewReader(response.Body)}
	name, payload, err := session.nextEvent()
	if err != nil || name != "session" {
		session.Close()
		return nil, ErrShellUnavailable
	}
	var opened struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(payload, &opened) != nil || opened.ID == "" {
		session.Close()
		return nil, ErrShellUnavailable
	}
	session.id = opened.ID
	return session, nil
}

// ID is the gateway's handle for this session.
func (s *ShellSession) ID() string { return s.id }

// Read returns the next chunk of PTY output, or io.EOF when the shell exited.
//
// Output chunks are returned as they arrive rather than buffered into lines: a PTY emits cursor moves and
// partial lines constantly, and waiting for a newline would make an interactive program unusable.
func (s *ShellSession) Read() ([]byte, error) {
	for {
		name, payload, err := s.nextEvent()
		if err != nil {
			return nil, err
		}
		switch name {
		case "data":
			var chunk struct {
				B64 string `json:"b64"`
			}
			if json.Unmarshal(payload, &chunk) != nil {
				continue // one unreadable frame costs a chunk, not the session
			}
			decoded, err := base64.StdEncoding.DecodeString(chunk.B64)
			if err != nil {
				continue
			}
			if len(decoded) > 0 {
				return decoded, nil
			}
		case "exit":
			return nil, io.EOF
		}
	}
}

// Write sends keystrokes to the PTY.
func (s *ShellSession) Write(keys []byte) error {
	if len(keys) == 0 {
		return nil
	}
	body, _ := json.Marshal(map[string]string{
		"id": s.id, "b64": base64.StdEncoding.EncodeToString(keys),
	})
	response, err := s.client.do(context.Background(), http.MethodPost, "/api/v1/admin/shell/input", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return io.EOF // the session is gone; the caller detaches rather than retrying into nothing
	}
	if response.StatusCode >= 400 {
		return fmt.Errorf("the gateway refused the keystrokes: HTTP %d", response.StatusCode)
	}
	return nil
}

// Resize tells the PTY the terminal's new size, so full-screen programs redraw correctly.
func (s *ShellSession) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"id": s.id, "cols": cols, "rows": rows})
	response, err := s.client.do(context.Background(), http.MethodPost, "/api/v1/admin/shell/resize", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return nil
}

// Close detaches. The gateway tears the session down when the stream closes, and audits it.
func (s *ShellSession) Close() error {
	if s.body == nil {
		return nil
	}
	return s.body.Close()
}

// nextEvent reads one SSE frame: "event: <name>" then "data: <json>" then a blank line.
//
// It tolerates frames it does not recognise — a keep-alive comment, a future event type — because a strict
// parser here would end a working shell session over a frame it did not need.
func (s *ShellSession) nextEvent() (name string, payload []byte, err error) {
	for {
		line, err := s.reader.ReadBytes('\n')
		if err != nil {
			return "", nil, err
		}
		trimmed := bytes.TrimRight(line, "\r\n")
		switch {
		case len(trimmed) == 0, bytes.HasPrefix(trimmed, []byte(":")):
			continue // frame separator or comment
		case bytes.HasPrefix(trimmed, []byte("event:")):
			name = strings.TrimSpace(string(trimmed[len("event:"):]))
		case bytes.HasPrefix(trimmed, []byte("data:")):
			payload = bytes.TrimSpace(trimmed[len("data:"):])
			if name != "" {
				return name, payload, nil
			}
		}
	}
}

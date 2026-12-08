// Operator shell handlers: an interactive PTY on the gateway host, exposed to the Admin console.
//
// BUSINESS PURPOSE: give the elevated operator a real terminal (like SSH) for control that isn't a
// dashboard button. Transport reuses the app's streaming shape — SSE carries PTY output to the browser,
// small POSTs carry keystrokes + resize back — so no WebSocket dependency is added.
// CRITICALITY: HIGH — remote code execution by design. Every route is admin-gated at registration
// (RequirePermission admin.access) and the gateway is loopback/trusted-network only; sessions are bounded
// and audited (see pkg/shell + memory: patronus-admin-shell-network-trust). Client input only ever reaches
// the shell's stdin — never the spawned command's argv.
// DEPENDENCIES: pkg/shell (PTY session manager); writeSSE (chat.go); adminAudit (admin_cleaner.go).
package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"patronus/pkg/shell"
)

// ShellHandler owns the PTY session manager shared across the shell routes.
type ShellHandler struct {
	mgr *shell.Manager
}

// NewShellHandler builds a handler with a fresh session manager (production PTY spawning).
func NewShellHandler() *ShellHandler {
	return &ShellHandler{mgr: shell.NewManager()}
}

// HandleStream opens a PTY and streams its output as Server-Sent Events until the shell exits or the
// client disconnects (which kills the PTY). The first event carries the session id the browser echoes on
// input/resize; output chunks are base64 so binary/ANSI bytes survive SSE's line framing. GET only.
func (h *ShellHandler) HandleStream(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, err := h.mgr.Open()
	if err != nil {
		// Cap reached or spawn failure — never leak which; the console shows "unavailable".
		http.Error(response, "shell unavailable", http.StatusServiceUnavailable)
		return
	}
	defer sess.Close()
	adminAudit(request, "admin.shell.open", "ok", sess.ID())
	defer adminAudit(request, "admin.shell.close", "ok", sess.ID())

	response.Header().Set("Content-Type", "text/event-stream")
	response.Header().Set("Cache-Control", "no-cache")
	response.Header().Set("Connection", "keep-alive")
	response.WriteHeader(http.StatusOK)
	writeSSE(response, "session", map[string]string{"id": sess.ID()})

	// A reader goroutine pumps PTY output onto a channel; the handler selects it against the request
	// context so a disconnected client tears down promptly (defer Close unblocks the read). `done` stops
	// the goroutine if the handler returns first, so it never leaks on a full channel.
	type chunk struct {
		data []byte
		err  error
	}
	out := make(chan chunk, 8)
	done := make(chan struct{})
	defer close(done)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, readErr := sess.Read(buf)
			payload := make([]byte, n)
			copy(payload, buf[:n])
			select {
			case out <- chunk{payload, readErr}:
			case <-done:
				return
			}
			if readErr != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-request.Context().Done():
			return
		case c := <-out:
			if len(c.data) > 0 {
				writeSSE(response, "data", map[string]string{"b64": base64.StdEncoding.EncodeToString(c.data)})
			}
			if c.err != nil {
				writeSSE(response, "exit", map[string]string{})
				return
			}
		}
	}
}

// HandleInput writes base64-decoded keystrokes to a session's PTY. Unknown id → 404 (a stray write never
// lands in the wrong shell); bad base64 → 400. POST only.
func (h *ShellHandler) HandleInput(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID  string `json:"id"`
		B64 string `json:"b64"`
	}
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
		http.Error(response, "bad request", http.StatusBadRequest)
		return
	}
	sess, ok := h.mgr.Get(body.ID)
	if !ok {
		http.NotFound(response, request)
		return
	}
	data, err := base64.StdEncoding.DecodeString(body.B64)
	if err != nil {
		http.Error(response, "bad request", http.StatusBadRequest)
		return
	}
	if _, err := sess.Write(data); err != nil {
		http.Error(response, "write failed", http.StatusBadGateway)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

// HandleResize matches the PTY window to the browser terminal. Unknown id → 404; non-positive dims → 400.
// POST only.
func (h *ShellHandler) HandleResize(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID   string `json:"id"`
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
		http.Error(response, "bad request", http.StatusBadRequest)
		return
	}
	if body.Cols == 0 || body.Rows == 0 {
		http.Error(response, "bad request", http.StatusBadRequest)
		return
	}
	sess, ok := h.mgr.Get(body.ID)
	if !ok {
		http.NotFound(response, request)
		return
	}
	_ = sess.Resize(body.Cols, body.Rows)
	response.WriteHeader(http.StatusNoContent)
}

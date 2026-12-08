package obsd

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// BUSINESS PURPOSE: the console's own port. Serving observability here rather than on the gateway means
// a console poll never queues behind an answer, and an operator reading logs cannot slow down the thing
// they are reading about.
//
// CRITICALITY: MEDIUM. Read-only, loopback-only, and it exposes strictly more than /healthz does.
//
// WHY NO PASSCODE HERE. The gateway gated this behind the permission that also admits a live PTY shell,
// which meant reading a log file required unlocking RCE — and the operator who can reach this port can
// already read the file off their own disk. Protection is the bind address PLUS the Host guard below:
// loopback only, and only when the caller actually meant loopback. The bind address alone is not enough,
// because DNS rebinding turns the victim'''s own browser into a local caller — see guardLoopback.
//
// DEPENDENCIES: the Store (history) and Daemon (health).

// Handler builds the daemon's HTTP surface, behind the loopback guard.
func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", d.handleHealth)
	mux.HandleFunc("GET /api/observability", d.handleQuery)
	// The terminal console: connect and watch.
	mux.HandleFunc("GET /stream", d.handleStream)
	return guardLoopback(mux)
}

// guardLoopback rejects any request whose Host header is not a loopback name.
//
// WHY THIS IS NOT REDUNDANT WITH BINDING TO 127.0.0.1. Binding to loopback stops a remote host from
// connecting directly. It does NOT stop DNS REBINDING: an attacker serves a page from evil.test, lets
// its DNS record re-resolve to 127.0.0.1, and the victim's own browser then issues same-origin requests
// to this port — from the browser's point of view the origin never changed, so it reads the responses
// back. The connection really is from loopback; the intent is not.
//
// The tell is the Host header, which still says evil.test because that is the name the browser was told
// to fetch. Allowlisting it closes the vector with no credential to manage, which matters here: the
// console was deliberately taken out from behind the admin passcode, and reintroducing a secret would
// undo that. This restores the property the bind address was assumed to give — only local callers —
// rather than adding a new gate.
//
// The argument that "a local caller can already read the event file" is what justified dropping
// authentication. That argument covers a local PROCESS. It does not cover a remote page driving the
// local browser, which is exactly what this check is for.
func guardLoopback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden: observability is loopback-only", http.StatusForbidden)
			return
		}
		// A browser attaches Origin to cross-site requests. A same-origin console sends none, so any
		// Origin that is not itself loopback is a cross-site caller and is refused.
		if origin := r.Header.Get("Origin"); origin != "" && !isLoopbackOrigin(origin) {
			http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether a Host header names this machine.
//
// The hostname is compared EXACTLY after splitting the port. A suffix or prefix match would accept
// "127.0.0.1.evil.test" and "evil.test:8010#127.0.0.1", which is how this check is usually got wrong.
func isLoopbackHost(host string) bool {
	if host == "" {
		return false // HTTP/1.1 requires a Host; absent means a malformed or hand-rolled request
	}
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(name, "["), "]"))
	switch name {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	// Any other 127.0.0.0/8 address is still this machine.
	if ip := net.ParseIP(name); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// isLoopbackOrigin applies the same test to an Origin URL.
func isLoopbackOrigin(origin string) bool {
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return isLoopbackHost(parsed.Host)
}

func (d *Daemon) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"service": "patronus-obsd", "status": "ok"})
}

// QueryResponse is the console's payload.
type QueryResponse struct {
	Result
	// Daemon reports the observability stack's own health, so a gap in the console can be attributed.
	Daemon Health `json:"daemon"`
}

func (d *Daemon) handleQuery(w http.ResponseWriter, r *http.Request) {
	q := queryFrom(r)
	q.Limit = clampLimit(r.URL.Query().Get("limit"))
	writeJSON(w, http.StatusOK, QueryResponse{Result: d.store.Select(q), Daemon: d.Health()})
}

// queryFrom builds a filter from the URL, shared by the history and stream endpoints so the two cannot
// interpret the same query string differently.
func queryFrom(r *http.Request) Query {
	q := r.URL.Query()
	return Query{
		Level:     strings.ToUpper(strings.TrimSpace(q.Get("level"))),
		Event:     strings.TrimSpace(q.Get("event")),
		RequestID: strings.TrimSpace(q.Get("request")),
		Since:     parseSince(q.Get("since")),
	}
}

// backlogLines is how much history a stream replays before going live. Default is a screenful.
func backlogLines(r *http.Request) int {
	raw := strings.TrimSpace(r.URL.Query().Get("backlog"))
	if raw == "" {
		return 25
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 25
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

const (
	maxLimit     = 500
	defaultLimit = 100
)

// clampLimit bounds the page. An unparseable value takes the default rather than erroring: a console
// polling with a stale query string should still render.
func clampLimit(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return defaultLimit
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

// parseSince accepts an RFC3339 instant or a relative duration ("15m", "2h"), because both are natural in
// a console. Unparseable means "no cutoff", for the same reason.
func parseSince(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return time.Now().Add(-d)
	}
	return time.Time{}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

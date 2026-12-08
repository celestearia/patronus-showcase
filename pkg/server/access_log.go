package server

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"patronus/pkg/httpx"
	"patronus/pkg/obs"
)

// BUSINESS PURPOSE: record that a request happened, how it ended, and how long it took. Until this
// existed there was no per-request trace at all — `time.Since` appeared nowhere in the request path — so
// "what happened at 14:32?" had no answer beyond whatever a handler had chosen to print.
//
// CRITICALITY: MEDIUM. Nothing depends on it to serve a request; everything depends on it to explain one.
//
// DEPENDENCIES: pkg/obs for the PII-safe sink, pkg/httpx for the request id that joins this line to the
// answer event emitted deeper in the stack.

// accessWriter records the status and byte count the access log reports.
//
// It forwards Flush, which is not optional: /api/chat streams SSE, and a wrapper that swallowed Flush
// would turn a live-streaming answer into one that arrives all at once when the handler returns. Hijack
// and Push are deliberately NOT implemented — nothing in this gateway asserts them, and implementing an
// interface that is never exercised is a liability rather than caution.
type accessWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *accessWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *accessWriter) Write(b []byte) (int, error) {
	// A handler that writes a body without calling WriteHeader has implicitly sent 200.
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (w *accessWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// withAccessLog emits one line per completed request.
//
// THE ROUTE, NOT THE PATH. It logs request.Pattern — the ServeMux pattern that matched — because the raw
// path is attacker- and content-influenced: /api/asset?file=<name> and the catch-all "/" route can both
// carry corpus-derived strings. The pattern is a developer-authored constant, so it is safe by
// construction rather than by sanitising. An unmatched request has no pattern and is reported as
// "unmatched" rather than falling back to the path.
//
// Timing runs to handler RETURN, which for an SSE answer is when the stream closes — the honest
// end-to-end number rather than time-to-first-byte.
func withAccessLog(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		started := time.Now()
		wrapped := &accessWriter{ResponseWriter: response}

		// Seed the correlation id into the context so every obs call made deeper in the stack — the
		// answer event, a figure-anchor failure — carries the same id as this line.
		ctx := obs.WithRequestID(request.Context(), httpx.RequestID(request))

		// Resolve the route EXPLICITLY rather than reading request.Pattern afterwards.
		//
		// ServeMux writes Pattern onto the *http.Request it is handed, and every middleware between here
		// and the mux may hand down a copy — withSecurityHeaders does exactly that to attach a CSP nonce.
		// So the mux stamps a request this frame never sees, and reading Pattern here reported
		// "unmatched" for EVERY request. A unit test wrapping the mux directly passed, because in that
		// arrangement there was no intervening copy; only a live run exposed it.
		//
		// mux.Handler does the same matching and returns the pattern, independent of how many copies the
		// chain makes. It costs one extra trie lookup and cannot drift from the chain's shape.
		route := "unmatched"
		if mux != nil {
			if _, pattern := mux.Handler(request); pattern != "" {
				route = normaliseRoute(pattern)
			}
		}
		next.ServeHTTP(wrapped, request.WithContext(ctx))

		status := wrapped.status
		if status == 0 {
			// The handler returned without writing anything. net/http will send 200; record what the
			// client actually sees rather than a misleading zero.
			status = http.StatusOK
		}
		obs.Info(ctx, "http.request",
			obs.Enum("method", request.Method),
			obs.Enum("route", route),
			obs.Count("status", status),
			obs.Count("bytes", wrapped.bytes),
			obs.Dur("duration_ms", time.Since(started)),
		)
	})
}

// wildcardSegment matches a go 1.22 route wildcard: {id}, or {path...} for a trailing match.
var wildcardSegment = regexp.MustCompile(`\{([A-Za-z0-9_]*)(?:\.\.\.)?\}`)

// normaliseRoute turns a ServeMux pattern into a token pkg/obs will accept.
//
// FOUND BY THE CONSOLE ITSELF, minutes after it first ran: it reported "11 attributes dropped by the log
// guard", and the dropped attribute was `route` on exactly the requests hitting a WILDCARD pattern. Six
// routes carry {id} — every chat-session request — and braces are not in the guard's character class, so
// those routes were silently absent from the access log while every other route logged fine.
//
// Rewritten to the conventional :id form rather than widening the guard to accept braces. The pattern is
// developer-authored either way, but a tighter character class is worth keeping, and ":id" is the more
// familiar notation for a route anyway.
//
//	"GET /api/chat/sessions/{id}/messages" -> "GET:/api/chat/sessions/:id/messages"
func normaliseRoute(pattern string) string {
	pattern = wildcardSegment.ReplaceAllString(pattern, ":$1")
	return strings.ReplaceAll(pattern, " ", ":")
}

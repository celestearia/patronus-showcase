package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"patronus/pkg/httpx"
	"patronus/pkg/obs"
)

// serveThrough runs one request through WithRequestID + withAccessLog wrapped around a real ServeMux,
// which is the only way the matched pattern is populated at all.
func serveThrough(t *testing.T, mux *http.ServeMux, req *http.Request) (string, *httptest.ResponseRecorder) {
	t.Helper()
	var buf lockedBuf
	obs.SetOutput(&buf)
	rec := httptest.NewRecorder()
	httpx.WithRequestID(withAccessLog(mux, mux)).ServeHTTP(rec, req)
	return buf.String(), rec
}

type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// REGRESSION — this failed silently on every request before it was caught.
//
// ServeMux writes the matched pattern onto the *http.Request it is HANDED, and every middleware between
// the access log and the mux may hand down a COPY. Reading Pattern afterwards therefore reported
// "unmatched" for everything. Nothing errored; the feature was simply inert.
func TestAccessLogRecordsTheMatchedRouteNotUnmatched(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) })

	out, _ := serveThrough(t, mux, httptest.NewRequest(http.MethodPost, "/api/chat", nil))

	if strings.Contains(out, "route=unmatched") {
		t.Fatalf("route reported as unmatched for a route that matched: %s", out)
	}
	if !strings.Contains(out, "route=/api/chat") {
		t.Errorf("want route=/api/chat in: %s", out)
	}
}

func TestAccessLogRecordsMethodStatusBytesAndDuration(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("hello"))
	})
	out, _ := serveThrough(t, mux, httptest.NewRequest(http.MethodPost, "/api/chat", nil))
	for _, want := range []string{"http.request", "method=POST", "status=418", "bytes=5", "duration_ms=", "request_id="} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in: %s", want, out)
		}
	}
}

// A handler that writes a body without WriteHeader has sent 200; a handler that writes nothing at all
// has also sent 200. Reporting 0 in either case would be a lie about what the client received.
func TestAccessLogInfersStatusWhenHandlerDoesNotSetIt(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"body without WriteHeader": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) },
		"nothing written at all":   func(http.ResponseWriter, *http.Request) {},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/x", handler)
			out, _ := serveThrough(t, mux, httptest.NewRequest(http.MethodGet, "/x", nil))
			if !strings.Contains(out, "status=200") {
				t.Errorf("want status=200 in: %s", out)
			}
			if strings.Contains(out, "status=0") {
				t.Errorf("reported status=0, which the client never saw: %s", out)
			}
		})
	}
}

// An unmatched request must report the constant, NEVER the path — a 404'd URL is the most
// attacker-controlled string that reaches this code.
func TestAccessLogNeverEmitsTheRawPath(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", func(http.ResponseWriter, *http.Request) {})

	secret := "/nope/CANARY-0000-caption-text"
	out, _ := serveThrough(t, mux, httptest.NewRequest(http.MethodGet, secret, nil))
	if strings.Contains(out, "CANARY") || strings.Contains(out, "caption-text") {
		t.Errorf("LEAK: the raw path reached the access log: %s", out)
	}
	if !strings.Contains(out, "route=unmatched") {
		t.Errorf("want route=unmatched in: %s", out)
	}
	// ...and a query string is the other half of the same risk.
	out, _ = serveThrough(t, mux, httptest.NewRequest(http.MethodGet, "/api/chat?q=CANARY-secret", nil))
	if strings.Contains(out, "CANARY") {
		t.Errorf("LEAK: the query string reached the access log: %s", out)
	}
}

// The correlation id on the access line must be the SAME one a handler sees, or joining the two is
// impossible and the whole exercise is pointless.
func TestAccessLogIDMatchesWhatTheHandlerObserves(t *testing.T) {
	var fromHandler string
	mux := http.NewServeMux()
	mux.HandleFunc("/x", func(_ http.ResponseWriter, r *http.Request) {
		fromHandler = obs.RequestIDFrom(r.Context())
	})
	out, rec := serveThrough(t, mux, httptest.NewRequest(http.MethodGet, "/x", nil))

	if fromHandler == "" {
		t.Fatal("the handler saw no request id in its context — obs calls downstream cannot correlate")
	}
	if !strings.Contains(out, "request_id="+fromHandler) {
		t.Errorf("access line id differs from the handler's %q: %s", fromHandler, out)
	}
	if got := rec.Header().Get(httpx.RequestIDHeader); got != fromHandler {
		t.Errorf("response header id %q differs from the context id %q", got, fromHandler)
	}
}

// SSE is how chat answers stream. A wrapper that swallowed Flush would turn a live answer into one that
// arrives only when the handler returns — a serious regression from a logging change.
func TestAccessWriterPreservesFlush(t *testing.T) {
	flushed := false
	mux := http.NewServeMux()
	mux.HandleFunc("/stream", func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("the handler lost http.Flusher — SSE would buffer until return")
			return
		}
		_, _ = w.Write([]byte("data: x\n\n"))
		flusher.Flush()
		flushed = true
	})
	if _, _ = serveThrough(t, mux, httptest.NewRequest(http.MethodGet, "/stream", nil)); !flushed {
		t.Error("Flush was never reached")
	}
}

// A recovered panic must still produce an access line, carrying the status the client actually got.
// That request is the one most worth having a record of.
func TestAccessLogSurvivesAPanicAndRecordsThe500(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/boom", func(http.ResponseWriter, *http.Request) { panic("kaboom") })

	var buf lockedBuf
	obs.SetOutput(&buf)
	rec := httptest.NewRecorder()
	// The real chain order: access log OUTSIDE recover, so recovery happens first and the access line
	// observes its 500.
	httpx.WithRequestID(withAccessLog(mux, withRecover(mux))).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))

	out := buf.String()
	if !strings.Contains(out, "http.request") {
		t.Fatalf("a panicking request produced no access line: %s", out)
	}
	if !strings.Contains(out, "status=500") {
		t.Errorf("want status=500 in: %s", out)
	}
	if strings.Contains(out, "kaboom") {
		t.Errorf("the panic value reached the access log: %s", out)
	}
}

// Method-prefixed patterns carry a space, which obs rejects in an enum — the attribute would vanish
// silently rather than fail loudly. Normalisation keeps it emitted.
func TestMethodPrefixedPatternsSurviveNormalisation(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/admin/roles", func(http.ResponseWriter, *http.Request) {})
	out, _ := serveThrough(t, mux, httptest.NewRequest(http.MethodPost, "/api/v1/admin/roles", nil))
	if !strings.Contains(out, "route=POST:/api/v1/admin/roles") {
		t.Errorf("method-prefixed pattern was dropped or mangled: %s", out)
	}
}

func TestAccessLogIsConcurrencySafe(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/x", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	handler := httpx.WithRequestID(withAccessLog(mux, mux))

	var buf lockedBuf
	obs.SetOutput(&buf)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
		}()
	}
	wg.Wait()
	if got := strings.Count(buf.String(), "http.request"); got != 64 {
		t.Errorf("logged %d access lines for 64 requests", got)
	}
}

// REGRESSION, and the one that matters: the FIRST version of this test wrapped the mux directly, so
// there was no intervening copy and it passed against the broken code. Only a live run exposed the
// defect — /healthz logged route=unmatched from a real gateway.
//
// withSecurityHeaders copies the request to attach a CSP nonce, which is exactly this shape. The route
// must survive any number of such copies, which is why it is resolved from the mux rather than read back
// off a request the chain may have replaced.
func TestRouteSurvivesMiddlewareThatCopiesTheRequest(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })

	// Stand-in for withSecurityHeaders: hands the mux a copy, so Pattern lands where the outer frame
	// cannot see it.
	copier := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), nonceKey{}, "abc")))
		})
	}

	var buf lockedBuf
	obs.SetOutput(&buf)
	httpx.WithRequestID(withAccessLog(mux, copier(mux))).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))

	out := buf.String()
	if strings.Contains(out, "route=unmatched") {
		t.Fatalf("an intervening request copy broke route resolution again: %s", out)
	}
	if !strings.Contains(out, "route=/healthz") {
		t.Errorf("want route=/healthz in: %s", out)
	}
}

type nonceKey struct{}

// REGRESSION — found by the console reporting on ITSELF.
//
// Minutes after the operator console first ran it showed "11 attributes dropped by the log guard — a
// caller is losing a field". The lost field was `route`, on exactly the requests matching a WILDCARD
// pattern: six routes carry {id}, and braces are not in the guard's character class, so every
// chat-session request was silently absent from the access log while every other route logged fine.
//
// The dropped-attribute counter existed precisely so a silent loss could not stay silent, and this is
// the first thing it caught.
func TestWildcardRoutesKeepTheirRouteAttribute(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/chat/sessions/{id}/messages", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("DELETE /api/chat/sessions/{id}", func(http.ResponseWriter, *http.Request) {})

	for _, tc := range []struct{ method, path, want string }{
		{http.MethodGet, "/api/chat/sessions/abc123/messages", "route=GET:/api/chat/sessions/:id/messages"},
		{http.MethodDelete, "/api/chat/sessions/abc123", "route=DELETE:/api/chat/sessions/:id"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			before := obs.Dropped()
			out, _ := serveThrough(t, mux, httptest.NewRequest(tc.method, tc.path, nil))
			if got := obs.Dropped() - before; got != 0 {
				t.Errorf("%d attributes dropped serving a wildcard route", got)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("want %q in: %s", tc.want, out)
			}
		})
	}
}

// The id VALUE must never appear — only the pattern. A session id in the path is exactly the kind of
// identifier the route-not-path rule exists to keep out.
func TestWildcardRouteLogsThePatternNotTheValue(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/chat/sessions/{id}", func(http.ResponseWriter, *http.Request) {})
	out, _ := serveThrough(t, mux, httptest.NewRequest(http.MethodGet, "/api/chat/sessions/CANARY-0000-secret", nil))
	if strings.Contains(out, "CANARY") {
		t.Errorf("LEAK: the wildcard VALUE reached the log: %s", out)
	}
	if !strings.Contains(out, "route=GET:/api/chat/sessions/:id") {
		t.Errorf("want the pattern in: %s", out)
	}
}

// Every pattern this gateway registers must survive the guard. A new route added with a shape the guard
// rejects would vanish from the access log exactly the way the wildcards did.
func TestEveryRegisteredPatternSurvivesTheGuard(t *testing.T) {
	for _, pattern := range []string{
		"/healthz", "/", "/api/chat", "/api/entity", "/api/asset", "/api/document",
		"GET /api/chat/sessions", "POST /api/chat/sessions",
		"GET /api/chat/sessions/{id}", "GET /api/chat/sessions/{id}/messages",
		"POST /api/chat/sessions/{id}/archive", "POST /api/chat/sessions/{id}/dismiss-notice",
		"DELETE /api/chat/sessions/{id}",
		"/api/v1/admin/observability", "/api/v1/admin/nav/launcher", "/api/v1/admin/shell/stream",
		"POST /api/v1/admin/roles", "/api/v1/user/settings",
		"GET /assets/{path...}", // a trailing wildcard, should one ever be added
	} {
		before := obs.Dropped()
		var buf lockedBuf
		obs.SetOutput(&buf)
		obs.Info(context.Background(), "http.request", obs.Enum("route", normaliseRoute(pattern)))
		if got := obs.Dropped() - before; got != 0 {
			t.Errorf("pattern %q normalises to %q, which the guard REJECTS", pattern, normaliseRoute(pattern))
		}
	}
}

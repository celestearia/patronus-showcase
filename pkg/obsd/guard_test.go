package obsd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// DNS REBINDING is what this guard is for, and it is the one attack a loopback bind does NOT stop: an
// attacker serves a page from evil.test, re-points that name at 127.0.0.1, and the victim's browser then
// makes what it believes are same-origin requests to this port. The connection is genuinely from
// loopback; only the Host header reveals that the caller meant somewhere else.
func TestHostGuardRejectsRebindingAndAcceptsRealLoopback(t *testing.T) {
	daemon, err := New(Config{SocketPath: "/tmp/unused-guard.sock", Capacity: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	handler := daemon.Handler()

	for name, tc := range map[string]struct {
		host string
		want int
	}{
		"ipv4 loopback":       {"127.0.0.1:8010", http.StatusOK},
		"localhost":           {"localhost:8010", http.StatusOK},
		"ipv6 loopback":       {"[::1]:8010", http.StatusOK},
		"127.0.0.0/8":         {"127.0.0.2:8010", http.StatusOK},
		"no port":             {"127.0.0.1", http.StatusOK},
		"uppercase localhost": {"LOCALHOST:8010", http.StatusOK},

		"rebinding target":      {"evil.test:8010", http.StatusForbidden},
		"loopback as a PREFIX":  {"127.0.0.1.evil.test:8010", http.StatusForbidden},
		"loopback as a SUFFIX":  {"evil.test.127.0.0.1x:8010", http.StatusForbidden},
		"localhost substring":   {"notlocalhost:8010", http.StatusForbidden},
		"localhost as a suffix": {"evil.localhost.test:8010", http.StatusForbidden},
		"public ip":             {"203.0.113.5:8010", http.StatusForbidden},
		"empty host":            {"", http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/observability", nil)
			req.Host = tc.host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("Host %q -> %d, want %d", tc.host, rec.Code, tc.want)
			}
		})
	}
}

// A same-origin console sends no Origin. Anything else is a cross-site caller.
func TestOriginGuard(t *testing.T) {
	daemon, _ := New(Config{SocketPath: "/tmp/unused-guard2.sock", Capacity: 10})
	defer daemon.Close()
	handler := daemon.Handler()

	for name, tc := range map[string]struct {
		origin string
		want   int
	}{
		"absent (same-origin fetch)": {"", http.StatusOK},
		"loopback origin":            {"http://127.0.0.1:5173", http.StatusOK},
		"localhost origin":           {"http://localhost:5173", http.StatusOK},
		"attacker origin":            {"https://evil.test", http.StatusForbidden},
		"null origin":                {"null", http.StatusForbidden},
		"lookalike origin":           {"https://127.0.0.1.evil.test", http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/observability", nil)
			req.Host = "127.0.0.1:8010"
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("Origin %q -> %d, want %d", tc.origin, rec.Code, tc.want)
			}
		})
	}
}

// The guard must cover EVERY route, not just the data one. /healthz confirms the service exists and is
// reconnaissance in its own right.
func TestGuardCoversHealthzToo(t *testing.T) {
	daemon, _ := New(Config{SocketPath: "/tmp/unused-guard3.sock", Capacity: 10})
	defer daemon.Close()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Host = "evil.test"
	rec := httptest.NewRecorder()
	daemon.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("/healthz answered a rebinding Host with %d", rec.Code)
	}
}

// A refusal must not describe the service it is refusing.
func TestRefusalLeaksNothing(t *testing.T) {
	daemon, _ := New(Config{SocketPath: "/tmp/unused-guard4.sock", Capacity: 10})
	defer daemon.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/observability", nil)
	req.Host = "evil.test"
	rec := httptest.NewRecorder()
	daemon.Handler().ServeHTTP(rec, req)
	for _, forbidden := range []string{"patronus", "corpus", "chunks", "events"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Errorf("the 403 body mentions %q: %s", forbidden, rec.Body.String())
		}
	}
}

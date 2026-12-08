package httpx

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"patronus/pkg/obs"
)

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// An open breaker silently changes what the gateway does — requests fail fast instead of reaching the
// worker — and nothing recorded it. "The worker got slow and the breaker opened" is the single most
// useful line in an incident.
func TestBreakerTransitionsAreRecorded(t *testing.T) {
	var buf syncBuf
	obs.SetOutput(&buf)

	breaker := NewEWMABreaker(1.0, 0.5, 20*time.Millisecond)
	// Drive it open.
	for i := 0; i < 40 && breaker.State() == StateClosed; i++ {
		breaker.RecordOutcome(true)
	}
	if breaker.State() != StateOpen {
		t.Fatalf("fixture did not trip the breaker; state=%v", breaker.State())
	}
	if out := buf.String(); !strings.Contains(out, "breaker.transition") || !strings.Contains(out, "state=open") {
		t.Fatalf("the trip was not recorded: %s", out)
	}

	// Cooldown, then a probe moves it to half-open.
	time.Sleep(30 * time.Millisecond)
	if !breaker.Allow() {
		t.Fatal("cooldown elapsed but no probe was admitted")
	}
	if out := buf.String(); !strings.Contains(out, "state=half_open") {
		t.Errorf("the half-open transition was not recorded: %s", out)
	}

	// Successful probes close it again — recovery matters as much as failure.
	for i := 0; i < 5 && breaker.State() != StateClosed; i++ {
		breaker.RecordOutcome(false)
	}
	if breaker.State() != StateClosed {
		t.Fatalf("breaker did not recover; state=%v", breaker.State())
	}
	if out := buf.String(); !strings.Contains(out, "state=closed") {
		t.Errorf("recovery was not recorded: %s", out)
	}
}

// RecordOutcome runs on EVERY worker outcome. Emitting when nothing changed would flood the log and
// bury the transitions that matter.
func TestUnchangedStateEmitsNothing(t *testing.T) {
	var buf syncBuf
	obs.SetOutput(&buf)
	breaker := NewEWMABreaker(1.0, 0.99, time.Second)
	for i := 0; i < 50; i++ {
		breaker.RecordOutcome(false) // all successes: stays closed throughout
	}
	if got := strings.Count(buf.String(), "breaker.transition"); got != 0 {
		t.Errorf("emitted %d transition lines while the state never changed", got)
	}
}

// The emit must happen OUTSIDE the breaker's mutex — a file write on the path of every worker outcome
// while holding the lock would serialise the gateway. Run under -race with heavy contention.
func TestBreakerEmitIsNotHeldUnderTheLock(t *testing.T) {
	var buf syncBuf
	obs.SetOutput(&buf)
	breaker := NewEWMABreaker(1.0, 0.5, time.Millisecond)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				breaker.Allow()
				breaker.RecordOutcome(j%3 == 0)
			}
		}(i)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent breaker use deadlocked — the emit is likely inside the lock")
	}
}

// A throttled request is a real behaviour change: the client saw a 429 and the gateway recorded nothing.
func TestLimiterRejectionIsRecorded(t *testing.T) {
	var buf syncBuf
	obs.SetOutput(&buf)

	limiter := NewTokenBucketLimiter(1, 0.0001) // one token, effectively no refill
	handler := limiter.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	var last int
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/chat", nil))
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("the fixture never throttled; last status %d", last)
	}
	out := buf.String()
	if !strings.Contains(out, "limiter.throttled") {
		t.Errorf("a 429 was served with nothing recorded: %s", out)
	}
	if !strings.Contains(out, "limited=true") {
		t.Errorf("want limited=true in: %s", out)
	}
}

// The events must carry no request content — the limiter sees every request, including their paths.
func TestDegradationEventsCarryNoContent(t *testing.T) {
	var buf syncBuf
	obs.SetOutput(&buf)
	limiter := NewTokenBucketLimiter(1, 0.0001)
	handler := limiter.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for i := 0; i < 4; i++ {
		handler.ServeHTTP(httptest.NewRecorder(),
			httptest.NewRequest(http.MethodPost, "/api/chat?q=SECRET-CAPTION-TEXT", nil))
	}
	if strings.Contains(buf.String(), "SECRET") {
		t.Errorf("LEAK: the query string reached a degradation event: %s", buf.String())
	}
}

// A dropped attribute is invisible by design, so assert the degradation events survive the guard intact.
func TestDegradationEventsAreNotSilentlyDropped(t *testing.T) {
	var buf syncBuf
	obs.SetOutput(&buf)
	before := obs.Dropped()

	b := NewEWMABreaker(1.0, 0.5, time.Millisecond)
	for i := 0; i < 40 && b.State() == StateClosed; i++ {
		b.RecordOutcome(true)
	}
	if got := obs.Dropped() - before; got != 0 {
		t.Errorf("%d attributes dropped emitting a breaker transition — the allowlist is missing a key", got)
	}
	for _, want := range []string{"component=worker", "state=open", "reason=closed"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("want %q in: %s", want, buf.String())
		}
	}
}

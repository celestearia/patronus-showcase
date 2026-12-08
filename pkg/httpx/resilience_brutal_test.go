package httpx

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

// tripped returns a breaker forced Open (tiny window => a single error saturates the EWMA), with the
// given cooldown so half-open timing is testable.
func tripped(t *testing.T, cooldown time.Duration) *EWMABreaker {
	t.Helper()
	b := NewEWMABreaker(0.1, 0.25, cooldown)
	b.RecordOutcome(true)
	if b.State() != StateOpen {
		t.Fatalf("setup: breaker should be Open after a saturating error, got %v", b.State())
	}
	return b
}

func TestEWMABreakerSingleErrorDoesNotTrip(t *testing.T) {
	b := NewEWMABreaker(30.0, 0.25, time.Second) // wide window => one error stays well under threshold
	b.RecordOutcome(true)
	if b.State() != StateClosed {
		t.Fatalf("a single isolated error must not trip a 30s-window breaker, got %v", b.State())
	}
	if !b.Allow() {
		t.Fatal("closed breaker must allow")
	}
}

func TestEWMABreakerOpenBlocksThenHalfOpensAfterCooldown(t *testing.T) {
	b := tripped(t, 20*time.Millisecond)
	if b.Allow() {
		t.Fatal("Open breaker must fail fast during cooldown")
	}
	time.Sleep(30 * time.Millisecond)
	if !b.Allow() {
		t.Fatal("breaker should half-open (allow a probe) after cooldown")
	}
	if b.State() != StateHalfOpen {
		t.Fatalf("state should be HalfOpen after the first post-cooldown probe, got %v", b.State())
	}
}

func TestEWMABreakerHalfOpenAdmitsBoundedProbes(t *testing.T) {
	b := tripped(t, 10*time.Millisecond)
	time.Sleep(15 * time.Millisecond)
	allowed := 0
	for i := 0; i < 20; i++ {
		if b.Allow() {
			allowed++
		}
	}
	if allowed != closeSuccesses {
		t.Fatalf("half-open must admit exactly %d bounded probes, got %d (unbounded flood?)", closeSuccesses, allowed)
	}
}

func TestEWMABreakerHalfOpenClosesAfterEnoughSuccesses(t *testing.T) {
	b := tripped(t, 10*time.Millisecond)
	time.Sleep(15 * time.Millisecond)
	b.Allow() // enter half-open
	for i := 0; i < closeSuccesses; i++ {
		b.RecordOutcome(false)
	}
	if b.State() != StateClosed {
		t.Fatalf("half-open should close after %d successes, got %v", closeSuccesses, b.State())
	}
	if !b.Allow() {
		t.Fatal("closed breaker must allow again")
	}
}

func TestEWMABreakerHalfOpenReopensOnFailure(t *testing.T) {
	b := tripped(t, 10*time.Millisecond)
	time.Sleep(15 * time.Millisecond)
	b.Allow() // enter half-open
	b.RecordOutcome(true)
	if b.State() != StateOpen {
		t.Fatalf("a failed probe must immediately re-open, got %v", b.State())
	}
	if b.Allow() {
		t.Fatal("re-opened breaker must block during the fresh cooldown")
	}
}

func TestEWMABreakerConcurrentAccessRaceSafe(t *testing.T) {
	b := DefaultEWMABreaker()
	var wg sync.WaitGroup
	for g := 0; g < 64; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 300; j++ {
				b.Allow()
				b.RecordOutcome((id+j)%4 == 0)
				_ = b.State()
			}
		}(g)
	}
	wg.Wait()
	switch b.State() { // must be a valid state, never corrupted
	case StateClosed, StateOpen, StateHalfOpen:
	default:
		t.Fatalf("breaker in invalid state after concurrent hammering: %v", b.State())
	}
}

func TestTokenBucketDeniesAfterBurstWithValidRetryAfter(t *testing.T) {
	l := NewTokenBucketLimiter(3.0, 0.5)
	for i := 0; i < 3; i++ {
		if ok, _ := l.AllowSession("s"); !ok {
			t.Fatalf("burst request %d within capacity must pass", i)
		}
	}
	ok, retry := l.AllowSession("s")
	if ok {
		t.Fatal("request beyond burst capacity must be denied")
	}
	if retry < 1 {
		t.Fatalf("Retry-After must be >= 1 second, got %d", retry)
	}
}

func TestTokenBucketPerSessionIsolation(t *testing.T) {
	l := NewTokenBucketLimiter(1.0, 0.5)
	l.AllowSession("A") // consume A's only token
	if ok, _ := l.AllowSession("A"); ok {
		t.Fatal("session A must be exhausted")
	}
	if ok, _ := l.AllowSession("B"); !ok {
		t.Fatal("session B has its own independent bucket")
	}
}

func TestTokenBucketRefillsOverTime(t *testing.T) {
	l := NewTokenBucketLimiter(1.0, 100.0) // fast refill for a fast test
	l.AllowSession("s")                    // creates bucket with 0 tokens left
	if ok, _ := l.AllowSession("s"); ok {
		t.Fatal("bucket should be empty immediately after creation-consume")
	}
	time.Sleep(30 * time.Millisecond) // 100/s * 0.03 = 3 tokens (capped at 1)
	if ok, _ := l.AllowSession("s"); !ok {
		t.Fatal("bucket must refill over time")
	}
}

func TestTokenBucketMapStaysBounded(t *testing.T) {
	l := NewTokenBucketLimiter(5.0, 0.5)
	for i := 0; i < maxBuckets+1000; i++ {
		l.AllowSession(fmt.Sprintf("session-%d", i))
	}
	l.mu.Lock()
	n := len(l.buckets)
	l.mu.Unlock()
	if n > maxBuckets {
		t.Fatalf("bucket map unbounded (memory leak): %d > cap %d", n, maxBuckets)
	}
}

func TestMiddlewareOnlyLimitsChatAndEmitsIntegerRetryAfter(t *testing.T) {
	l := NewTokenBucketLimiter(2.0, 0.5)
	handler := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// A cheap route must never be rate-limited, even far beyond the burst.
	for i := 0; i < 10; i++ {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("/healthz must not be rate-limited, got %d on request %d", rr.Code, i)
		}
	}

	// The generation route is limited after its burst; the 429 carries a valid Retry-After.
	lastCode := http.StatusOK
	retryAfter := ""
	for i := 0; i < 6; i++ {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/chat", nil)
		req.AddCookie(&http.Cookie{Name: authCookieName, Value: "user-1"})
		handler.ServeHTTP(rr, req)
		lastCode = rr.Code
		retryAfter = rr.Header().Get("Retry-After")
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after exhausting the /api/chat burst, got %d", lastCode)
	}
	// Regression guard: Retry-After must be integer seconds ("2"), never a duration string ("2ns").
	if secs, err := strconv.Atoi(retryAfter); err != nil || secs < 1 {
		t.Fatalf("Retry-After must be integer seconds >= 1, got %q", retryAfter)
	}
}

func TestMiddlewareCookieScopesBucketsPerUser(t *testing.T) {
	l := NewTokenBucketLimiter(1.0, 0.5)
	handler := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	call := func(user string) int {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/chat", nil)
		req.AddCookie(&http.Cookie{Name: authCookieName, Value: user})
		handler.ServeHTTP(rr, req)
		return rr.Code
	}
	if call("alice") != http.StatusOK {
		t.Fatal("alice's first request should pass")
	}
	if call("alice") != http.StatusTooManyRequests {
		t.Fatal("alice's second request should be limited (bucket=1)")
	}
	if call("bob") != http.StatusOK {
		t.Fatal("bob has an independent bucket keyed by his cookie")
	}
}

func TestLimiterConcurrentRaceSafe(t *testing.T) {
	l := NewTokenBucketLimiter(5.0, 10.0)
	var wg sync.WaitGroup
	for g := 0; g < 64; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("s%d", id%8)
			for j := 0; j < 300; j++ {
				l.AllowSession(key)
			}
		}(g)
	}
	wg.Wait()
}

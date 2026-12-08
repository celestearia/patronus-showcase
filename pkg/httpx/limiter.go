// Package httpx provides mathematical resilience middleware for the Patronus Go gateway.
//
//  1. BUSINESS PURPOSE:
//     Enforces a token-bucket rate limiter per session ID to smooth burst traffic
//     and protect the local laptop GPU/RAM from parallel model request overloading.
//
//  2. CRITICALITY LEVEL:
//     HIGH - Direct guard against Denial of Service and local compute starvation.
//
// 3. INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Plugs into request handler stack in pkg/server/server.go.
//   - Downstream: Protects pkg/api/ chat handlers.
package httpx

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"

	"patronus/pkg/obs"
	"time"
)

// maxBuckets bounds the per-session bucket map so it can't grow without limit (memory-safety — the
// whole point of the limiter). When exceeded, idle/fully-refilled buckets are evicted first.
const maxBuckets = 4096

// rateLimitedPaths are the routes the limiter guards. Health, entity disclosure, session CRUD and
// static assets are cheap and must not be throttled.
//
// /api/chat is here because generation is expensive. The two auth routes are here because they are the
// only UNAUTHENTICATED routes that accept a credential, and until ADR-0017 there was nothing to
// protect: this limiter guarded exactly one path, so adding a password endpoint would have shipped an
// unthrottled online guessing oracle that also spends ~200ms of key-derivation CPU per attempt -- a
// denial of service from five connections, before anyone guessed anything.
//
// There is deliberately no account lockout to go with this. Lockout has its own policy question (it
// can be used to deny service to a named person, including the only administrator), and rate limiting
// is the control that does not have that failure mode. The absence is recorded in threat-model T8
// rather than left to be discovered.
var rateLimitedPaths = map[string]bool{
	"/api/chat":          true,
	"/api/v1/auth/login": true,
	"/api/v1/auth/claim": true,
}

// authCookieName identifies the caller's session (same name as pkg/api issues). The retired
// patronus_local_session is no longer consulted: it carries no identity, so keying a bucket on it would
// let a caller reset their own bucket by sending a cookie that means nothing.
const authCookieName = "patronus_auth"

type tokenBucket struct {
	tokens     float64
	maxTokens  float64
	refillRate float64
	lastRefill time.Time
}

// TokenBucketLimiter manages per-session token buckets.
type TokenBucketLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*tokenBucket
	maxTokens  float64
	refillRate float64
}

// NewTokenBucketLimiter creates a rate limiter (default: capacity=5, refill=0.5 tokens/sec).
func NewTokenBucketLimiter(maxTokens float64, refillRate float64) *TokenBucketLimiter {
	return &TokenBucketLimiter{
		buckets:    make(map[string]*tokenBucket),
		maxTokens:  maxTokens,
		refillRate: refillRate,
	}
}

// DefaultLimiter creates a standard production limiter (capacity=5, 1 token per 2 sec).
func DefaultLimiter() *TokenBucketLimiter {
	return NewTokenBucketLimiter(5.0, 0.5)
}

// AllowSession consumes 1 token if available for sessionKey. Returns (allowed, retryAfterSeconds).
func (l *TokenBucketLimiter) AllowSession(sessionKey string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	tb, exists := l.buckets[sessionKey]
	if !exists {
		l.evictIfFull(now)
		tb = &tokenBucket{
			tokens:     l.maxTokens - 1.0,
			maxTokens:  l.maxTokens,
			refillRate: l.refillRate,
			lastRefill: now,
		}
		l.buckets[sessionKey] = tb
		return true, 0
	}

	elapsed := now.Sub(tb.lastRefill).Seconds()
	tb.lastRefill = now
	tb.tokens = math.Min(tb.maxTokens, tb.tokens+(elapsed*tb.refillRate))

	if tb.tokens >= 1.0 {
		tb.tokens -= 1.0
		return true, 0
	}

	needed := 1.0 - tb.tokens
	retryAfter := int(math.Ceil(needed / tb.refillRate))
	if retryAfter < 1 {
		retryAfter = 1
	}
	return false, retryAfter
}

// evictIfFull bounds the bucket map. Caller must hold l.mu. When at capacity it drops the single
// oldest-touched bucket (an idle session); O(n) only at the cap, which is rare.
func (l *TokenBucketLimiter) evictIfFull(now time.Time) {
	if len(l.buckets) < maxBuckets {
		return
	}
	var oldestKey string
	oldest := now
	for key, tb := range l.buckets {
		if tb.lastRefill.Before(oldest) || oldestKey == "" {
			oldest = tb.lastRefill
			oldestKey = key
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

// sessionKey identifies the caller by their session cookie, falling back to the peer IP.
//
// THE FALLBACK STRIPS THE PORT, and that is a fix rather than a tidy-up. r.RemoteAddr is "ip:port" with
// an EPHEMERAL port, so keying on it gave every new TCP connection a fresh bucket -- which meant the
// anonymous path was never throttled at all, and nothing noticed because the only guarded route was one
// an authenticated client reached with a cookie. On a login endpoint that gap is the whole control.
//
// An unsplittable value is used as-is rather than discarded: a single shared bucket for malformed peer
// addresses is a worse outcome than a slightly coarse one, but it is far better than no bucket.
func sessionKey(r *http.Request) string {
	if cookie, err := r.Cookie(authCookieName); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

// Middleware rate-limits only the expensive generation endpoint; all other routes pass through.
func (l *TokenBucketLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !rateLimitedPaths[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		allowed, retryAfter := l.AllowSession(sessionKey(r))
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter)) // seconds, per RFC 7231
			// A throttled request is a real behaviour change and was previously invisible: the client
			// saw a 429 and the gateway recorded nothing about why it was shedding load.
			obs.Warn(r.Context(), "limiter.throttled",
				obs.Enum("component", "http"), obs.Flag("limited", true))
			_ = WriteError(w, r, http.StatusTooManyRequests, ErrorDetail{
				Code:           "rate_limit_exceeded",
				Message:        "Too many requests sent too quickly.",
				DataChanged:    false,
				SafeNextAction: "Wait a few seconds before asking another question.",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

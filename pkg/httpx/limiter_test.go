package httpx

import (
	"testing"
)

func TestTokenBucketLimiterEnforcesMaxTokens(t *testing.T) {
	limiter := NewTokenBucketLimiter(3.0, 0.5)

	session := "session_test_123"

	// Capacity is 3, so 3 immediate requests should be allowed
	for i := 1; i <= 3; i++ {
		allowed, _ := limiter.AllowSession(session)
		if !allowed {
			t.Fatalf("expected request %d to be allowed", i)
		}
	}

	// 4th request must be blocked
	allowed, retryAfter := limiter.AllowSession(session)
	if allowed {
		t.Fatal("expected 4th immediate request to be blocked")
	}
	if retryAfter <= 0 {
		t.Fatalf("expected positive retryAfter, got %d", retryAfter)
	}
}

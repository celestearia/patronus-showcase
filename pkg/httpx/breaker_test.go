package httpx

import (
	"testing"
	"time"
)

func TestEWMABreakerTripsOnErrors(t *testing.T) {
	breaker := NewEWMABreaker(1.0, 0.20, 100*time.Millisecond)

	if !breaker.Allow() {
		t.Fatal("expected breaker to allow initially")
	}

	for i := 0; i < 5; i++ {
		breaker.RecordOutcome(true)
	}

	if breaker.Allow() {
		t.Fatal("expected breaker to trip and reject requests")
	}

	if breaker.State() != StateOpen {
		t.Fatalf("expected state Open, got %v", breaker.State())
	}

	time.Sleep(120 * time.Millisecond)

	if !breaker.Allow() {
		t.Fatal("expected breaker to transition to HalfOpen after cooldown")
	}

	for i := 0; i < 5; i++ {
		breaker.RecordOutcome(false)
	}

	if breaker.State() != StateClosed {
		t.Fatalf("expected state Closed after successful recovery, got %v", breaker.State())
	}
}

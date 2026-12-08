// Package httpx provides mathematical resilience middleware for the Patronus Go gateway.
//
//  1. BUSINESS PURPOSE:
//     Implements an EWMA-governed tri-state circuit breaker to protect the local Ollama
//     and Python worker processes from cascade failures during stalls or high load.
//
//  2. CRITICALITY LEVEL:
//     CRITICAL - Protects system memory, prevents goroutine leaks, and fails fast (<1ms)
//     when upstream AI worker services are unavailable.
//
// 3. INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Used as middleware in pkg/server/server.go and pkg/api/chat.go.
//   - Downstream: Protects pkg/llm/ worker HTTP clients.
package httpx

import (
	"context"
	"errors"
	"math"
	"sync"

	"patronus/pkg/obs"
	"time"
)

// CircuitState represents the 3-state automaton for the circuit breaker.
type CircuitState int

const (
	StateClosed CircuitState = iota
	StateOpen
	StateHalfOpen
)

// String renders a state as a log-safe token. Named rather than numeric because "state=open" is
// greppable and "state=1" is a lookup.
func (c CircuitState) String() string {
	switch c {
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}

var ErrCircuitOpen = errors.New("circuit breaker open: worker runtime unavailable")

// EWMABreaker implements a thread-safe EWMA-governed circuit breaker.
type EWMABreaker struct {
	mu            sync.Mutex
	state         CircuitState
	ewmaError     float64
	lastUpdate    time.Time
	tripTime      time.Time
	successCount  int
	halfOpenGrant int // probes handed out since entering half-open (bounded)
	windowSeconds float64
	tripThreshold float64
	cooldown      time.Duration
}

// closeSuccesses is the number of consecutive half-open successes required to fully close, and also
// the cap on concurrent half-open probes — so recovery is tested by a bounded trickle, never a flood.
const closeSuccesses = 5

// NewEWMABreaker initializes a circuit breaker with EWMA window, trip threshold, and cooldown.
func NewEWMABreaker(windowSec float64, tripThreshold float64, cooldown time.Duration) *EWMABreaker {
	return &EWMABreaker{
		state:         StateClosed,
		ewmaError:     0.0,
		lastUpdate:    time.Now(),
		windowSeconds: windowSec,
		tripThreshold: tripThreshold,
		cooldown:      cooldown,
	}
}

// DefaultEWMABreaker creates a default production breaker (30s window, 25% error threshold, 15s cooldown).
func DefaultEWMABreaker() *EWMABreaker {
	return NewEWMABreaker(30.0, 0.25, 15*time.Second)
}

// Allow checks whether an execution attempt is allowed under current state.
func (b *EWMABreaker) Allow() bool {
	var from, to CircuitState
	defer func() { reportTransition(from, to) }()

	b.mu.Lock()
	defer b.mu.Unlock()
	from = b.state
	defer func() { to = b.state }()

	now := time.Now()
	if b.state == StateOpen {
		if now.Sub(b.tripTime) >= b.cooldown {
			b.state = StateHalfOpen
			b.successCount = 0
			b.halfOpenGrant = 1 // this request is the first probe
			return true
		}
		return false
	}
	if b.state == StateHalfOpen {
		// Bounded probing: admit at most closeSuccesses probes before requiring outcomes, so a
		// burst can't flood a half-recovered worker. Excess requests fail fast until the trickle
		// resolves (all succeed -> Closed; any fails -> Open).
		if b.halfOpenGrant >= closeSuccesses {
			return false
		}
		b.halfOpenGrant++
		return true
	}
	return true
}

// RecordOutcome updates the EWMA error metric and shifts state.
func (b *EWMABreaker) RecordOutcome(isError bool) {
	// Registered BEFORE the unlock defer, so LIFO ordering runs it AFTER the mutex is released. Emitting
	// while holding the breaker's lock would put a file write on the path of every worker outcome.
	var from, to CircuitState
	defer func() { reportTransition(from, to) }()

	b.mu.Lock()
	defer b.mu.Unlock()
	from = b.state
	defer func() { to = b.state }()

	now := time.Now()
	dt := now.Sub(b.lastUpdate).Seconds()
	if dt <= 0.01 {
		dt = 0.5 // Default tick step for sub-millisecond updates
	}
	b.lastUpdate = now

	gamma := 1.0 - math.Exp(-dt/b.windowSeconds)
	x := 0.0
	if isError {
		x = 1.0
	}
	b.ewmaError = ((1.0 - gamma) * b.ewmaError) + (gamma * x)

	if b.state == StateClosed && b.ewmaError > b.tripThreshold {
		b.state = StateOpen
		b.tripTime = now
	} else if b.state == StateHalfOpen {
		if isError {
			b.state = StateOpen
			b.tripTime = now
		} else {
			b.successCount++
			if b.successCount >= closeSuccesses {
				b.state = StateClosed
				b.ewmaError = 0.0
			}
		}
	}
}

// State returns the current circuit state.
func (b *EWMABreaker) State() CircuitState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// reportTransition emits a circuit state change.
//
// BUSINESS PURPOSE: an open breaker silently changes what the gateway does — requests fail fast instead
// of reaching the worker — and until now nothing recorded it. "The worker got slow at 14:32 and the
// breaker opened" is the single most useful line in an incident, and it did not exist.
//
// A no-op when nothing changed, which is the overwhelmingly common case: this runs on every outcome.
func reportTransition(from, to CircuitState) {
	if from == to {
		return
	}
	// No request context: a breaker trip is a PROCESS state change, not one request's story. It is
	// correlated by time rather than by request id.
	obs.Warn(context.Background(), "breaker.transition",
		obs.Enum("component", "worker"),
		obs.Enum("state", to.String()),
		obs.Enum("reason", from.String()))
}

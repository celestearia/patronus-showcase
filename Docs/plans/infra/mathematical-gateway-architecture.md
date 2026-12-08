# Mathematical & Resilient Go Gateway Architecture Specification

**Status**: Proposed (partially implemented — see the Review in §6)  

**Date**: 2026-08-04  
**Developer**: Aria CELESTE  
**Target Package**: `pkg/server/`, `pkg/httpx/`, `pkg/llm/`, `pkg/cache/`  

---

## 1. Executive Summary & Business Purpose

### 1.1 Business Purpose
The Go API Gateway is the single entrypoint for all FSE Chat and Admin requests in Project Patronus. Running on resource-constrained local hardware (e.g. Field Service laptops or on-premise local servers), the gateway must remain responsive, predictable, and memory-safe under bursty request loads, network stalls, or worker microservice failures.

This plan specifies a **mathematically rigorous Gateway Architecture** introducing:
1. **EWMA-Governed Tri-State Circuit Breaker** for upstream worker/Ollama protection.
2. **Token-Bucket Rate Limiter & Backpressure Controller** for local resource protection.
3. **High-Precision Cosine Vector Semantic Cache** for sub-2ms query responses.
4. **Ring-Buffered Non-Blocking SSE Streamer** preventing slow-client goroutine leaks.

### 1.2 Criticality Level
`[CRITICAL]` — Direct impact on system stability, latency bounds, memory ceiling, and fault isolation across all local gateway operations.

### 1.3 Upstream & Downstream Interconnections
* **Upstream**: Consumes incoming browser requests (`/api/chat`, `/api/entity`, `/healthz`).
* **Downstream**: Proxies requests to Python worker (`services/ingest`), Ollama inference, and SQLite storage.

---

## 2. Mathematical Formalization of Gateway Subsystems

```mermaid
flowchart LR
    B["Browser client"] --> L["Token-bucket limiter"]
    L --> C["Vector semantic cache"]
    C --> K["EWMA circuit breaker"]
    K --> W["Worker / Ollama"]
    L -. "drop / 429" .-> Lx(["rejected"])
    C -. "hit &lt;2 ms" .-> Cx(["served from cache"])
    K -. "trip / fail fast" .-> Kx(["shed"])
```

---

### Component 1: EWMA-Governed Tri-State Circuit Breaker

To protect the local Ollama and Python worker processes from cascade failures, the gateway maintains an Exponentially Weighted Moving Average (EWMA) error rate estimator $\bar{e}_t \in [0, 1]$:

$$\bar{e}_t = (1 - \gamma) \cdot \bar{e}_{t-\Delta t} + \gamma \cdot x_t$$

Where:
* $x_t \in \{0, 1\}$ indicates request outcome ($x_t = 1$ for timeout, HTTP 5xx, or connection refusal; $x_t = 0$ for HTTP 2xx).
* $\gamma = 1 - e^{-\Delta t / \tau_{\text{window}}}$ is the smoothing factor with time window $\tau_{\text{window}} = 30\text{s}$.

#### State Transition Logic
Let state $S \in \{\text{Closed}, \text{Open}, \text{HalfOpen}\}$:

$$S_{t+\Delta t} = \begin{cases}
\text{Open} & \text{if } S_t = \text{Closed} \text{ and } \bar{e}_t > \theta_{\text{trip}} \quad (\theta_{\text{trip}} = 0.25) \\
\text{HalfOpen} & \text{if } S_t = \text{Open} \text{ and } t - t_{\text{trip}} \ge T_{\text{cooldown}} \quad (T_{\text{cooldown}} = 15\text{s}) \\
\text{Closed} & \text{if } S_t = \text{HalfOpen} \text{ and } N_{\text{success}} \ge 5 \\
S_t & \text{otherwise}
\end{cases}$$

When $S = \text{Open}$, requests fail fast in $<1\text{ms}$ with a sanitized `503 Service Unavailable` JSON response without invoking background runtimes.

---

### Component 2: Token-Bucket Rate Limiter & Burst Smoothing

Local laptops cannot execute arbitrary numbers of parallel vector retrievals or Ollama inferences. Request flow is governed by a dual-token bucket for every session $s$:

$$\text{Tokens}_s(t) = \min \left( C_{\text{max}}, \text{Tokens}_s(t_0) + (t - t_0) \cdot r_{\text{refill}} \right)$$

Where:
* Capacity $C_{\text{max}} = 5$ tokens (maximum burst capacity).
* Refill rate $r_{\text{refill}} = 0.5$ tokens/sec (1 query allowed every 2 seconds).
* Cost per request: $\Delta \text{Token} = 1.0$.
* If $\text{Tokens}_s(t) < 1.0$, request is rejected with `HTTP 429 Too Many Requests` and header `Retry-After: 2`.

---

### Component 3: Cosine Vector Semantic Response Cache

Repeated queries (e.g. multiple FSEs asking about error code `E-402`) bypass model inference entirely if semantic similarity exceeds cache threshold $\delta_{\text{hit}} = 0.96$.

Let query vector $\mathbf{e}(q) \in \mathbb{R}^d$ ($d = 1024$). The in-memory cache $\mathcal{M}_{\text{cache}}$ maps cached entries $(q_i, \mathbf{e}(q_i), A_i)$. For incoming query $q$:

$$i^* = \operatorname*{arg\,max}_{i \in \mathcal{M}_{\text{cache}}} \left( \frac{\mathbf{e}(q) \cdot \mathbf{e}(q_i)}{\|\mathbf{e}(q)\|_2 \|\mathbf{e}(q_i)\|_2} \right)$$

$$\text{CacheHit}(q) = \begin{cases}
A_{i^*} & \text{if } S_{\text{dense}}(q, q_{i^*}) \ge \delta_{\text{hit}} \quad (\delta_{\text{hit}} = 0.96) \\
\text{Miss} & \text{otherwise}
\end{cases}$$

On a hit, answer $A_{i^*}$ is streamed directly via SSE in $<2\text{ms}$, saving ~3–10 seconds of LLM execution and zero GPU utilization.

---

### Component 4: Non-Blocking Ring-Buffered SSE Streamer

To prevent slow client connections from clogging gateway HTTP worker goroutines, SSE tokens are written to a fixed-size ring buffer:

```mermaid
flowchart LR
    S["Worker stream"] --> Buf["Channel buffer<br/>capacity B_cap = 256"]
    Buf --> Wr["Non-blocking writer"]
    Wr --> F["Flusher"]
```

If the client's TCP socket stalls and channel capacity exceeds high-water mark $\eta = 0.90 \cdot B_{\text{cap}}$, backpressure drops non-critical metadata deltas while preserving the final `answer` and `done` events.

---

## 3. NASA Power Rules Compliant Go Implementation Plan

Below is the Go architecture for `pkg/httpx/breaker.go` and `pkg/httpx/limiter.go` adhering to NASA Power Rules:

```go
// Package httpx provides mathematical resilience middleware for the Go gateway.
//
// 1. BUSINESS PURPOSE:
//    Implements EWMA circuit breaker and token bucket rate limiting to protect
//    local gateway memory and GPU resources during upstream worker failures or bursts.
//
// 2. CRITICALITY LEVEL:
//    CRITICAL - Prevents server hangs, memory leaks, and goroutine depletion.
//
// 3. INTERCONNECTIONS & DEPENDENCIES:
//    - Upstream: Used as middleware in pkg/server/server.go.
//    - Downstream: Protects pkg/llm/ worker HTTP clients.
package httpx

import (
	"math"
	"sync"
	"time"
)

type CircuitState int

const (
	StateClosed CircuitState = iota
	StateOpen
	StateHalfOpen
)

// EWMABreaker implements a thread-safe EWMA-governed circuit breaker.
type EWMABreaker struct {
	mu           sync.Mutex
	state        CircuitState
	ewmaError    float64
	lastUpdate   time.Time
	tripTime     time.Time
	successCount int

	windowSeconds float64
	tripThreshold float64
	cooldown      time.Duration
}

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

// Allow checks if request is allowed under current circuit state.
func (b *EWMABreaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	if b.state == StateOpen {
		if now.Sub(b.tripTime) >= b.cooldown {
			b.state = StateHalfOpen
			b.successCount = 0
			return true
		}
		return false
	}
	return true
}

// RecordOutcome updates the EWMA error rate based on outcome (err != nil -> failure).
func (b *EWMABreaker) RecordOutcome(isError bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	dt := now.Sub(b.lastUpdate).Seconds()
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
			if b.successCount >= 5 {
				b.state = StateClosed
				b.ewmaError = 0.0
			}
		}
	}
}
```

---

## 4. Verification & Benchmarking Plan

1. **Failure Injection Benchmarks**:
   - Inject 500ms network stalls & 500 Internal Server Errors in `services/ingest` mock worker.
   - Verify EWMA Circuit Breaker transitions `Closed -> Open` within 5 failed requests, returning 503 in $<1\text{ms}$.
2. **Rate Limit Concurrency Load Tests**:
   - Fire 20 parallel HTTP requests per second from single session ID.
   - Verify exact enforcement of $C_{\text{max}} = 5$ tokens and HTTP 429 response rate.
3. **Semantic Cache Latency Benchmark**:
   - Query `"What is error code E-402?"` followed by `"Error E-402 resolution steps"`.
   - Measure cache hit response time ($\le 2.0\text{ms}$ vs $\approx 3500\text{ms}$ cold generation).

---

## 5. Summary & Action Plan

1. Update `Docs/plans/README.md` cataloging this specification.
2. Implement `pkg/httpx/breaker.go` (EWMA Circuit Breaker) and `pkg/httpx/limiter.go` (Token Bucket Rate Limiter).
3. Implement `pkg/cache/semantic_cache.go` for cosine similarity result caching.
4. Wire resilience middleware into `pkg/server/server.go`.

---

## 6. Adversarial Review & Reconciliation (2026-08-04)

An adversarial review checked each claim against the code, tests, and wiring. Findings and how they
were resolved (code changed to match the spec where implementable; spec corrected where it
overclaimed). Everything below builds + passes `go test -race ./...`, with new adversarial tests in
`pkg/httpx/resilience_brutal_test.go` and `pkg/llm/worker_test.go`.

| # | Finding | Resolution |
| :-- | :-- | :-- |
| 1 | **Circuit breaker was dead code** — `EWMABreaker` existed + tested but was wired nowhere. | **Fixed (wired).** `WorkerRuntime` now holds a `DefaultEWMABreaker`; `GenerateChat`/`StreamChat` fail fast with `ErrCircuitOpen` when open and record each call's availability. Test: `TestWorkerRuntimeBreakerShortCircuitsAFailingWorker`. |
| 2 | **Half-open admitted unlimited probes** (`Allow()` returned true for every request in HalfOpen) — a flood could hammer a half-recovered worker. | **Fixed.** Bounded to `closeSuccesses` (5) probes; excess fail fast until outcomes resolve. Test: `TestEWMABreakerHalfOpenAdmitsBoundedProbes`. |
| 3 | **EWMA burst-insensitivity** — `γ = 1−e^(−Δt/τ)` with event-driven Δt freezes the average when Δt→0. | **Mitigated in code** (a `Δt` floor of 0.5s for sub-10ms updates was already present). **Regime note:** trips fast on timeout-based failures (Δt≈seconds → γ≈1, ~1 error) — the real worker-down mode; needs more samples for rapid connection-refusals. The doc's "Closed→Open within 5 failures" holds only in the former regime. |
| 4 | **Limiter not per-session** — keyed on `X-Session-ID` (never sent) → `RemoteAddr` (one shared bucket on loopback). | **Fixed.** Keys on the `patronus_local_session` cookie, `RemoteAddr` fallback. Tests: `TestMiddlewareCookieScopesBucketsPerUser`, `TestTokenBucketPerSessionIsolation`. |
| 5 | **`Retry-After: "2ns"`** — `time.Duration(retryAfter).String()` treated the int as nanoseconds → invalid header. | **Fixed.** `strconv.Itoa(retryAfter)` (integer seconds, RFC 7231). Regression-guarded in `TestMiddlewareOnlyLimitsChatAndEmitsIntegerRetryAfter`. |
| 6 | **Unbounded bucket map** — no eviction, contradicting the "memory-safe / prevents leaks" claim. | **Fixed.** Bounded at `maxBuckets` (4096) with oldest-idle eviction. Test: `TestTokenBucketMapStaysBounded`. |
| 7 | **Limiter throttled every route** (incl. `/healthz`, `/api/entity`) — would 429 health checks and rapid disclosure clicks. | **Fixed.** Scoped to the expensive generation route `/api/chat` only. Test asserts `/healthz` is never limited. |
| 8 | **Component 3 "High-Precision Cosine Vector Semantic Cache" is neither cosine nor vectors** — the code (`pkg/cache/semantic_cache.go`) is **Jaccard token overlap**, and it's **not wired**. | **Spec corrected + deferred.** No embedding/cosine is involved; the "<2ms cosine over d=1024" and cross-user framing are withdrawn. The real per-user **semantic (cosine ≥ 0.80) answer cache is specified in [server-side-session-persistence §4](server-side-session-persistence.md)** — this component is superseded by it and left unwired. The cross-user design also contradicted the user's per-user-only requirement. |
| 9 | **Component 4 Ring-Buffered SSE not implemented** (a buffered channel ≠ a ring buffer with high-water-mark shedding). | **Deferred.** Not built; the existing streamer writes directly with per-response flushing. Marked aspirational. |
| 10 | Status was self-declared **"Approved."** | **Corrected** to Proposed (partially implemented). |

**Net:** Components 1–2 (breaker, limiter) are now live and correct; Component 3 is superseded by the
session-cache spec (unwired); Component 4 is deferred. The rate limiter is retained but note it is
light protection for the current single-user deployment (the adaptive-admission discussion applies —
the full value arrives with the multi-user server, ADR-0003).

package rag

import (
	"context"
	"sync"
	"time"
)

// BUSINESS PURPOSE: attribute an answer's wall time to the stage that spent it. Before this the gateway
// reported two buckets — retrieval and generation — with retrieval lumping query embedding, BM25, vector
// search, reranking and context assembly into one number. When spike_34 added figure anchoring (~0.28s on
// a short answer, and linear in the number of blocks thereafter
// per answer) it disappeared into that lump, so a feature's cost became invisible the moment it shipped.
//
// CRITICALITY: LOW. Timing never changes an answer; it only explains one. Every helper here is a no-op
// when no collector is installed, so a caller that forgets to start one degrades to today's behaviour
// rather than panicking.
//
// WHY A CONTEXT ACCUMULATOR: RetrieveContext returns through three separate exits and its sub-stages sit
// at different depths. Threading an extra return value through every path would touch far more code than
// the measurement is worth, and would be easy to get wrong on the rarely-taken exits — which are exactly
// the slow ones worth measuring. ctx is already passed everywhere.
//
// DEPENDENCIES: stdlib only. pkg/gorag reads the result off AnswerResult and emits it via pkg/obs.

// Stage names. Constants rather than literals so a typo cannot silently create a stage nobody reads.
const (
	StageEmbed        = "embed"         // query -> vector
	StageRerank       = "rerank"        // hierarchical rerank of the candidate pool
	StageFigureAnchor = "figure_anchor" // block<->caption embedding match (spike_34)
	StageCondense     = "condense"      // follow-up rewritten into a standalone query
	StageReflex       = "reflex"        // subconscious reflex pass
)

// stageCollector accumulates per-stage durations for one answer. Safe for concurrent use because a
// streaming answer can time stages from more than one goroutine.
type stageCollector struct {
	mu sync.Mutex
	d  map[string]time.Duration
}

type stageKey struct{}

// WithStages returns a context that accumulates stage timings, and the collector to read them from.
func WithStages(ctx context.Context) (context.Context, *stageCollector) {
	c := &stageCollector{d: make(map[string]time.Duration, 6)}
	return context.WithValue(ctx, stageKey{}, c), c
}

// RecordStage adds elapsed time to a named stage. A stage may be recorded more than once — reranking runs
// per path on the multi-path procedural route — and the durations SUM, which is the honest total cost of
// that stage for the answer even though it is not contiguous wall time.
//
// No-op when the context carries no collector, so callers never need to check.
func RecordStage(ctx context.Context, name string, since time.Time) {
	c, ok := ctx.Value(stageKey{}).(*stageCollector)
	if !ok || c == nil {
		return
	}
	c.mu.Lock()
	c.d[name] += time.Since(since)
	c.mu.Unlock()
}

// Milliseconds returns a snapshot of the collected stages, rounded down to whole milliseconds to match
// every other timing the gateway emits.
func (c *stageCollector) Milliseconds() map[string]int64 {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.d) == 0 {
		return nil
	}
	out := make(map[string]int64, len(c.d))
	for name, d := range c.d {
		out[name] = d.Milliseconds()
	}
	return out
}

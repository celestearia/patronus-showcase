// Package cache provides in-memory semantic response caching for the Patronus gateway.
//
//  1. BUSINESS PURPOSE:
//     Caches model answers and citations by token overlap within a param bucket, returning sub-millisecond
//     responses for semantically identical FSE queries without invoking model generation (~2.3s + GPU).
//
//  2. CRITICALITY LEVEL:
//     HIGH - Reduces latency from ~2500ms to <2ms and saves GPU VRAM for repeat queries.
//
// 3. INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: the chat handler (pkg/api/chat.go) checks/stores here around the runtime call.
//   - Governed by the user's cache settings: size cap (MB), retention (TTL), on/off, and manual purge.
package cache

import (
	"strings"
	"sync"
	"time"

	"patronus/pkg/llm"
)

type cacheEntry struct {
	bucket    string // EXACT-match param signature (model|scope|deep|think|type) — never matched fuzzily
	query     string
	tokens    map[string]struct{}
	answer    llm.Answer
	createdAt time.Time
	bytes     int
}

// SemanticCache caches answers by token overlap (Jaccard) WITHIN an exact-match param bucket, so a similar
// wording hits but a different model/scope/params never does. Bounded by BOTH an entry count and a byte budget;
// entries expire after ttl (ttl <= 0 means never expire).
type SemanticCache struct {
	mu         sync.RWMutex
	entries    []cacheEntry
	maxSize    int // max entries (<=0: unbounded by count)
	maxBytes   int // max total answer bytes (<=0: unbounded by bytes)
	curBytes   int
	threshold  float64
	ttl        time.Duration
	lastPurged time.Time
}

// NewSemanticCache creates a cache. threshold ~0.90 = near-identical wording; maxBytes 0 = no byte cap.
func NewSemanticCache(maxSize, maxBytes int, threshold float64, ttl time.Duration) *SemanticCache {
	return &SemanticCache{
		entries:    make([]cacheEntry, 0, 16),
		maxSize:    maxSize,
		maxBytes:   maxBytes,
		threshold:  threshold,
		ttl:        ttl,
		lastPurged: time.Now(),
	}
}

// DefaultSemanticCache creates a standard production cache (2000 entries, 64MB, 0.90 similarity, 30m TTL).
func DefaultSemanticCache() *SemanticCache {
	return NewSemanticCache(2000, 64*1024*1024, 0.90, 30*time.Minute)
}

func tokenize(text string) map[string]struct{} {
	cleaned := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return ' '
	}, text)

	words := strings.Fields(strings.ToLower(cleaned))
	tokens := make(map[string]struct{}, len(words))
	for _, w := range words {
		if len(w) > 2 {
			tokens[w] = struct{}{}
		}
	}
	return tokens
}

func jaccardSimilarity(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0.0
	}
	intersection := 0
	for k := range a {
		if _, ok := b[k]; ok {
			intersection++
		}
	}
	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0.0
	}
	return float64(intersection) / float64(union)
}

// answerBytes estimates an answer's memory footprint (block/citation text) for the byte budget.
func answerBytes(a llm.Answer) int {
	n := len(a.Confidence)
	for _, b := range a.Blocks {
		n += len(b.Text) + len(b.Title) + len(b.Type)
	}
	for _, c := range a.Citations {
		n += len(c.ID) + len(c.Label)
	}
	return n
}

// expired reports whether an entry is past the TTL. A ttl <= 0 means "never expire".
func (c *SemanticCache) expired(e cacheEntry, now time.Time) bool {
	return c.ttl > 0 && now.Sub(e.createdAt) > c.ttl
}

// Get returns a cached answer for a query in the given param bucket, if a live (non-expired) entry's wording is
// similar enough. Newest-first so the freshest match wins.
func (c *SemanticCache) Get(bucket, query string) (llm.Answer, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if query == "" || len(c.entries) == 0 {
		return llm.Answer{}, false
	}
	queryTokens := tokenize(query)
	now := time.Now()
	for i := len(c.entries) - 1; i >= 0; i-- {
		e := c.entries[i]
		if e.bucket != bucket || c.expired(e, now) {
			continue
		}
		if jaccardSimilarity(queryTokens, e.tokens) >= c.threshold {
			return e.answer, true
		}
	}
	return llm.Answer{}, false
}

// Put stores an answer under (bucket, query), evicting the oldest entries until BOTH the entry-count and byte
// budgets hold. A grounded, non-empty answer only — the caller decides what is cacheable.
func (c *SemanticCache) Put(bucket, query string, answer llm.Answer) {
	if query == "" || len(answer.Blocks) == 0 {
		return
	}
	size := len(bucket) + len(query) + answerBytes(answer)
	c.mu.Lock()
	defer c.mu.Unlock()

	// Drop any expired entries first (lazy GC), then evict oldest to fit the new one within both budgets.
	c.evictExpired(time.Now())
	for len(c.entries) > 0 && ((c.maxSize > 0 && len(c.entries) >= c.maxSize) || (c.maxBytes > 0 && c.curBytes+size > c.maxBytes)) {
		c.curBytes -= c.entries[0].bytes
		c.entries = c.entries[1:]
	}
	// A single answer larger than the whole byte budget is not cacheable (would evict everything and still not fit).
	if c.maxBytes > 0 && size > c.maxBytes {
		return
	}
	c.entries = append(c.entries, cacheEntry{
		bucket: bucket, query: query, tokens: tokenize(query), answer: answer, createdAt: time.Now(), bytes: size,
	})
	c.curBytes += size
}

// evictExpired drops expired entries (caller holds the lock).
func (c *SemanticCache) evictExpired(now time.Time) {
	kept := c.entries[:0]
	for _, e := range c.entries {
		if c.expired(e, now) {
			c.curBytes -= e.bytes
			continue
		}
		kept = append(kept, e)
	}
	c.entries = kept
}

// Purge empties the cache and records the purge time (surfaced as last_purged_at).
func (c *SemanticCache) Purge() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = c.entries[:0]
	c.curBytes = 0
	c.lastPurged = time.Now()
	return c.lastPurged
}

// Configure updates the caps + TTL from the user's settings, evicting anything now over budget/expired.
func (c *SemanticCache) Configure(maxSize, maxBytes int, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxSize, c.maxBytes, c.ttl = maxSize, maxBytes, ttl
	c.evictExpired(time.Now())
	for len(c.entries) > 0 && ((c.maxSize > 0 && len(c.entries) > c.maxSize) || (c.maxBytes > 0 && c.curBytes > c.maxBytes)) {
		c.curBytes -= c.entries[0].bytes
		c.entries = c.entries[1:]
	}
}

// Len returns the current entry count.
func (c *SemanticCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// LastPurged returns the last purge/creation time (for last_purged_at display).
func (c *SemanticCache) LastPurged() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastPurged
}

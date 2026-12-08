// Package obsd is the observability daemon: it receives events from the gateway, holds recent history in
// memory for the console, and writes the file that safeguards it.
//
// BUSINESS PURPOSE: keep the gateway's telemetry OUT of the gateway. Events arrive over a Unix socket,
// are held in a ring for the console to read instantly, and are appended to a file so a crash does not
// erase the evidence. Because this is a separate process, the history survives a gateway restart — which
// is precisely when an operator most wants it and precisely when the old design lost everything.
//
// CRITICALITY: MEDIUM. Nothing here can break an answer; everything here is what explains one.
//
// DEPENDENCIES: pkg/obs for the Event contract and the frame codec.
package obsd

import (
	"strings"
	"sync"
	"time"

	"patronus/pkg/obs"
)

// Store holds recent events in memory and serves queries against them.
//
// A RING, NOT A PARSER. The console's history comes from here, already structured — no file is read and
// no format is decoded to answer a query. The file exists so the ring can be rebuilt after a restart, not
// so it can be queried.
type Store struct {
	mu   sync.RWMutex
	ring []obs.Event
	head int // next write position
	full bool
	// received counts everything accepted since boot, so "the ring holds 5000" and "12000 happened" are
	// distinguishable — a console that cannot tell those apart implies it is showing everything.
	received int64
}

// NewStore creates a ring of the given capacity.
func NewStore(capacity int) *Store {
	if capacity <= 0 {
		capacity = 5000
	}
	return &Store{ring: make([]obs.Event, capacity)}
}

// Add records one event, overwriting the oldest when full.
func (s *Store) Add(event obs.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ring[s.head] = event
	s.head = (s.head + 1) % len(s.ring)
	if s.head == 0 {
		s.full = true
	}
	s.received++
}

// Query is a console request.
type Query struct {
	Level     string
	Event     string
	RequestID string
	Since     time.Time
	Limit     int
}

// Result is what a query returned, plus the context needed to interpret it honestly.
type Result struct {
	Events []obs.Event `json:"events"`
	// Matched is how many events satisfied the filter, which may exceed len(Events).
	Matched int `json:"matched"`
	// Held is how many events the ring currently holds.
	Held int `json:"held"`
	// Received is how many have been accepted since boot. Held < Received means the ring has wrapped and
	// older history now lives only in the file.
	Received int64 `json:"received"`
}

// Select returns matching events, NEWEST FIRST.
func (s *Store) Select(q Query) Result {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]obs.Event, 0, q.Limit)
	matched := 0
	for i := 0; i < s.heldLocked(); i++ {
		// Walk backwards from the most recent write.
		idx := (s.head - 1 - i + len(s.ring)*2) % len(s.ring)
		event := s.ring[idx]
		if !q.matches(event) {
			continue
		}
		matched++
		if len(out) < q.Limit {
			out = append(out, event)
		}
	}
	return Result{Events: out, Matched: matched, Held: s.heldLocked(), Received: s.received}
}

func (s *Store) heldLocked() int {
	if s.full {
		return len(s.ring)
	}
	return s.head
}

// Stats reports ring occupancy without copying any events.
func (s *Store) Stats() (held int, received int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.heldLocked(), s.received
}

func (q Query) matches(e obs.Event) bool {
	if q.Event != "" && e.Event != q.Event {
		return false
	}
	if q.RequestID != "" && e.Attrs["request_id"] != q.RequestID {
		return false
	}
	if !q.Since.IsZero() && e.Time.Before(q.Since) {
		return false
	}
	if q.Level != "" && severity(e.Level) < severity(q.Level) {
		return false
	}
	return true
}

func severity(level string) int {
	switch strings.ToUpper(level) {
	case "DEBUG":
		return 0
	case "WARN", "WARNING":
		return 2
	case "ERROR":
		return 3
	default:
		return 1
	}
}

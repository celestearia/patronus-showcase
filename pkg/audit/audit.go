// Package audit records who/what/when for privileged/mutating gateway actions.
//
// BUSINESS PURPOSE: a local audit trail for mutations (trust-boundary.md §8). It exists before most Admin
// routes do, so scrape/ingest/delete/config handlers adopt it the moment they land rather than bolting
// logging on afterwards.
//
// CRITICALITY: MEDIUM today (session creation, settings, admin elevation), HIGH as Admin mutations grow.
//
// SECURITY — WHY Detail IS GONE. This type used to carry a free-form `Detail string` with a doc comment
// asking callers to keep it PII-free. They did not, and could not reliably: the cleaner passed a
// SALESFORCE CASE ID and document FILENAMES through it, sanitised only by SanitizeFilename, which
// replaces non-alphanumerics to prevent path traversal and does nothing whatsoever about disclosure —
// "00071234" passes through a filename sanitiser completely intact. The contract said PII-free and the
// code wrote customer identifiers.
//
// A string field with a rule in its comment is a request. The typed fields below are a constraint: every
// one is a count, an opaque id, or a closed-vocabulary token, and the one field that accepts something
// unsafe (Subject) is HASHED BY THE SINK so a caller cannot forget.
//
// DEPENDENCIES: pkg/obs for the guarded, PII-safe sink.
package audit

import (
	"context"
	"log/slog"
	"sync"

	"patronus/pkg/obs"
)

// Event is one audit record: who (Actor), what (Action + Outcome), when (stamped by the sink), and typed
// context. Every field is optional except Action and Outcome.
type Event struct {
	Action    string // e.g. "chat.session.create" — a closed vocabulary from the code
	Actor     string // opaque local session id — never a name or an email
	Outcome   string // "ok" | "denied" | "error"
	RequestID string // joins this event to its access-log line

	// Reason is WHY, as a short token from a closed set: "bad_passcode", "sqlite_unavailable",
	// "invalid_input". Never a message, never an error string.
	Reason string
	// Perm is the permission that was checked, for an authz denial.
	Perm string
	// Route is the matched route PATTERN, never a raw URL path. A denied request's path is chosen by
	// whoever sent it, which is precisely the wrong thing to write to disk.
	Route string
	// Session is the session the action acted ON, when that differs from Actor.
	Session string
	// Role is a message role ("user" / "assistant") or a role name.
	Role string
	// Count is a magnitude — how many threads a bulk action touched.
	Count int
	// Subject names a corpus artefact the action touched: a case id, a document filename. It is HASHED BY
	// THE SINK, never emitted raw, so "the same case was read twice" stays visible while which case does
	// not. Callers pass the raw value; forgetting to sanitise is not something a caller can do.
	Subject string
}

// Sink receives audit events. Implementations must be safe for concurrent use.
type Sink interface {
	Record(Event)
}

// LogSink writes events through pkg/obs, so the audit trail lands in the same guarded, rotated stream as
// everything else and inherits the same allowlist.
type LogSink struct{}

// Record emits one audit entry. Empty fields are omitted rather than emitted blank: an absent Reason and
// a Reason of "" would otherwise look identical in the log.
func (LogSink) Record(event Event) {
	attrs := []slog.Attr{
		obs.Enum("action", event.Action),
		obs.Enum("outcome", event.Outcome),
	}
	// Ordered explicitly, not by map iteration: the same event must render its attributes in the same
	// sequence every time, or a log file stops being greppable and diffable.
	for _, field := range []struct {
		key   string
		value string
		id    bool // ids are shape-checked as ids, not as closed-vocabulary tokens
	}{
		{"actor", event.Actor, true},
		{"request_id", event.RequestID, true},
		{"session_id", event.Session, true},
		{"reason", event.Reason, false},
		{"perm", event.Perm, false},
		{"route", event.Route, false},
		{"role", event.Role, false},
	} {
		if field.value == "" {
			continue
		}
		if field.id {
			attrs = append(attrs, obs.ID(field.key, field.value))
			continue
		}
		attrs = append(attrs, obs.Enum(field.key, field.value))
	}
	if event.Count > 0 {
		attrs = append(attrs, obs.Count("count", event.Count))
	}
	if event.Subject != "" {
		// Hashed here, at the boundary, rather than trusted to the caller — see the package comment.
		attrs = append(attrs, obs.Path(event.Subject))
	}
	obs.Info(context.Background(), "audit", attrs...)
}

var (
	sinkMu      sync.RWMutex
	defaultSink Sink = LogSink{}
)

// SetSink installs the process-wide audit sink (nil is ignored so the trail is never silently lost).
func SetSink(sink Sink) {
	if sink == nil {
		return
	}
	sinkMu.Lock()
	defaultSink = sink
	sinkMu.Unlock()
}

// Record sends an event to the installed sink. Safe to call from any handler.
func Record(event Event) {
	sinkMu.RLock()
	sink := defaultSink
	sinkMu.RUnlock()
	sink.Record(event)
}

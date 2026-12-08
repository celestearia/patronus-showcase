package gorag

import (
	"context"
	"log/slog"
	"strconv"

	"patronus/pkg/obs"
)

// BUSINESS PURPOSE: report which retrieval tiers are actually live. Almost every subsystem in this
// runtime is OPTIONAL and nil-able — the reranker, the email tier, the clarify classifier, the injection
// ward, the reflex engine — and a nil one changes answers without announcing itself. "The reranker is
// off" and "the reranker is slow" produce very different answers and, until now, identical silence.
//
// CRITICALITY: MEDIUM. Read-only introspection, but it is what an operator checks first when answers go
// strange, and it is served only to an authenticated admin (see pkg/api/observability.go).
//
// DEPENDENCIES: none beyond the runtime's own fields.

// Subsystem is one component's availability.
type Subsystem struct {
	Name string `json:"name"`
	// Status is "active" (wired and usable), "disabled" (deliberately not configured — the zero value of
	// an opt-in feature), or "unavailable" (should be present and is not).
	Status string `json:"status"`
	// Detail is a short, non-identifying note: a count, or why it is off. Never corpus content.
	Detail string `json:"detail,omitempty"`
}

const (
	statusActive      = "active"
	statusDisabled    = "disabled"
	statusUnavailable = "unavailable"
)

// Health reports each subsystem plus the corpus sizes.
//
// The distinction between "disabled" and "unavailable" is the whole point. The email tier being absent is
// normal (it is an opt-in escalation corpus); the primary store being absent means chat is broken. A flat
// boolean would flatten those into one alarming or one reassuring answer, and both would be wrong half
// the time.
func (r *Runtime) Health() []Subsystem {
	if r == nil {
		return []Subsystem{{Name: "runtime", Status: statusUnavailable, Detail: "no Go RAG runtime; chat is served by the Python worker"}}
	}
	out := []Subsystem{
		{Name: "corpus", Status: presence(r.store != nil), Detail: chunkCount(r)},
		{Name: "bm25", Status: presence(r.bm25 != nil)},
		{Name: "embedder", Status: presence(r.emb != nil)},
		{Name: "generator", Status: presence(r.gen != nil), Detail: r.genModel},
	}
	// Optional tiers: absent is a configuration choice, not a fault.
	for _, opt := range []struct {
		name    string
		present bool
		detail  string
	}{
		{"reranker", r.rerank != nil, "hierarchical rerank (spike 16)"},
		{"email_tier", r.emailStore != nil, emailChunks(r)},
		{"condense", r.condense != nil, "follow-up query rewriting"},
		{"clarify_classifier", r.classify != nil, "general-vs-specific router (spike 21)"},
		{"jailbreak_classifier", r.jailbreak != nil, "opt-in regex + LLM pre-screen (PATRONUS_JAILBREAK_MODEL)"},
		{"reflex", r.reflex != nil, "subconscious reflex engine (spike 26)"},
	} {
		status := statusDisabled
		if opt.present {
			status = statusActive
		}
		out = append(out, Subsystem{Name: opt.name, Status: status, Detail: opt.detail})
	}
	return append(out, r.threatScreen())
}

// threatScreen reports whether ANYTHING screens a prompt for injection before generation, and by what.
//
// WHY THIS IS DERIVED RATHER THAN ANOTHER COMPONENT LINE: two different subsystems can provide the screen,
// so the per-component view answers "is this mechanism wired" when the operator is asking "am I warded".
// Those gave opposite readings in practice — a console showing `injection_ward: disabled` next to
// `reflex: active` looks like the ward is off, when the reflex IS the ward (its nociception pass returns a
// warded refusal before retrieval). The same reasoning the rest of Health() already applies to the email
// tier: a flat per-component answer would be wrong half the time.
//
// The state that actually deserves alarm is the one neither line shows today: reflex off AND the classifier
// unset, which leaves nothing but the answer model's own [[PROTEGO]] self-ward — reachable purely by
// configuration, and currently indistinguishable from a fully screened deployment.
func (r *Runtime) threatScreen() Subsystem {
	switch {
	case r.reflex != nil:
		return Subsystem{Name: "threat_screen", Status: statusActive, Detail: "reflex nociception (pre-retrieval)"}
	case r.jailbreak != nil:
		return Subsystem{Name: "threat_screen", Status: statusActive, Detail: "regex + jailbreak classifier"}
	default:
		return Subsystem{Name: "threat_screen", Status: statusUnavailable,
			Detail: "NO pre-generation screen: the reflex is off and no jailbreak model is set, " +
				"so only the answer model's own self-ward remains"}
	}
}

// presence maps a REQUIRED component's nil-ness. Required components are "unavailable" when missing,
// never "disabled" — nothing about the primary corpus is optional.
func presence(active bool) string {
	if active {
		return statusActive
	}
	return statusUnavailable
}

func chunkCount(r *Runtime) string {
	if r.store == nil {
		return ""
	}
	return countDetail(len(r.store.Rows))
}

func emailChunks(r *Runtime) string {
	if r.emailStore == nil {
		return "no emails snapshot (escalation tier off)"
	}
	return countDetail(len(r.emailStore.Rows))
}

// countDetail renders a chunk count. A count is a magnitude, not an identifier — it says how much corpus
// is loaded without naming any of it.
func countDetail(n int) string {
	switch {
	case n == 0:
		return "0 chunks"
	case n == 1:
		return "1 chunk"
	default:
		return strconv.Itoa(n) + " chunks"
	}
}

// EmitSubsystems publishes each subsystem's state as an event.
//
// WHY AS EVENTS. Subsystem health was previously served from a gateway endpoint the console called
// directly. Moving observability to its own process removed that endpoint, and rather than give the
// daemon a way to reach back into the gateway, the gateway announces its own state down the channel it
// already uses. One pipe, one direction, and the console's view of "what is live" is assembled from the
// same stream as everything else.
//
// Called at boot. A subsystem here is wired or not for the process's lifetime, so there is nothing to
// poll — a change means a restart, and a restart re-announces.
func (r *Runtime) EmitSubsystems(ctx context.Context) {
	for _, sub := range r.Health() {
		attrs := []slog.Attr{
			obs.Enum("component", sub.Name),
			obs.Enum("state", sub.Status),
		}
		// The detail is prose ("6256 chunks", "hierarchical rerank (spike 16)") and the guard would
		// rightly reject it. The COUNT inside it is the part worth keeping structured.
		if n := leadingCount(sub.Detail); n >= 0 {
			attrs = append(attrs, obs.Count("count", n))
		}
		obs.Info(ctx, "subsystem.state", attrs...)
	}
}

// leadingCount extracts a leading integer from a detail string ("6256 chunks" -> 6256), or -1.
func leadingCount(detail string) int {
	end := 0
	for end < len(detail) && detail[end] >= '0' && detail[end] <= '9' {
		end++
	}
	if end == 0 {
		return -1
	}
	n, err := strconv.Atoi(detail[:end])
	if err != nil {
		return -1
	}
	return n
}

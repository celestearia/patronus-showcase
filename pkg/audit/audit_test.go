// Package audit_test contains unit tests for the audit package.
//
// Business purpose: Verify audit sink installation, concurrency safety, and event recording.
// Criticality: HIGH - security audit logging trail.
// Interconnections: Tests SetSink and Record functions under concurrent execution.
package audit_test

import (
	"bytes"
	"strings"

	"patronus/pkg/obs"
	"sync"
	"testing"

	"patronus/pkg/audit"
)

type memorySink struct {
	mu     sync.Mutex
	events []audit.Event
}

func (m *memorySink) Record(e audit.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
}

func (m *memorySink) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.events)
}

func TestAudit_RecordAndSetSink(t *testing.T) {
	sink := &memorySink{}
	audit.SetSink(sink)
	defer audit.SetSink(audit.LogSink{})

	event := audit.Event{
		Action:    "chat.session.create",
		Actor:     "lus_test123",
		Outcome:   "ok",
		RequestID: "req_999",
		Reason:    "test_event",
	}

	audit.Record(event)

	if sink.count() != 1 {
		t.Fatalf("expected 1 event recorded, got %d", sink.count())
	}
}

func TestAudit_SetNilSink(t *testing.T) {
	sink := &memorySink{}
	audit.SetSink(sink)
	defer audit.SetSink(audit.LogSink{})

	// nil sink should be ignored
	audit.SetSink(nil)

	audit.Record(audit.Event{Action: "test.action"})
	if sink.count() != 1 {
		t.Errorf("expected 1 event after nil sink call, got %d", sink.count())
	}
}

func TestAudit_ConcurrentRecord(t *testing.T) {
	sink := &memorySink{}
	audit.SetSink(sink)
	defer audit.SetSink(audit.LogSink{})

	const numGoroutines = 50
	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	for i := 0; i < numGoroutines; i++ {
		go func(id int) {
			defer wg.Done()
			audit.Record(audit.Event{
				Action:  "concurrent.test",
				Actor:   "lus_concurrent",
				Outcome: "ok",
			})
		}(i)
	}

	wg.Wait()

	if sink.count() != numGoroutines {
		t.Errorf("expected %d events, got %d", numGoroutines, sink.count())
	}
}

// REGRESSION — a live leak in the audit trail itself.
//
// Event.Detail was a free-form string whose doc comment asked callers to keep it PII-free. The cleaner
// filled it with cleaner.SanitizeFilename(req.CaseID) and with document filenames. That sanitiser
// replaces non-alphanumerics to stop path traversal; it does nothing about disclosure, so an 8-digit
// Salesforce case number passed through it completely unchanged. The audit trail wrote customer
// identifiers while claiming not to.
//
// Subject now accepts the raw value and the SINK hashes it, so forgetting is not a thing a caller can do.
func TestSubjectIsHashedBySinkNotTrustedToTheCaller(t *testing.T) {
	var buf bytes.Buffer
	obs.SetOutput(&buf)

	audit.LogSink{}.Record(audit.Event{
		Action:  "admin.cleaner.salesforce.case_read",
		Actor:   "lus_abc123",
		Outcome: "ok",
		Subject: "00071234", // a raw case id, exactly as the handler has it
	})

	out := buf.String()
	if strings.Contains(out, "00071234") {
		t.Errorf("LEAK: the case id reached the audit log: %s", out)
	}
	if !strings.Contains(out, "path=#") {
		t.Errorf("the subject digest is missing — correlation is lost entirely: %s", out)
	}
	// Correlatable: the same subject must hash the same way, or "this case was read twice" is unanswerable.
	var second bytes.Buffer
	obs.SetOutput(&second)
	audit.LogSink{}.Record(audit.Event{Action: "a", Outcome: "ok", Subject: "00071234"})
	if digest(out) != digest(second.String()) {
		t.Error("the same subject hashed differently across events")
	}
	var other bytes.Buffer
	obs.SetOutput(&other)
	audit.LogSink{}.Record(audit.Event{Action: "a", Outcome: "ok", Subject: "00009999"})
	if digest(out) == digest(other.String()) {
		t.Error("different subjects collided")
	}
}

func digest(line string) string {
	i := strings.Index(line, "path=")
	if i < 0 {
		return ""
	}
	rest := line[i+5:]
	if j := strings.IndexAny(rest, " \n"); j >= 0 {
		return rest[:j]
	}
	return rest
}

// A filename carries the identifier in its BASENAME, which is what the digest must cover.
func TestSubjectHandlesAFullPathWithoutLeakingTheBasename(t *testing.T) {
	var buf bytes.Buffer
	obs.SetOutput(&buf)
	audit.LogSink{}.Record(audit.Event{
		Action: "admin.cleaner.parse", Outcome: "ok",
		Subject: "/Users/x/Mika/Cases/case_00071234_AcmeBio.mhtml",
	})
	out := buf.String()
	for _, forbidden := range []string{"00071234", "AcmeBio", "Mika", "Cases"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("LEAK: %q reached the audit log: %s", forbidden, out)
		}
	}
	// The extension survives: "the .mhtml write failed" is the diagnostic, and it identifies nobody.
	if !strings.Contains(out, ".mhtml") {
		t.Errorf("the extension was lost, taking the diagnostic with it: %s", out)
	}
}

// Every typed field must survive the sink, or replacing Detail traded a leak for a blind spot.
func TestTypedFieldsAreEmitted(t *testing.T) {
	var buf bytes.Buffer
	obs.SetOutput(&buf)
	audit.LogSink{}.Record(audit.Event{
		Action: "authz.denied", Actor: "lus_abc", Outcome: "denied", RequestID: "req_123",
		Reason: "bad_passcode", Perm: "admin.access", Route: "/api/v1/admin/roles",
		Session: "sess_xyz", Role: "assistant", Count: 7,
	})
	out := buf.String()
	for _, want := range []string{
		"action=authz.denied", "outcome=denied", "actor=lus_abc", "request_id=req_123",
		"session_id=sess_xyz", "reason=bad_passcode", "perm=admin.access",
		"route=/api/v1/admin/roles", "role=assistant", "count=7",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in: %s", want, out)
		}
	}
}

// An absent field and an empty one must look different, or "no reason given" reads as a reason of "".
func TestEmptyFieldsAreOmittedEntirely(t *testing.T) {
	var buf bytes.Buffer
	obs.SetOutput(&buf)
	audit.LogSink{}.Record(audit.Event{Action: "chat.session.create", Outcome: "ok"})
	out := buf.String()
	for _, absent := range []string{"reason=", "perm=", "route=", "role=", "session_id=", "path=", "count="} {
		if strings.Contains(out, absent) {
			t.Errorf("empty field %q was emitted: %s", absent, out)
		}
	}
	if !strings.Contains(out, "action=chat.session.create") {
		t.Errorf("the event itself vanished: %s", out)
	}
}

// Attribute order must be stable, or a log file stops being greppable and diffable.
func TestAttributeOrderIsDeterministic(t *testing.T) {
	event := audit.Event{
		Action: "a", Outcome: "ok", Actor: "lus_1", RequestID: "req_1",
		Reason: "r", Perm: "p", Route: "/x", Session: "sess_1", Role: "user",
	}
	var first bytes.Buffer
	obs.SetOutput(&first)
	audit.LogSink{}.Record(event)
	for i := 0; i < 20; i++ {
		var again bytes.Buffer
		obs.SetOutput(&again)
		audit.LogSink{}.Record(event)
		if strip(again.String()) != strip(first.String()) {
			t.Fatalf("attribute order varies between calls:\n  %s\n  %s", first.String(), again.String())
		}
	}
}

// Drop the leading timestamp, which legitimately differs between calls.
func strip(line string) string {
	if i := strings.Index(line, "level="); i >= 0 {
		return line[i:]
	}
	return line
}

package retrieval

import (
	"strings"
	"testing"

	"patronus/pkg/rag"
)

// Each intent maps to the right scope + grounding policy, and Deep Search only ever WIDENS scope.
func TestModeForIntent(t *testing.T) {
	cases := []struct {
		intent PromptIntent
		deep   bool
		scope  string
		floor  float64
		bypass bool
	}{
		{IntentProcedural, false, "", 0.4, false},
		{IntentDocumentQA, false, "", 0.3, false},
		{IntentCaseQuery, false, "", 0.4, false},
		{IntentProseGeneration, false, "", 0, true},
		// Email drafting: grounded envelope but grounding-gate bypassed (boilerplate would false-refuse).
		{IntentEmailDraft, false, "", 0, true},
		// Deep Search widens any scope to the whole corpus...
		{IntentDocumentQA, true, "", 0.3, false},
		{IntentCaseQuery, true, "", 0.4, false},
		// ...but never re-grounds prose/email: bypass survives Deep Search.
		{IntentProseGeneration, true, "", 0, true},
		{IntentEmailDraft, true, "", 0, true},
	}
	for _, c := range cases {
		m := ModeForIntent(c.intent, c.deep)
		if m.Scope != c.scope || m.GroundingFloor != c.floor || m.BypassGrounding != c.bypass {
			t.Errorf("ModeForIntent(%q, deep=%v) = %+v; want scope=%q floor=%v bypass=%v",
				c.intent, c.deep, m, c.scope, c.floor, c.bypass)
		}
	}
	// An email draft is not clarifiable (a draft targets a specific subject; no "which instrument?").
	if ModeForIntent(IntentEmailDraft, false).Clarifiable {
		t.Error("email draft should not be clarifiable")
	}
	// PromptStyle selects the email envelope in systemForStyle.
	if got := ModeForIntent(IntentEmailDraft, false).PromptStyle; got != "email_draft" {
		t.Errorf("email draft PromptStyle = %q; want email_draft", got)
	}
}

// End-to-end: a document question reaches documents; a draft request bypasses grounding.
func TestModeForQuery(t *testing.T) {
	if m := ModeForQuery("what is the retention policy in the Level II manual", false); m.Scope != "" {
		t.Errorf("document question should be whole-corpus (cross-source), got %q", m.Scope)
	}
	if m := ModeForQuery("write me an email to the customer in my voice", false); !m.BypassGrounding {
		t.Errorf("prose request should bypass grounding, got %+v", m)
	}
	if m := ModeForQuery("how do I reset the clock", false); m.Scope != "" || m.BypassGrounding {
		t.Errorf("procedural should be whole-corpus, grounded, got %+v", m)
	}
}

// The procedural mode carries a multi-path ContextFn that clusters hits by surface — but only frames paths
// when there are >=2 distinct surfaces; a single-surface result stays the flat base context.
func TestProceduralMultiPathContext(t *testing.T) {
	m := ModeForIntent(IntentProcedural, false)
	if m.ContextFn == nil {
		t.Fatal("procedural mode must carry a multi-path ContextFn")
	}
	// two surfaces -> multi-path framing (PRIMARY + ALTERNATIVE)
	multi := []rag.Hit{
		{ID: "a", Title: "Touchscreen reset", Surface: "instrument_ui_standard", Text: "tap reset", RRFScore: 1.0},
		{ID: "b", Title: "Hardware power-cycle", Surface: "hardware_physical", Text: "flip the breaker", RRFScore: 0.9},
	}
	out := m.ContextFn("how do I reset it", multi, "BASE")
	if !strings.Contains(out, "PRIMARY") || !strings.Contains(out, "ALTERNATIVE") {
		t.Errorf("2 surfaces should render multi-path paths, got %q", out)
	}
	// one surface -> flat base
	single := []rag.Hit{
		{ID: "a", Surface: "instrument_ui_standard", Text: "tap reset", RRFScore: 1.0},
		{ID: "b", Surface: "instrument_ui_standard", Text: "tap start", RRFScore: 0.9},
	}
	if out := m.ContextFn("how do I reset it", single, "BASE"); out != "BASE" {
		t.Errorf("single surface should fall back to base, got %q", out)
	}
	// document_qa mode has no multi-path ContextFn
	if ModeForIntent(IntentDocumentQA, false).ContextFn != nil {
		t.Error("document_qa should not carry a multi-path ContextFn")
	}
}

// No intent sets its own context budget, and that is deliberate (spike_29 §9.1): rag's effective count is
// max(k, HierTextK) — a FLOOR, not a cap — so a per-intent budget BELOW the request k is a measured no-op (an
// A/B changed 0/40 golden citation counts), and adaptive per-query k already exists upstream in the reflex
// pulse (TargetK 5/8), which carries more signal than a static per-intent constant. This test pins that
// decision so the no-op isn't reintroduced as if it were a feature.
func TestModeForIntent_NoPerIntentContextBudget(t *testing.T) {
	for _, i := range []PromptIntent{
		IntentProcedural, IntentDocumentQA, IntentCaseQuery, IntentProseGeneration, IntentEmailDraft,
	} {
		for _, deep := range []bool{false, true} {
			if got := ModeForIntent(i, deep).HierTextK; got != 0 {
				t.Errorf("%s (deep=%v) must not set a context budget (floor semantics make it a no-op), got %d", i, deep, got)
			}
		}
	}
}

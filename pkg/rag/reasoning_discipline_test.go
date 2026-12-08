package rag

import (
	"strings"
	"testing"
)

// reasoningDiscipline is appended to the GROUNDED answer personas (procedural / document_qa / case_query /
// email_readout) to keep the model's chain-of-thought from meandering when reasoning is on (measured 33–74%
// shorter traces on the meandering cases). It must NOT be on the prose/draft persona — drafting is a separate
// flow with its own preamble. Plain text with no sentinel (unlike the ward / DEDUCED marker), so it does not
// perturb the security ward — a property verified live, guarded structurally here.
func TestReasoningDisciplineWiring(t *testing.T) {
	const marker = "REASONING DISCIPLINE"
	for _, style := range []string{"procedural", "document_qa", "case_query", "email_readout"} {
		if _, persona := systemForStyle(style); !strings.Contains(persona, marker) {
			t.Errorf("grounded answer persona %q must carry the reasoning-discipline steer", style)
		}
	}
	if _, prose := systemForStyle("prose_generation"); strings.Contains(prose, marker) {
		t.Errorf("the prose/draft persona must NOT carry the reasoning-discipline steer (drafting is a separate flow)")
	}
	// The steer never introduces a bracketed sentinel next to the ward token (the mistake that destabilised it).
	if _, persona := systemForStyle("procedural"); strings.Contains(persona, "[[") {
		t.Errorf("the reasoning-discipline steer must not add a bracketed sentinel to the persona")
	}
}

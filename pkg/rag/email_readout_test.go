package rag

import (
	"strings"
	"testing"
)

// The email-readout persona must (a) SITUATE the answer in the email's real context — drawn from the body, not
// the often-mismatched subject line — so a relayed fact is judgeable, (b) steer to ACTIVE, ATTRIBUTED voice
// rather than vague passive, and (c) KEEP the PII convention (first-name + last-initial; no contact details).
// Guards the refinement that fixed "reports in passive voice / lost the email's context".
func TestEmailReadoutPersona_SituateActiveAndPII(t *testing.T) {
	_, persona := systemForStyle("email_readout")
	low := strings.ToLower(persona)

	if !strings.Contains(low, "situate") || !strings.Contains(low, "body") {
		t.Error("email_readout must instruct situating the answer in the email's context (from its body)")
	}
	if !strings.Contains(low, "active") || !strings.Contains(low, "passive") {
		t.Error("email_readout must steer toward active/attributed voice and away from passive")
	}
	// PII convention retained (also asserted in TestSystemForStyle; kept here so this refinement can't drop it).
	if !strings.Contains(low, "last initial") {
		t.Error("email_readout must keep the first-name + last-initial rule")
	}
	if !strings.Contains(low, "phone") || !strings.Contains(low, "address") {
		t.Error("email_readout must keep the no-contact-PII rule")
	}
}

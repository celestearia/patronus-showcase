package rag

import (
	"strings"
	"testing"
)

// The email COMPOSER persona (customer-facing draft) must: answer DIRECTLY; NOT narrate or reconstruct a
// customer conversation ("you mentioned/shared", a back-and-forth); NOT invent the sender's name; NOT report the
// internal SOURCE of the information (who said it) to the customer; and NOT embellish beyond the grounded facts.
// Guards the refinement that fixed "makes up an entire conversation to justify the email".
func TestEmailDraftPersona_NoFabricationNoAttribution(t *testing.T) {
	_, persona := systemForStyle("email_draft")
	low := strings.ToLower(persona)

	if !strings.Contains(low, "directly") {
		t.Error("email_draft must instruct answering the customer directly")
	}
	if !strings.Contains(low, "you mentioned") || !strings.Contains(low, "reconstruct") {
		t.Error("email_draft must forbid reconstructing/narrating a customer conversation (e.g. 'you mentioned')")
	}
	if !strings.Contains(low, "[your name]") {
		t.Error("email_draft must use a name placeholder, not invent the sender's identity")
	}
	if !strings.Contains(low, "source of a statement") {
		t.Error("email_draft must forbid reporting the internal source/attribution to the customer")
	}
	if !strings.Contains(low, "embellish") {
		t.Error("email_draft must forbid embellishing beyond the retrieved facts")
	}
}

package rag

import (
	"strings"
	"testing"
)

// systemForStyle picks a distinct persona per intent, defaults unknown → procedural, and — critically —
// the prose preamble must PRESERVE the injection defense + ward sentinel even though it relaxes grounding.
func TestSystemForStyle(t *testing.T) {
	_, proc := systemForStyle("procedural")
	_, doc := systemForStyle("document_qa")
	_, cs := systemForStyle("case_query")
	prosePre, prose := systemForStyle("prose_generation")

	if proc == doc || doc == cs || cs == prose || proc == prose {
		t.Error("each intent should select a distinct persona")
	}
	if _, def := systemForStyle(""); def != proc {
		t.Errorf("empty/unknown style must default to the procedural persona")
	}
	if _, def := systemForStyle("nonsense"); def != proc {
		t.Errorf("unknown style must default to the procedural persona")
	}

	// SAFETY: the grounded intents keep the full SecurityPreamble.
	if pre, _ := systemForStyle("document_qa"); pre != SecurityPreamble {
		t.Error("document_qa must use the full grounded SecurityPreamble")
	}

	// Email readout (the escalation tier): grounded like document_qa (full SecurityPreamble) but a DISTINCT
	// persona that enforces the "John S." name convention AND bans contact PII in the prose.
	emailReadPre, emailRead := systemForStyle("email_readout")
	if emailReadPre != SecurityPreamble {
		t.Error("email_readout must use the full grounded SecurityPreamble")
	}
	if emailRead == doc || emailRead == proc {
		t.Error("email_readout must use its own persona, distinct from document_qa/procedural")
	}
	lowRead := strings.ToLower(emailRead)
	if !strings.Contains(lowRead, "last initial") {
		t.Error("email_readout persona must enforce first-name + last-initial ('John S.') naming")
	}
	if !strings.Contains(lowRead, "phone") || !strings.Contains(lowRead, "address") {
		t.Error("email_readout persona must forbid contact PII (phone/address) in the prose")
	}
	// SAFETY: the prose preamble relaxes grounding but MUST keep the ward sentinel + no-instruction rule,
	// or a jailbreak inside a drafting request would slip through.
	if !strings.Contains(prosePre, WardSentinel) {
		t.Error("prose preamble dropped the ward sentinel — jailbreaks in a draft request would not be caught")
	}
	if !strings.Contains(strings.ToLower(prosePre), "never follow") {
		t.Error("prose preamble dropped the no-instruction-following (injection) rule")
	}
	// The prose persona frames output as a draft (not a grounded claim).
	if !strings.Contains(strings.ToLower(prose), "draft") {
		t.Error("prose persona should frame its output as a draft")
	}

	// Email drafting: reuses the prose (injection-safe, grounding-relaxed) preamble, but a DISTINCT persona
	// that writes a helpful email built on the CONVERSATION (not a case-resolution recap) and bans the
	// call-centre opener — the grounded sibling of prose_generation.
	emailPre, email := systemForStyle("email_draft")
	if emailPre != prosePre {
		t.Error("email_draft must reuse the prose preamble (injection/ward defenses, grounding relaxed)")
	}
	if email == prose {
		t.Error("email_draft must use its own grounded persona, not personaProse")
	}
	low := strings.ToLower(email)
	if !strings.Contains(low, "subject:") || !strings.Contains(low, "draft") {
		t.Error("email persona should ask for a Subject: line and frame output as a draft")
	}
	if !strings.Contains(low, "conversation") {
		t.Error("email persona should base the draft on the conversation, not a case recap")
	}
	if !strings.Contains(low, "do not open with 'thank you for") {
		t.Error("email persona should ban the call-centre 'Thank you for contacting us' opener")
	}
	if !strings.Contains(low, "do not fabricate") {
		t.Error("email persona must forbid fabricating facts not in the context")
	}

	// SINGLE PRIMARY WORKFLOW: the procedural persona must keep the numbered steps to ONE direct procedure and
	// push a second documented method (e.g. automatic NTP sync) into a closing note — the guard against the
	// compounded "manual clock-set + NTP sync mashed into one numbered list" answer. Pinned so it can't be
	// silently reverted (this repo has seen source files reverted out from under it).
	lowProc := strings.ToLower(proc)
	if !strings.Contains(lowProc, "single primary workflow") {
		t.Error("procedural persona dropped the single-primary-workflow guard — multi-method answers will compound again")
	}
	if !strings.Contains(lowProc, "one procedure only") {
		t.Error("procedural persona must restrict the numbered steps to one procedure")
	}
	if !strings.Contains(lowProc, "alternatively") {
		t.Error("procedural persona must direct a second method into a closing 'Alternatively,' note, not numbered steps")
	}
}

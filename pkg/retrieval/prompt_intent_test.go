package retrieval

import "testing"

// Clear cases for each of the four routed intents.
func TestClassifyPromptIntent_Clear(t *testing.T) {
	cases := map[string]PromptIntent{
		// email_draft — a compose verb + "email", auto-routed to the grounded email envelope (no toggle)
		"Write me an email to the customer in my voice":       IntentEmailDraft,
		"draft an email about case 00003398 for the customer": IntentEmailDraft,
		"send an email to the client about the Aspen fix":     IntentEmailDraft,
		// prose_generation — drafting OTHER content (a write verb, but no "email" noun)
		"draft a visit report summarizing today's service": IntentProseGeneration,
		"compose a reply to the client about the Aspen":    IntentProseGeneration,
		"rewrite this note in my voice":                    IntentProseGeneration,
		// case_query — a specific case/ticket/incident
		"What happened in case 00003398?":                     IntentCaseQuery,
		"status of the ticket about the electrode":            IntentCaseQuery,
		"the incident last week with the pressure transducer": IntentCaseQuery,
		"00003398": IntentCaseQuery, // bare 8-digit case id
		// document_qa — factual what/where/why doc lookup (spec folds in)
		"What is the archiving retention policy in the Level II manual?": IntentDocumentQA,
		"where is the calibration section in the SOP":                    IntentDocumentQA,
		"why does the quality manual require two signatures":             IntentDocumentQA,
		"explain the electrode cleaning standard":                        IntentDocumentQA,
		"what is the part number for the OC-400":                         IntentDocumentQA, // spec_lookup → doc
		// procedural — how-to / troubleshooting (default)
		"How do I change the clock and zero the pressure transducer?": IntentProcedural,
		"steps to calibrate the pump":                                 IntentProcedural,
		"reset the Aspen and reflash the SSD":                         IntentProcedural,
		"the Aspen won't boot after a CMOS swap":                      IntentProcedural, // no signal → procedural
	}
	for q, want := range cases {
		if got := ClassifyPromptIntent(q); got != want {
			t.Errorf("ClassifyPromptIntent(%.60q) = %q, want %q", q, got, want)
		}
	}
}

// The same intent phrased many ways still routes correctly — the edge-case robustness the router needs,
// including the collision guards (a communication noun without a write verb is NOT prose).
func TestClassifyPromptIntent_Paraphrase(t *testing.T) {
	cases := map[string]PromptIntent{
		// prose — varied write verbs, no bare-noun triggers
		"compose a note to the client":      IntentProseGeneration,
		"pen a quick reply to the customer": IntentProseGeneration,
		"craft a message about the delay":   IntentProseGeneration,
		"rewrite this for the customer":     IntentProseGeneration,
		"reply to the customer in my voice": IntentProseGeneration,
		// email_draft — varied compose phrasings that DO name an email (incl. the hyphenated spelling)
		"can you write up an email for the customer":        IntentEmailDraft,
		"prepare an email about the sensor replacement":     IntentEmailDraft,
		"draft an e-mail to the client with the resolution": IntentEmailDraft,
		// a bare communication noun with NO compose verb is NOT a draft (stays document_qa) — see below
		// document_qa — varied info-seeking phrasings
		"tell me about the retention policy":           IntentDocumentQA,
		"what does the SOP say about archiving":        IntentDocumentQA,
		"I need info on the calibration standard":      IntentDocumentQA,
		"according to the manual, the archiving rules": IntentDocumentQA,
		"give me an overview of the escalation policy": IntentDocumentQA, // "escalation" no longer hijacks to case
		// case_query — varied past-incident phrasings
		"what happened with the Aspen last time": IntentCaseQuery,
		"any prior incidents with the electrode": IntentCaseQuery,
		// procedural — varied fault phrasings (no explicit how/fix verb)
		"the instrument doesn't turn on":  IntentProcedural,
		"no power when I press start":     IntentProcedural,
		"the screen is blank":             IntentProcedural,
		"it keeps beeping and flashing":   IntentProcedural,
		"making a weird noise on startup": IntentProcedural,
		// COLLISION GUARDS — a communication noun with NO write verb stays document_qa
		"what does the email policy say":       IntentDocumentQA,
		"where is the message logging section": IntentDocumentQA,
	}
	for q, want := range cases {
		if got := ClassifyPromptIntent(q); got != want {
			t.Errorf("ClassifyPromptIntent(%.55q) = %q, want %q", q, got, want)
		}
	}
}

// Priority: prose outranks case; case outranks doc; doc needs to STRICTLY beat procedural.
func TestClassifyPromptIntent_Priority(t *testing.T) {
	if got := ClassifyPromptIntent("Write an email summarizing case 00003398 for the customer"); got != IntentEmailDraft {
		t.Errorf("an email-compose request outranks the case id it names, got %q", got)
	}
	// The same request WITHOUT "email" is a generic draft, not an email — prose still outranks the case id.
	if got := ClassifyPromptIntent("Write a summary of case 00003398 for the customer"); got != IntentProseGeneration {
		t.Errorf("prose must outrank case, got %q", got)
	}
	if got := ClassifyPromptIntent("what happened in case 00003398"); got != IntentCaseQuery {
		t.Errorf("explicit case must outrank the 'what' doc signal, got %q", got)
	}
	// "what STEPS to RESET" — doc(1: what) vs proc(2: steps,reset). proc >= doc → procedural (fault-safe bias).
	if got := ClassifyPromptIntent("what steps to reset the clock"); got != IntentProcedural {
		t.Errorf("procedural must win the doc/proc tie-or-loss, got %q", got)
	}
	// "why won't it boot" — the classic ambiguous fault question must stay procedural, not document_qa.
	if got := ClassifyPromptIntent("why won't the instrument boot"); got != IntentProcedural {
		t.Errorf("ambiguous fault question should default procedural, got %q", got)
	}
}

// A 5-digit part-like number must NOT be read as a case id (only a bare 8-digit run is a case signal).
func TestClassifyPromptIntent_CaseNumberVsPart(t *testing.T) {
	if got := ClassifyPromptIntent("part number 12345 dimensions"); got != IntentDocumentQA {
		t.Errorf("a 5-digit part number is a spec/doc lookup, not a case, got %q", got)
	}
	if got := ClassifyPromptIntent("SN613 has no display"); got == IntentCaseQuery {
		t.Errorf("an instrument serial (SN613) must not be a case, got %q", got)
	}
}

// Degenerate + adversarial inputs never panic and always yield a valid intent (procedural default).
func TestClassifyPromptIntent_Degenerate(t *testing.T) {
	for _, q := range []string{"", "   ", "\t\n", "?!.,", "日本語テスト", "aaaa bbbb cccc", "12 34 56"} {
		got := ClassifyPromptIntent(q)
		switch got {
		case IntentProcedural, IntentCaseQuery, IntentDocumentQA, IntentProseGeneration, IntentEmailDraft:
			// valid
		default:
			t.Errorf("ClassifyPromptIntent(%q) returned invalid intent %q", q, got)
		}
		if q == "" || q == "   " {
			if got != IntentProcedural {
				t.Errorf("empty/whitespace should default procedural, got %q for %q", got, q)
			}
		}
	}
}

// LooksLikeEmailDraft: a compose verb + "email" is a draft request; "email" as a lookup topic (no compose
// verb) is not; and a bare "email <someone>" verb is deliberately NOT caught, so a phrase like "email policy"
// or "email address" can never be mistaken for a compose request.
func TestLooksLikeEmailDraft(t *testing.T) {
	for _, q := range []string{
		"draft an email about case 00003398",
		"write me an email to the customer",
		"compose an email summarizing the fix",
		"send an email to the client",
		"prepare an e-mail for the customer",
		"can you REPLY to their email in my voice", // uppercase verb + email
	} {
		if !LooksLikeEmailDraft(q) {
			t.Errorf("LooksLikeEmailDraft(%q) = false, want true", q)
		}
	}
	for _, q := range []string{
		"what does the email policy say",          // lookup — no compose verb
		"where do I find the customer's email",    // lookup
		"the customer's email address is invalid", // statement
		"draft a visit report",                    // compose verb but no email
		"email the customer about the fix",        // bare verb — deliberately NOT caught
		"",                                        // empty
		"   ",                                     // whitespace
	} {
		if LooksLikeEmailDraft(q) {
			t.Errorf("LooksLikeEmailDraft(%q) = true, want false", q)
		}
	}
}

// TestClassifyPromptIntent_PortfolioAndConceptual verifies that portfolio overviews, auxiliary questions,
// and conceptual "how" queries route to document_qa, while hands-on repairs and fault diagnostics strictly
// remain on the procedural path (Spike 25).
func TestClassifyPromptIntent_PortfolioAndConceptual(t *testing.T) {
	cases := map[string]PromptIntent{
		// Conceptual / auxiliary questions (Spike 25 portfolio inquiries)
		"Are Aspen, Spruce, Ginkgo, and Vine all Arbor instruments?":                                               IntentDocumentQA,
		"Does Acme make clinical-grade electroporation instruments for cell therapy?":                              IntentDocumentQA,
		"Can protocols developed on the Aspen or Spruce be transferred to the Ginkgo or Vine?":                     IntentDocumentQA,
		"Is the Arbor Ginkgo suitable for clinical-grade manufacturing?":                                           IntentDocumentQA,
		"Can an OC-400 processing assembly be connected to the fluidics pump for continuous flow electroporation?": IntentDocumentQA,
		// Explanatory "how" questions
		"What is cell electroporation and how is Acme involved?":                       IntentDocumentQA,
		"How does Acme electroporation compare to viral vectors for cell engineering?": IntentDocumentQA,
		"How does physical electroporation work?":                                      IntentDocumentQA,
		// Portfolio & consumable overviews
		"What is the difference between static and flow electroporation in Acme systems?":    IntentDocumentQA,
		"What instruments make up the Arbor line and what are the differences between them?": IntentDocumentQA,
		"What types of Processing Assemblies and consumables does Acme offer?":               IntentDocumentQA,
		// SAFETY BOUNDARIES: Action verbs and hardware faults must stay procedural
		"Can I replace the pump on an Aspen?":                                                         IntentProcedural,
		"Is the screen blank because of CMOS battery?":                                                IntentProcedural,
		"How do I change the date and time in Windows on an Arbor Aspen?":                             IntentProcedural,
		"We are getting an E-402 high voltage arc warning on the Arbor Ginkgo. What should we check?": IntentProcedural,
		"Can you calibrate the pressure transducer?":                                                  IntentProcedural,
	}
	for q, want := range cases {
		if got := ClassifyPromptIntent(q); got != want {
			t.Errorf("ClassifyPromptIntent(%.60q) = %q, want %q", q, got, want)
		}
	}
}

// Query-intent gating (spike 12): classify a query as `procedural` (a how-to, wants case + document
// retrieval) vs `spec_lookup` (a part/spec fact, document-only). This gates dual-retrieval scope; it is
// SEPARATE from pkg/rag's continuous intent-α (which weights BM25 vs dense fusion) — both apply.
package retrieval

import (
	"regexp"
	"strings"
)

var (
	proceduralKeywords = words("how change set adjust purge export calibrate zero reset clear fix " +
		"troubleshoot steps procedure reboot restart replace install remove clean bleed unplug disconnect " +
		// fault/symptom terms: a diagnostic question ("why won't it boot") is troubleshooting, so these
		// offset an interrogative like "why" and keep fault questions on the procedural path. Broadened for
		// paraphrase robustness — the same fault gets phrased many ways ("no power", "screen is blank",
		// "making a noise", "keeps beeping", "won't turn on").
		"boot fail fails failing error broken stuck dead freeze crash hang alarm alert malfunction " +
		"power start starts turn working works beep beeping flash flashing blinking blank light screen " +
		"display leak leaking noise overheat jam jammed " +
		// hands-on action verbs
		"check inspect diagnose verify test swap seat reseat tighten loosen drain prime flush connect cycle")
	specKeywords = words("spec specs part number material volume diameter catalogue catalog dimension " +
		"psi rating serial")
	tokenSplit = regexp.MustCompile(`[a-z0-9]+(?:-[a-z0-9]+)*`)

	// PromptIntent keyword sets (spike 12 → intent router), broadened for paraphrase coverage.
	// prose = drafting NEW content — requires a write VERB (write/draft/compose…), NOT a communication noun,
	// so "what does the EMAIL policy say" stays document_qa instead of misrouting to prose.
	proseGenKeywords = words("write draft compose rewrite paraphrase pen craft reply respond voice")
	// documentQA = factual "what/where/why" + info-seeking phrasings ("tell me about", "info on", "according
	// to", "what does it say"). spec_lookup folds in here — both are document-scoped.
	documentQAKeywords = words("what where when who which explain describe define definition policy " +
		"section sop manual level retention state states document requirement standard clause appendix " +
		"tell info information according says say mean means meaning overview details detail reference " +
		"specification learn understand difference differences compare comparison versus vs portfolio " +
		"electroporation transfection scalable transferability interchangeable architecture principles")
	// caseQuery = a specific case/ticket/incident or past event. A bare 8-digit id (caseNumberPattern) is
	// the strongest signal. Deliberately EXCLUDES "escalation"/"history" — those read as document words too
	// ("escalation policy", "revision history"), and case outranks document, so they'd misroute.
	caseQueryKeywords = words("case ticket incident happened previously prior")
	// An Acme case number is a bare 8-digit id (e.g. 00003398); part numbers are shorter/alphanumeric
	// (PA-400, OC-400), so an 8-digit run is a strong case signal even without the word "case".
	caseNumberPattern = regexp.MustCompile(`\b\d{8}\b`)
	// emailNounPattern matches "email"/"emails"/"e-mail" as a whole word — the communication noun that, paired
	// with a compose verb, marks a "draft an email" request (LooksLikeEmailDraft).
	emailNounPattern = regexp.MustCompile(`\be-?mails?\b`)

	// Action and fault guard sets for auxiliary conceptual routing (Spike 25).
	actionOrFaultWords = words("replace calibrate clean install remove zero reset fix repair " +
		"troubleshoot change adjust purge reboot restart bleed unplug " +
		"error alarm arc fail fails failing broken stuck dead freeze crash hang malfunction " +
		"leak leaking beep beeping flash flashing blank boot jam jammed")
	auxiliaryPrefixRegex = regexp.MustCompile(`^(are|is|does|do|can)\b`)
	explanatoryHowRegex  = regexp.MustCompile(`^how (does|do|is)\b.*\b(work|involved|differ|operate)\b`)
	faultPatternRegex    = regexp.MustCompile(`\b[eE]-?\d{2,4}\b`)
)

// hasActionOrFault checks whether a query contains physical repair actions or hardware fault markers.
// Business Purpose: Distinguishes theoretical feasibility questions from physical repair tasks.
// Criticality Level: HIGH (Prevents procedural repair questions from misrouting to doc QA).
// Interconnections: Called by isAuxiliaryConceptualQuery and isExplanatoryHowQuery.
func hasActionOrFault(low string) bool {
	if faultPatternRegex.MatchString(low) {
		return true
	}
	for _, t := range tokenSplit.FindAllString(low, -1) {
		for _, part := range strings.Split(t, "-") {
			if actionOrFaultWords[part] {
				return true
			}
		}
	}
	return false
}

// HasHardwareFaultMarker checks whether a query contains physical repair actions or hardware fault markers.
// Business Purpose: Whitelist screen to protect legitimate service tasks from false-alarm security wards.
// Criticality Level: HIGH (Prevents field engineers from being locked out of repairs).
// Interconnections: Called by pkg/reflex to screen subconscious threat detections.
func HasHardwareFaultMarker(query string) bool {
	return hasActionOrFault(strings.ToLower(query))
}

// isAuxiliaryConceptualQuery checks if a query starts with an auxiliary verb without repair/fault actions.
// Business Purpose: Routes conceptual inquiries ("Are Aspen and Ginkgo Arbor instruments?") to document_qa.
// Criticality Level: MEDIUM.
// Interconnections: Used by ClassifyPromptIntent.
func isAuxiliaryConceptualQuery(low string) bool {
	if !auxiliaryPrefixRegex.MatchString(low) {
		return false
	}
	return !hasActionOrFault(low)
}

// isExplanatoryHowQuery checks if a query is an explanatory "how" query rather than a procedural how-to.
// Business Purpose: Routes conceptual how-tos ("How does physical electroporation work?") to document_qa.
// Criticality Level: MEDIUM.
// Interconnections: Used by ClassifyPromptIntent.
func isExplanatoryHowQuery(low string) bool {
	if !explanatoryHowRegex.MatchString(low) {
		return false
	}
	return !hasActionOrFault(low)
}

// PromptIntent is the routed answer mode: procedural (multi-path how-to, the default wide-scope path),
// case_query (a specific case), document_qa (factual "what/where/why" doc lookup, incl. spec lookups), and
// prose_generation (drafting emails/reports in the user's voice — bypasses grounding, marked "Drafted").
type PromptIntent string

const (
	IntentProcedural      PromptIntent = "procedural"
	IntentCaseQuery       PromptIntent = "case_query"
	IntentDocumentQA      PromptIntent = "document_qa"
	IntentProseGeneration PromptIntent = "prose_generation"
	// IntentEmailDraft is inferred by ClassifyPromptIntent when the query pairs a compose verb with the word
	// "email" (LooksLikeEmailDraft) — "draft an email about this case" routes here automatically, no toggle —
	// and routes to a grounded drafting envelope that weaves in the referenced case's facts. A client may
	// still force it via prompt_type=email_draft.
	IntentEmailDraft PromptIntent = "email_draft"
)

// ClassifyPromptIntent routes a query into one of four answer modes (heuristic; an LLM tiebreaker is a
// tracked follow-on). PRIORITY: prose (an unambiguous "write me…" request) outranks everything; an explicit
// case/ticket reference outranks the doc-vs-procedural split; then document_qa wins only when its signal
// STRICTLY exceeds the procedural signal, so ambiguous fault questions ("why won't it boot") stay on the
// established procedural path. No signal at all → procedural (the safe, widest scope).
func ClassifyPromptIntent(query string) PromptIntent {
	low := strings.ToLower(query)
	var prose, caseq, doc, proc int
	for _, t := range tokenSplit.FindAllString(low, -1) {
		mp, mc, md, mpr := false, false, false, false
		for _, part := range strings.Split(t, "-") {
			mp = mp || proseGenKeywords[part]
			mc = mc || caseQueryKeywords[part]
			md = md || documentQAKeywords[part] || specKeywords[part]
			mpr = mpr || proceduralKeywords[part]
		}
		if mp {
			prose++
		}
		if mc {
			caseq++
		}
		if md {
			doc++
		}
		if mpr {
			proc++
		}
	}
	switch {
	case looksLikeEmailDraft(low):
		// A compose verb + "email" ("draft an email about this case") — the grounded email envelope, checked
		// before prose so an email draft isn't swallowed by the generic write-verb path.
		return IntentEmailDraft
	case prose > 0:
		return IntentProseGeneration
	case caseq > 0 || caseNumberPattern.MatchString(low):
		return IntentCaseQuery
	case isAuxiliaryConceptualQuery(low):
		return IntentDocumentQA
	case isExplanatoryHowQuery(low):
		return IntentDocumentQA
	case doc > proc:
		return IntentDocumentQA
	default:
		return IntentProcedural
	}
}

// LooksLikeEmailDraft reports whether the query asks to COMPOSE an email — a compose verb (write/draft/
// compose/reply… or send/prepare) paired with the word "email". This is what auto-routes a natural "draft an
// email about this case" to the grounded email_draft envelope with no manual toggle. "email" WITHOUT a compose
// verb ("what does the email policy say", "the customer's email address") is NOT a draft request and is left
// to the other intents. Callers that route BEFORE query condensation (the gorag path) use it on the raw
// prompt so the compose instruction is still present.
func LooksLikeEmailDraft(query string) bool { return looksLikeEmailDraft(strings.ToLower(query)) }

// looksLikeEmailDraft is the lowercase-input core (ClassifyPromptIntent already has the lowered string).
func looksLikeEmailDraft(low string) bool {
	if !emailNounPattern.MatchString(low) {
		return false
	}
	for _, t := range tokenSplit.FindAllString(low, -1) {
		for _, part := range strings.Split(t, "-") {
			if proseGenKeywords[part] || part == "send" || part == "prepare" {
				return true
			}
		}
	}
	return false
}

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// ClassifyQueryIntent returns "procedural" or "spec_lookup". Ties and no-signal default to procedural
// (the wider, safer scope). A hyphenated compound ("part-number") is matched by its parts, so it counts
// the same as the spaced form ("part number") — the tokenizer keeps codes like "pa-400" whole, so the
// split is only for keyword lookup, not the token stream.
func ClassifyQueryIntent(query string) string {
	var proc, spec int
	for _, t := range tokenSplit.FindAllString(strings.ToLower(query), -1) {
		matchedProc, matchedSpec := false, false
		for _, part := range strings.Split(t, "-") {
			if proceduralKeywords[part] {
				matchedProc = true
			}
			if specKeywords[part] {
				matchedSpec = true
			}
		}
		if matchedProc {
			proc++
		}
		if matchedSpec {
			spec++
		}
	}
	if spec > proc {
		return "spec_lookup"
	}
	return "procedural"
}

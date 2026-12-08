// Guardrails for the RAG answer step — 1:1 port of guardrails.py (+ guardrails.toml constants inlined).
//
// BUSINESS PURPOSE: refuse when input is invalid or retrieval clearly missed (so the model can't
// hallucinate on a weak match), and scrub the output. Policy values match guardrails.toml exactly.
// CRITICALITY: HIGH.
package rag

import (
	"regexp"
	"strings"

	"patronus/pkg/deployment"
	"patronus/pkg/ingest"
)

// Policy constants — the exact values from guardrails.toml (data parsed once in Python; inlined here).
const (
	minQueryChars = 3
	// maxRetrievalQueryChars bounds the text handed to RETRIEVAL. It is NOT a limit on what may be asked:
	// a long prompt — a pasted error log, a customer's email thread, a case history with the question at the
	// end — is a legitimate question, and refusing it was the wrong trade. Generation sizes its own window
	// (ollama.go fitWindow refits num_ctx up to 32k), so the engineer's FULL text still reaches the model.
	// What cannot absorb it is the QUERY VECTOR: OllamaEmbedder runs at num_ctx=embedNumCtx and ollama
	// TRUNCATES a longer prompt silently — a half-embedded query validateVector cannot detect, because the
	// vector it returns is well-formed. A token is never shorter than one character, so a budget of
	// embedNumCtx CHARACTERS is provably inside that window for any script, CJK included. Tied to the
	// embedder's constant rather than restating it, so the two cannot drift apart.
	maxRetrievalQueryChars = embedNumCtx
	maxTopDistance         = 0.45

	msgRefusal  = "I don't have information on that in the case files or product documents I can see. Try rephrasing your question."
	msgTooShort = "Please enter a question."
)

// msgOutOfDomain names whose service records Patronus answers from (pkg/deployment). Frozen per deployment
// in testdata/prompt_golden{,.local}/out_of_domain.txt; the Python worker's guardrails.toml carries the same
// template, pinned by services/ingest/tests/test_prompt_golden.py.
var msgOutOfDomain = "I'm Patronus — I answer from " + deployment.Default.Organisation.Name + " service " +
	deployment.Default.TicketSystem.RecordNounPlural +
	" and product documentation, so I can't help with that here. Ask me about a case, instrument, part, or error code."

var emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)

// phoneRe matches phone-SHAPED sequences: an international +country-code number, or a US-style 3-3-4 grouped
// number written with separators or parentheses. It deliberately REQUIRES phone formatting (a leading "+", or
// separators between the 3-3-4 groups) so bare digit runs are NOT redacted — case numbers, serial/part numbers,
// order IDs, and dates (an ISO date is 4-2-2, never 3-3-4) all pass through untouched, so a scrub never mangles a
// technical answer. It is a defence-in-depth backstop for the external audience; the ministral scrub (a later,
// customer-mode pass) is the thorough one that also reduces names. RE2 has no look-around, hence the two branches.
var phoneRe = regexp.MustCompile(
	`\+\d{1,3}(?:[\s.\-]?\d{2,4}){2,5}` + // +CC international, e.g. +44 20 7946 0958, +1-555-123-4567
		`|` +
		`\(?\d{3,4}\)?[\s.\-]\d{3}[\s.\-]\d{3,4}`) // grouped w/ separators: US 3-3-4 (555) 123-4567, UK 0800 000 0000

// outOfDomainRe matches ONLY queries that are unambiguously outside an Acme field engineer's remit —
// creative writing, general trivia, jokes, homework math. Every term is one that does not occur in Acme
// service/product language, so the gate cannot refuse a genuine service question. Programming-language names
// are DELIBERATELY excluded: an instrument API / scripting question could legitimately mention them, and a
// false refusal of a real query is far worse than letting an odd one reach the retrieval floor. This is a
// cheap early exit for the blatant cases; a genuine in-domain no-match is still handled by CheckRetrieval.
var outOfDomainRe = regexp.MustCompile(`(?i)\b(poem|haiku|limerick|sonnet|screenplay)\b` +
	`|\bsong lyrics\b` +
	`|\bwrite (me )?(a|an) ([a-z]+ ){0,3}(story|poem|song|joke|essay|novel)\b` +
	`|\btell me a joke\b` +
	`|\b(capital of|recipe for|how to cook|boil an egg|meaning of life|tallest mountain|largest planet|who won the)\b` +
	`|\b(solve for x|quadratic formula|integral of|derivative of)\b`)

// Decision is a guard's verdict; Allowed=false carries the reason + user-facing message.
type Decision struct {
	Allowed bool
	Reason  string
	Message string
}

// CheckInput validates the raw question before spending retrieval/model time. Char counts use runes so
// a unicode question is measured the same way Python's len() measures its str (by code point).
//
// LENGTH IS NO LONGER A REFUSAL. There was a max_query_chars=500 gate here, and it refused the most
// valuable questions an engineer asks: paste the error log, paste the customer's mail, then ask. The
// pipeline can serve those — generation refits its context window and retrieval caps its own query (see
// CapRetrievalQuery) — so the only invalid input left is an empty/near-empty one.
func CheckInput(question string) Decision {
	if len([]rune(strings.TrimSpace(question))) < minQueryChars {
		return Decision{false, "too_short", msgTooShort}
	}
	return Decision{Allowed: true}
}

// CapRetrievalQuery bounds a question to what the query embedder can represent (maxRetrievalQueryChars),
// keeping BOTH ENDS of a longer one. Head-and-tail, not head-only, because of where the question sits in a
// long prompt: an engineer who pastes a log and then types "what's causing this?" has the actual question at
// the very end, while one who writes a sentence and pastes the evidence under it has it at the very start.
// A head-only cut loses the first kind entirely. (pkg/reflex does the same thing by WORD count for the ward
// prompt; this is by CHARACTER because the bound it must respect is a context window, not a word budget.)
//
// Returns the question unchanged when it fits — the overwhelming majority of turns. Only RETRIEVAL sees the
// capped text; generation gets the engineer's own words in full.
func CapRetrievalQuery(question string) string {
	runes := []rune(question)
	if len(runes) <= maxRetrievalQueryChars {
		return question
	}
	const marker = " … "
	budget := maxRetrievalQueryChars - len([]rune(marker))
	head := budget / 2
	tail := budget - head
	return cutAtWordEnd(string(runes[:head])) + marker + cutAtWordStart(string(runes[len(runes)-tail:]))
}

// cutAtWordEnd drops a trailing partial word, and cutAtWordStart a leading one, so the capped query is made
// of whole words — a half word is noise to both the embedder and BM25. Each returns its input UNCHANGED when
// trimming would leave nothing: an unbroken blob (minified JSON, a base64 payload, a CJK sentence with no
// spaces) has no word boundary to cut at, and keeping its characters beats returning an empty query.
func cutAtWordEnd(s string) string {
	i := strings.LastIndexAny(s, " \t\n\r")
	if i < 0 {
		return s
	}
	if cut := strings.TrimRight(s[:i], " \t\n\r"); cut != "" {
		return cut
	}
	return s
}

func cutAtWordStart(s string) string {
	i := strings.IndexAny(s, " \t\n\r")
	if i < 0 {
		return s
	}
	if cut := strings.TrimLeft(s[i+1:], " \t\n\r"); cut != "" {
		return cut
	}
	return s
}

// CheckDomain is a fast, conservative out-of-domain gate run right after CheckInput: it refuses only queries
// that are UNAMBIGUOUSLY outside an Acme field engineer's remit (creative writing, general trivia, jokes,
// homework math), so retrieval + LLM time is skipped and the engineer gets a clear, on-brand refusal instead
// of a forced hallucination on a coincidental keyword match. Deliberately narrow (see outOfDomainRe): it must
// never refuse a real service question — a genuine in-domain query with no supporting docs is left to the
// retrieval floor (CheckRetrieval), which is the correct place to catch it.
func CheckDomain(question string) Decision {
	if outOfDomainRe.MatchString(question) {
		return Decision{false, "out_of_domain", msgOutOfDomain}
	}
	return Decision{Allowed: true}
}

// CheckRetrieval refuses if nothing was retrieved, or the closest chunk is too far to be relevant.
// hasDistance distinguishes "no distance carried" (BM25-origin) from a genuine 0.0 — mirroring
// Python's `top_distance is not None` check, which a plain float64 zero-value would silently lose.
func CheckRetrieval(hits []Hit, hasDistance bool) Decision {
	if len(hits) == 0 {
		return Decision{false, "no_hits", msgRefusal}
	}
	if hasDistance && hits[0].Distance > maxTopDistance {
		return Decision{false, "low_confidence", msgRefusal}
	}
	return Decision{Allowed: true}
}

// ScrubOutput redacts contact PII (email addresses, phone numbers) from a reply as defence in depth. It is
// audience-gated: allowContact is true ONLY for the authenticated internal audience (Acme staff on the local
// tool), where contact details are legitimately useful, so nothing is stripped. For any external/customer-facing
// audience allowContact is false and both are redacted — a regex backstop beneath the ministral scrub. Fail
// closed: pass allowContact=false whenever the audience is unknown.
func ScrubOutput(text string, allowContact bool) string {
	if allowContact {
		return text
	}
	text = emailRe.ReplaceAllString(text, "[email]")
	text = phoneRe.ReplaceAllString(text, "[phone]")
	return text
}

// ── Answer advisories: the code backstop beneath the audience and commitment persona rules ───────────
//
// BUSINESS PURPOSE: an FSE asked about a fault "a customer complained about" and Patronus answered by
// walking the CUSTOMER through opening the instrument, then stated Acme would schedule a repair. A
// customer may not open an instrument and Patronus cannot commit Acme to anything. AudienceRule and
// CommitmentRule address both at generation; this catches what the model does anyway.
//
// buildCommitmentRe is the commitment pattern for one organisation name. A function, not an inline literal,
// so the quoting is testable with names that are not the shipped one.
func buildCommitmentRe(organisation string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b(?:we|` + regexp.QuoteMeta(organisation) +
		`)\s*(?:'ll|\s+will|\s+shall)\b|` +
		`\bwill\s+be\s+(?:covered|replaced|repaired|dispatched|sent|scheduled|arranged)\b|` +
		`\b(?:is|are)\s+covered\s+under\b`)
}

// WHY A BACKSTOP AT ALL: a prompt rule alone failed twice in one week. The "Alternatively," fix shipped
// with a passing unit test and a live answer after the gateway restart was byte-identical to the one
// before, because the test asserted the prompt CONTAINED words rather than that the model obeyed.
//
// WHAT IT DELIBERATELY DOES NOT DO: edit the answer. Regex over model prose is imprecise, so a false
// positive must cost the engineer a note, never a silently altered procedure. Same posture as ScrubOutput.
var (
	// "we/<organisation> will …" and the entitlement claims. Scoped to the FUTURE, committing forms: a
	// document stating that onsite service CAN be scheduled is grounded reporting, not a promise. The
	// organisation is QUOTED into the pattern — a name is data, and "A.B. Instruments" must not become a
	// wildcard — and matched case-insensitively like the rest.
	commitmentRe = buildCommitmentRe(deployment.Default.Organisation.Name)

	// Instructions relayed to, or performed by, the customer. Bounded to physical work on the instrument
	// so "the customer reported…" and "the customer's instrument" stay quiet.
	customerVerb    = `open|remove|unplug|disconnect|disassemble|unscrew|detach|replace|install|dismantle`
	customerRelayRe = regexp.MustCompile(`(?i)\b(?:ask|tell|instruct|get)\s+the\s+customer\s+to\s+(?:` + customerVerb + `)\b|` +
		`(?i)\b(?:have|let)\s+the\s+customer\s+(?:` + customerVerb + `)\b`)
	customerActRe = regexp.MustCompile(`(?i)\bcustomer\s+(?:should|must|can|needs?\s+to|will)\s+(?:` + customerVerb + `)\b`)

	// ── The customer-facing half: an instruction the CUSTOMER is the one reading ──────────────────────
	//
	// The two rules above read a draft written TO the engineer, and catch it relaying work ("ask the customer
	// to open…"). A customer EMAIL has no such phrase in it: it addresses the customer as "you", or just
	// numbers the steps, and both rules stay silent while the draft hands over the service procedure verbatim.
	// That is the leak this closes — the one customerAudienceRule is supposed to prevent at generation and
	// twice has not.
	//
	// stepLineRe (adjacency.go) already recognises a numbered line; this adds the second-person forms, which
	// are how the same instruction arrives in prose ("you will need to remove the rear panel").
	// The inverted form ("could you open the rear panel") is included: it is the politest way to hand someone
	// a procedure, and leaving it out would miss exactly the drafts a careful model writes.
	secondPersonRe = regexp.MustCompile(`(?i)\b(?:you(?:'ll)?\s+(?:will\s+)?(?:need\s+to|have\s+to|should|must|can|may|could)|` +
		`(?:can|could|would|will)\s+you|please|make\s+sure\s+(?:to|you)|be\s+sure\s+to|try\s+to)\b`)

	// powerCycleRe is the ONE physical action a customer is routinely and correctly asked to perform. It is
	// REMOVED from the line before the line is judged, not used to skip the line: skipping would let
	// "power cycle the instrument, then remove the rear panel" through on its innocent first clause.
	powerCycleRe = regexp.MustCompile(`(?i)\b(?:power[\s-]?(?:cycle|cycling|off|on|down|up)|restart|reboot|` +
		`switch\s+(?:it\s+)?(?:off|on)|turn\s+(?:it\s+)?(?:off|on))\b`)

	// teardownVerbRe — verbs with no innocent reading in a customer email. Nobody asks a customer to
	// unscrew or reseat anything.
	teardownVerbRe = regexp.MustCompile(`(?i)\b(?:disassembl\w*|dismantl\w*|unscrew\w*|unbolt\w*|desolder\w*|` +
		`re-?seat\w*|take\s+(?:it\s+)?apart)\b`)

	// serviceActionRe + internalTargetRe are the contextual pair: these verbs are innocent on their own
	// ("open the software", "remove the used Processing Assembly", "replace the cartridge") and are service
	// work only when aimed at something INSIDE the instrument. Both must appear on the same line.
	//
	// WHY A LIST HERE RATHER THAN IN ingest.surfaceRules, which holds a hardware vocabulary already: that
	// table is tuned for whole corpus CHUNKS, where some keyword eventually appears, and it misses a short
	// email step outright ("Remove the rear panel" is not its literal "remove the panel"). Widening it would
	// also silently move chunk surface labels, which drive multi-path ranking and the clarify gate's
	// hardwareFraction — a corpus-wide change to fix an email. ClassifySurfaceStrict still runs below as the
	// second signal, so what it does catch (a multimeter, a torque figure, a service menu) is not duplicated.
	serviceActionRe = regexp.MustCompile(`(?i)\b(?:open|remove|detach|disconnect|unplug|unclip|replace|refit|` +
		`install|fit|loosen|tighten|lift|pry|prise|swap|reconnect|reattach|clean|inspect|measure|probe|test|` +
		`adjust|calibrat\w*|discharge|bleed)\b`)
	internalTargetRe = regexp.MustCompile(`(?i)\b(?:panel|cover|lid|enclosure|housing|chassis|shroud|bezel|` +
		`plate|bracket|screws?|bolts?|fasteners?|washer|board|pcb|sbc|cpu|motherboard|backplane|module|` +
		`batter(?:y|ies)|coin\s*cell|capacitors?|psu|power\s+suppl(?:y|ies)|transformer|relay|fuse|breaker|` +
		`harness|loom|ribbon|connector|terminal|mains|high[\s-]?voltage|hv|electrodes?|sensors?|thermistor|` +
		`solenoid|manifold|valve|pump|o-?ring|belt|motor|bearing|fan|filter|heatsink|jumper|test\s+point)\b`)
)

// customerProcedureLeak reports whether a CUSTOMER-FACING draft instructs its reader in work on the
// instrument: a numbered step, or a second-person sentence, whose content is service work.
//
// Line by line, because that is the unit an instruction arrives in. A line qualifies as an INSTRUCTION
// (numbered, or second-person) before its content is judged at all — a draft is allowed, and in fact
// required, to describe the fault and the internal parts behind it in prose.
//
// It reports, it does not edit — same posture as ScrubOutput and the two rules above. A false positive costs
// the engineer a note on a draft they are reviewing anyway; a silently rewritten procedure could cost more.
func customerProcedureLeak(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		// The power-cycle phrases come out first (see powerCycleRe) so what remains is what is actually
		// being asked of the customer.
		probe := strings.TrimSpace(powerCycleRe.ReplaceAllString(line, " "))
		if probe == "" {
			continue
		}
		if !stepLineRe.MatchString(probe) && !secondPersonRe.MatchString(probe) {
			continue // narrative prose about the fault is description, which is what the rule asks for
		}
		if teardownVerbRe.MatchString(probe) {
			return true
		}
		if serviceActionRe.MatchString(probe) && internalTargetRe.MatchString(probe) {
			return true
		}
		switch ingest.ClassifySurfaceStrict(probe) {
		case "hardware_physical", "instrument_ui_service":
			return true
		}
	}
	return false
}

// CheckAnswerAdvisories reports rule breaches in a generated answer, most serious first. An empty slice
// means nothing was detected — never a guarantee the answer is clean, only that these patterns did not
// match. Pure and safe for concurrent use.
//
// customerFacing says whether the reader of this text IS the customer (a draft email or letter) rather than
// the engineer, because the SAME sentence is a correct answer in one and a breach in the other: "Remove the
// fan plate" is the engineer's job written down, and the identical line in a customer email hands them an
// internal procedure. Callers pass CustomerFacingStyle(mode.PromptStyle) rather than deciding themselves.
func CheckAnswerAdvisories(text string, customerFacing bool) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out []string
	if customerRelayRe.MatchString(text) || customerActRe.MatchString(text) {
		out = append(out, "Customer-directed: this answer tells a customer to work on the instrument. Only a field service "+
			"engineer may open or service it — verify before relaying any of it.")
	}
	if customerFacing && customerProcedureLeak(text) {
		out = append(out, "Internal procedure in a customer-facing draft: it instructs the customer in work on the "+
			"instrument (or in a service menu). Describe the likely cause and what putting it right involves in "+
			"general terms, and say an engineer may need to attend — then remove the steps before sending.")
	}
	if commitmentRe.MatchString(text) {
		out = append(out, "Commitment: this answer commits "+deployment.Default.Organisation.Name+
			" to an action or entitlement. Patronus cannot make "+
			"that promise — confirm it yourself before repeating it to a customer.")
	}
	return out
}

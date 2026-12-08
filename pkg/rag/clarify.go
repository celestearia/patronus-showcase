// Clarify gate — the "only when truly stuck" follow-up-question step of the intent router.
//
// BUSINESS PURPOSE: a vague question ("why won't it boot?") that retrieves procedures across MULTIPLE
// instruments is under-specified — answering blind would pick the wrong instrument. Instead of a weak answer
// or a refusal, ask a templated follow-up ("which instrument — Ginkgo, Spruce…? any error codes?"). The trigger is
// ENTITY (instrument) diversity, detected from the retrieved chunk titles — no new labels needed. (Surface
// diversity is the OTHER axis and drives multi-path, not clarification.)
// CRITICALITY: MED. Pure functions over retrieved Hits; the caller (rag.Answer) gates on QueryMode.Clarifiable.
package rag

import (
	"context"
	"regexp"
	"strings"

	"patronus/pkg/deployment"
	"patronus/pkg/ingest"
	"patronus/pkg/taxonomy"
)

// ClarifyClassifier decides whether a would-clarify question is GENERAL (answer directly — the answer is uniform
// across the Arbor instruments) or instrument-SPECIFIC (clarify). ok=false DEFERS to the heuristic gate (model
// down / unparseable) — fail-open. Injected by gorag (a small fast base model; spike_21 measured qwen2.5:3b at
// 96% / ~0.25s, vs the answer model's 88% / 11–30s). The surface/keyword gate cannot make this call; an LLM can.
type ClarifyClassifier func(ctx context.Context, query string) (general bool, ok bool)

// clarifyHardwareCeil bounds the LLM override: it may convert clarify→answer ONLY when at most this fraction of
// substantive hits are hardware_physical. A mechanical fault (high hardware) is thus never un-clarified even if
// the classifier misfires — defense-in-depth for the one dangerous direction (a fault answered generically).
// 0.3 clears the reported general case (sample-displacement ≈10% hardware) while blocking faults from the LLM
// override (blank ≈43%, boot ≈60%). Tried 0.5 (spike_22) and REVERTED: it did NOT rescue "why does the sample
// splash out" (still clarified) yet let "the screen is blank at startup" (a fault) through to an answer — a net
// loss in the unsafe direction. The conservative 0.3 protects faults; a hardware-heavy general PARAPHRASE that
// still clarifies is friction the user can rephrase around, never a wrong answer.
const clarifyHardwareCeil = 0.3

// clarifyClassifierSystem is the routing prompt validated in spike_21 (qwen2.5:3b: 96%, 0 dangerous).
//
// AMENDED 2026-09-19: it never named the Dogwood, although discriminatingInstruments has always contained it —
// so a Dogwood question was routed by a classifier that had not been told the model exists. The taxonomy's
// drift guard (taxonomy_drift_test.go) found this on its first run. The addition states the taxonomy's own
// fact — the Dogwood is an Arbor instrument that is NOT on the flow line, because it runs Dogwood Designer rather
// than the shared Windows UI — and the GENERAL rule is narrowed to the flow line accordingly, since "the
// same across the Arbor instruments" was only ever true of those four. Re-validation against spike_21's
// labelled set is pending; the 96% figure predates this edit.
//
// BUILT FROM THE DEPLOYMENT, not written: the opening names the organisation (pkg/deployment), the product
// line is the taxonomy's authored portfolio sentence, and the GENERAL rule lists the flow-line instruments
// in declared order. Its bytes are frozen per deployment (testdata/persona_golden{,.local}/_clarify_router).
var clarifyClassifierSystem = "You route questions for " + deployment.Default.Organisation.WithArticle() +
	" field-service assistant. " + mustPortfolio() + `

Decide if a question needs a SPECIFIC instrument model to answer correctly, or is GENERAL.

GENERAL — the correct answer is the SAME across the ` + deployment.Default.ProductFamily.Name +
	` flow instruments (` + strings.Join(deployment.FlowInstruments, ", ") + `):
- electroporation technique, physics, or concepts (sample displacement, Joule heating, buffer conductivity, what a processing assembly is)
- shared software / UI / OS settings (clock, date/time, network, user accounts, exporting logs)

SPECIFIC — the correct answer DEPENDS on the instrument model:
- hardware faults or repairs (won't boot, no display, replace a board / pump / sensor / battery)
- instrument-specific electrical parameters, protocol codes, or error/alert codes

Answer with ONE word only: GENERAL or SPECIFIC.`

// mustPortfolio substitutes the organisation into the taxonomy's portfolio sentence. A deployment without one
// PANICS at init rather than routing questions with a classifier that was never told what the products are.
func mustPortfolio() string {
	p := taxonomy.Default.Portfolio()
	if strings.TrimSpace(p) == "" {
		panic("rag: the taxonomy declares no portfolio sentence; the clarify router needs one")
	}
	return strings.ReplaceAll(p, "{organisation}", deployment.Default.Organisation.Name)
}

// ClarifyClassifierSystemForGolden exposes the routing prompt so it can be FROZEN byte for byte, the way
// the answer personas are (pkg/rag/testdata/persona_golden). It names one customer's whole product line,
// so it is the next prompt the deployment-vocabulary work touches, and nothing should touch it unfrozen.
// Exported for the freeze and for nothing else — ClassifyGeneralVsSpecific is the way to USE it.
func ClarifyClassifierSystemForGolden() string { return clarifyClassifierSystem }

// ClassifyGeneralVsSpecific runs the routing classifier over a light CondenseGen-shaped model call. Returns
// (general, ok): ok=false on any error or an unparseable reply, so the caller keeps the heuristic decision.
func ClassifyGeneralVsSpecific(ctx context.Context, gen CondenseGen, query string) (general bool, ok bool) {
	if gen == nil || strings.TrimSpace(query) == "" {
		return false, false
	}
	raw, err := gen(ctx, clarifyClassifierSystem, query)
	if err != nil {
		return false, false
	}
	switch up := strings.ToUpper(raw); {
	case strings.Contains(up, "SPECIFIC"): // check SPECIFIC first — it contains no "GENERAL" substring
		return false, true
	case strings.Contains(up, "GENERAL"):
		return true, true
	default:
		return false, false // unparseable → defer to the heuristic gate
	}
}

// hardwareFraction is the share of substantive hits classified hardware_physical (figure stubs + empty skipped).
func hardwareFraction(hits []Hit) float64 {
	n, hw := 0, 0
	for _, h := range hits {
		text := strings.TrimSpace(h.Text)
		if text == "" || strings.HasPrefix(text, "Figure from") {
			continue
		}
		n++
		if ingest.ClassifySurface(text) == "hardware_physical" {
			hw++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(hw) / float64(n)
}

// The instrument identities and the Arbor flow line are no longer literals here. They are authored once in
// pkg/taxonomy (JSON in Git, embedded and parsed at init), because they used to be written twice in this
// file as overlapping slices that could silently diverge — arborFlow being a subset of
// discriminatingInstruments was the family relationship, encoded by hand in two places.
//
// What the taxonomy preserves exactly: the canonical ORDER. InstrumentNames() is the order a query is
// tested against, and FlowLineNames() is the order the four Arbor flow instruments are offered to an
// engineer. A parity test in pkg/taxonomy pins both against a frozen copy of the retired literals.
//
// The "Arbor" platform prefix is deliberately NOT an instrument — it appears in every Arbor title
// (Ginkgo/Spruce/…), so it is not a discriminator; the module is. Dogwood is an Arbor instrument but is NOT on the
// flow line: it runs Dogwood Designer rather than the shared Windows UI, which is why a shared-procedure answer
// is offered Aspen/Spruce/Ginkgo/Vine and not Dogwood. Maple and Bioanalyzer are standalone (qPCR) systems.

func intersectsArborFlow(found []string) bool {
	flow := taxonomy.Default.FlowLineNames() // hoisted: the accessor returns a fresh slice each call
	for _, f := range found {
		for _, e := range flow {
			if f == e {
				return true
			}
		}
	}
	return false
}

// instrumentsIn returns the distinct discriminating instruments named in text, in the taxonomy's canonical
// order. Matching is case-insensitive and whole-word, so "aspen" fires on "the Aspen" and "Arbor_Aspen_Manual"
// but not inside a longer token.
func instrumentsIn(text string) []string {
	return taxonomy.Default.InstrumentNamesIn(text)
}

// NeedsClarification decides whether to ask a follow-up: the user named NO instrument in the query AND the
// retrieved hits span two or more distinct instruments (genuine ambiguity). Returns the instruments found so
// the caller can offer them as options. Only-when-stuck: a query that already names an instrument, or hits
// that all point to one instrument, proceed straight to the answer.
func NeedsClarification(query string, hits []Hit) (bool, []string) {
	need, insts, _ := clarifyDecision(query, hits)
	if !need {
		return false, nil // preserve the (false, nil) contract for the non-clarify case
	}
	return need, insts
}

// clarifyDecision is the core gate. It returns whether to clarify + the instruments to offer, and
// sharedSuppressed=true when a would-clarify Arbor-flow question is answered directly because it is a shared
// platform (Windows/UI) procedure — with `insts` set to the Arbor flow line the answer applies to, for the
// answer's "applies to all Arbor flow" badge + suppression telemetry. NeedsClarification is the (bool,[]string)
// wrapper; rag.Answer uses this three-value form.
func clarifyDecision(query string, hits []Hit) (need bool, insts []string, sharedSuppressed bool) {
	if len(instrumentsIn(query)) > 0 {
		return false, nil, false // the user already scoped it to an instrument
	}
	seen := map[string]bool{}
	var found []string
	for _, h := range hits {
		for _, inst := range instrumentsIn(h.Title) {
			if !seen[inst] {
				seen[inst] = true
				found = append(found, inst)
			}
		}
	}
	if len(found) < 2 {
		return false, nil, false
	}
	// Spike 25: Portfolio and technology overview queries apply across instruments and should never clarify,
	// UNLESS a hardware fault marker is present (fail-closed clarify preservation for repairs).
	if isPortfolioOrOverviewQuery(query) {
		return false, taxonomy.Default.FlowLineNames(), true
	}
	// The shared-platform suppression (spike_19) only holds WITHIN the Arbor flow line — its instruments share
	// the same Windows/UI layer (clock, network, users, logs), so a UI-only question is uniform across them.
	// Gate it on Arbor-flow involvement: a purely off-platform ambiguity (e.g. Maple + Bioanalyzer, which are
	// distinct platforms sharing nothing) must NOT be suppressed. Off-platform tangents alongside Arbor-flow
	// hits are retrieval noise; the shared answer applies to the FSE's Arbor instruments.
	if intersectsArborFlow(found) {
		if !hasHardwareFaultMarker(query) && isSharedPlatformQuestion(hits) {
			return false, taxonomy.Default.FlowLineNames(), true // shared Windows/UI procedure — same across Aspen/Spruce/Ginkgo/Vine
		}
		// Offer the canonical line (all four, complete and in order), not the partial/cross-product subset.
		return true, taxonomy.Default.FlowLineNames(), false
	}
	// Purely off-platform ambiguity: distinct standalone platforms → always clarify with what was retrieved.
	return true, found, false
}

// hasHardwareFaultMarker checks whether a query contains explicit hardware failure codes or symptoms.
// Business Purpose: Prevents suppression of clarification on genuine hardware malfunctions.
// Criticality Level: HIGH (Safety barrier against premature assumptions during repair).
// Interconnections: Called by isPortfolioOrOverviewQuery and clarifyDecision.
func hasHardwareFaultMarker(query string) bool {
	low := strings.ToLower(query)
	faultMarkers := []string{"e-", "error", "arc", "alarm", "warning", "broken", "failed", "leak", "boot", "blank", "beep", "noise", "fuse", "relay"}
	for _, fm := range faultMarkers {
		if strings.Contains(low, fm) {
			return true
		}
	}
	return false
}

// isPortfolioOrOverviewQuery checks if a query asks about cross-instrument portfolio knowledge.
// Business Purpose: Allows direct answers for product line comparisons and technological principles.
// Criticality Level: HIGH.
// Interconnections: Used by clarifyDecision.
func isPortfolioOrOverviewQuery(query string) bool {
	if hasHardwareFaultMarker(query) {
		return false
	}
	low := strings.ToLower(query)
	portfolioKeywords := []string{
		"portfolio", "family", "line", "difference", "differences",
		"compare", "comparison", "electroporation", "transfection", "what is", "what are",
		"overview", "system", "instruments", "assemblies", "consumables",
		"clinical", "cgmp", "viral", "transfer", "volume", "capacity", "processing assembly",
	}
	for _, kw := range portfolioKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return strings.HasPrefix(low, "are ") || strings.HasPrefix(low, "is ") ||
		strings.HasPrefix(low, "does ") || strings.HasPrefix(low, "can ")
}

// sharedPlatformSurfaces are the surface facets whose procedures are uniform across the Arbor flow line (the
// shared Windows-based UI: clock, network, users, logs). A question answered entirely from these needs no
// instrument clarification.
var sharedPlatformSurfaces = map[string]bool{"instrument_ui": true, "windows_os": true}

// applicationScienceRe flags molecular-science / protocol / sample content, which is instrument-SPECIFIC
// application science the surface classifier CANNOT distinguish from a shared UI setting (both fall to the
// instrument_ui default — spike_19 measured 0% affirmative-UI for the genuine settings too, so requiring
// affirmative UI would regress them). A hit mentioning any of these therefore BLOCKS the shared-platform
// suppression: fail-safe toward clarify, so the worst case is the prior clarify behavior, never a wrong mixed
// answer. Deliberately NARROW — avoids "electroporation"/"buffer", which permeate the corpus and would
// false-match UI settings. Validated in spike_19: fired on protocol queries, on none of the shared-UI settings.
var applicationScienceRe = regexp.MustCompile(`(?i)\b(transfect(ion|ed|ing)?|viabilit|pbmc|cd3[4]?\b|car[- ]?t|plasmid|mrna|reagent|primary (t )?cell|processing assembly|cell line|cell type|cargo|payload|nucleofect)`)

// isSharedPlatformQuestion reports whether the retrieved hits describe a shared-platform procedure: NONE of the
// substantive hits are hardware_physical (mechanical procedures differ per instrument) AND the dominant
// substantive surface is a shared platform layer. Figure-caption stubs are skipped — they are retrieval noise,
// not procedures. Conservative by design (validated in spike_19): shared-UI settings scored 0% hardware_physical
// while mechanical + faults scored >=11%, so a zero-hardware gate suppresses the clarify only in the safe case —
// its worst outcome is "still clarifies" (today's behavior), never a wrong mixed answer.
func isSharedPlatformQuestion(hits []Hit) bool {
	surfaceCounts := map[string]int{}
	substantive := 0
	dominant, dominantCount := "", 0
	for _, h := range hits {
		text := strings.TrimSpace(h.Text)
		if text == "" || strings.HasPrefix(text, "Figure from") {
			continue // no body (title-only) or a figure-caption stub — not procedure evidence
		}
		if applicationScienceRe.MatchString(text) {
			return false // application-science / protocol content is instrument-specific → clarify
		}
		s := ingest.ClassifySurface(text)
		if s == "hardware_physical" {
			return false // any mechanical content → the procedure can differ per instrument → clarify
		}
		substantive++
		surfaceCounts[s]++
		if surfaceCounts[s] > dominantCount {
			dominant, dominantCount = s, surfaceCounts[s]
		}
	}
	// Require a STRICT majority shared-platform surface, not a mere plurality: a UI plurality amid scattered
	// non-hardware surfaces (spec_sheet/cli), or a 50/50 split, is weak evidence and should fall through to clarify.
	return substantive > 0 && sharedPlatformSurfaces[dominant] && float64(dominantCount) > 0.5*float64(substantive)
}

// negatedSymptomRe matches a question REPORTING that something does not work — "won't boot", "doesn't power
// on", "no display". hasHardwareFaultMarker keys off nouns (error, alarm, fuse) and misses these entirely.
var negatedSymptomRe = regexp.MustCompile(`(?i)\b(won'?t|will not|wont|doesn'?t|does not|cannot|can'?t|isn'?t|no|not|never)\b[^.?!]{0,24}\b(boot|start|power|turn on|come on|display|screen|respond|work|run|light)\b`)

// otherSymptomRe matches malfunction words the noun list does not carry.
var otherSymptomRe = regexp.MustCompile(`(?i)\b(dead|frozen|freez(e|es|ing)|hang(s|ing)?|crash(es|ed|ing)?|stuck|unresponsive|smoke|burning|smell)\b`)

// faultSymptom reports whether a question is describing a MALFUNCTION, which is when the diagnostic
// follow-ups are worth asking.
//
// Deliberately NOT a widening of hasHardwareFaultMarker, which also gates retrieval priming (primer.go) and
// the shared-platform suppression (clarifyDecision). Broadening it there would change which questions
// clarify at all; this only changes which follow-ups a clarify ASKS, so it is kept separate and its blast
// radius is one template.
func faultSymptom(query string) bool {
	return hasHardwareFaultMarker(query) || negatedSymptomRe.MatchString(query) || otherSymptomRe.MatchString(query)
}

// clarifyQuestions builds the templated follow-ups. The first question always offers the specific instruments
// retrieval found. The fault-diagnosis prompts are added only when the QUESTION is about a fault.
//
// They used to be added to every procedural clarify, which meant the subject of the question was never
// consulted. Asked how to avoid sample displacement on a high-energy protocol, the gate replied "Which
// instrument is this?" and then "Any error codes or alerts on the screen? What are you seeing — no display,
// no power, stuck at boot? Did anything change recently (a software upgrade, a CMOS/battery swap, a move)?"
// None of that is answerable about a protocol, and being asked it suggests the question was not read.
//
// A clarify with nothing apt to add asks only the instrument, which is what document_qa has always done.
// Three irrelevant prompts are worse than one relevant one.
func clarifyQuestions(style, query string, instruments []string) []string {
	qs := []string{"Which instrument is this — " + strings.Join(instruments, ", ") + "?"}
	if style != "document_qa" && faultSymptom(query) {
		qs = append(qs,
			"Any error codes or alerts on the screen?",
			"What are you seeing — no display, no power, stuck at boot, or something else?",
			"Did anything change recently (a software upgrade, a CMOS/battery swap, a move)?",
		)
	}
	return qs
}

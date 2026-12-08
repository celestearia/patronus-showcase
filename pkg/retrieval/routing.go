// Intent → retrieval/grounding policy routing (spike 12 intent router). Maps a classified PromptIntent to
// the pkg/rag QueryMode that scopes retrieval and sets the grounding policy. This is the single source of
// routing truth, shared by the gateway (pkg/gorag) and the CLI (cmd/rag).
//
// BUSINESS PURPOSE: fix the procedural-only answer path — document questions reach documents, case
// questions reach cases, and prose drafting bypasses the grounding gate (marked "Drafted"). Was: retrieval
// scoped to cases-only unless the user manually toggled Deep Search, which starved document Q&A.
// CRITICALITY: HIGH (routes the safety-critical answer path). Depends on pkg/rag (QueryMode).
package retrieval

import "patronus/pkg/rag"

// ModeForIntent maps a classified intent to its retrieval scope + grounding policy. Deep Search is a user
// override that widens ANY scope to the whole corpus (never narrows it, and never re-enables grounding for
// prose). Grounding floors: procedural/case keep the strict 0.4; document_qa relaxes to 0.3 because
// paraphrased multi-section summaries have lower lexical overlap and would false-refuse at 0.4.
func ModeForIntent(intent PromptIntent, deepSearch bool) rag.QueryMode {
	var m rag.QueryMode
	switch intent {
	case IntentDocumentQA:
		// Whole corpus: a hard docs-only filter starves a doc-shaped question whose answer lives in a case
		// (and vice-versa) — the mirror of the original cases-only bug. Intent still drives the relaxed
		// grounding floor + the document-synthesis envelope; RRF+MMR surface the authoritative source.
		// No per-intent context budget here: spike_29 §9.1 measured that setting one is a NO-OP (rag's textK is
		// max(k, budget), a FLOOR — it cannot trim below the request k), and adaptive per-query k already exists
		// upstream in the reflex pulse (TargetK 5/8), which has more signal than a static per-intent constant.
		m = rag.QueryMode{Scope: "", GroundingFloor: 0.3}
	case IntentCaseQuery:
		// Whole corpus for the same reason (a "case handling process" question is answered by an SOP, not a
		// case row); a case-NUMBER query still surfaces the case via the lexical rescue + exact-code promotion.
		m = rag.QueryMode{Scope: "", GroundingFloor: 0.4}
	case IntentProseGeneration:
		m = rag.QueryMode{Scope: "", BypassGrounding: true}
	case IntentEmailDraft:
		// Grounded drafting: whole corpus so a case number in the message surfaces its case (via the lexical
		// rescue + exact-code promotion in rag.go), but BYPASS the grounding gate — an email's greeting and
		// sign-off boilerplate has near-zero lexical overlap and would false-refuse. The email persona is told
		// to weave the retrieved case facts in. AttachFigures: carry the topic document's screenshots so the
		// draft can attach the relevant images (rendered on the email card, not inline).
		m = rag.QueryMode{Scope: "", BypassGrounding: true, AttachFigures: true}
	default: // procedural — the widest safe scope
		m = rag.QueryMode{Scope: "", GroundingFloor: 0.4, ContextFn: multiPathContextFn}
	}
	m.PromptStyle = string(intent) // selects the per-intent LLM envelope
	// Clarify only where an instrument matters and the user might have omitted it: procedural (a fault) and
	// document_qa (which instrument's docs). Prose is drafting; a case already targets a specific subject.
	m.Clarifiable = intent == IntentProcedural || intent == IntentDocumentQA
	if deepSearch {
		m.Scope = ""
	}
	return m
}

// ModeForQuery classifies a query and returns its routed QueryMode — the one call the answer path makes.
func ModeForQuery(query string, deepSearch bool) rag.QueryMode {
	return ModeForIntent(ClassifyPromptIntent(query), deepSearch)
}

// multiPathMinRatio drops a surface path whose best hit is under this fraction of the top hit's relevance —
// keeps the option set tight (only genuinely competitive alternatives).
const multiPathMinRatio = 0.4

// multiPathContextFn clusters the retrieved hits into ranked surface-facet paths and renders them as the
// generation context, but ONLY when there is a genuine second path (>=2 distinct surfaces). A single-surface
// result falls back to the flat base context — no point framing one path as "the path of least resistance".
func multiPathContextFn(query string, hits []rag.Hit, base string) string {
	mp := Resolve(query, hits, multiPathMinRatio)
	if mp.Primary == nil || len(mp.Alternatives) == 0 {
		return base
	}
	return MultiPathContext(mp)
}

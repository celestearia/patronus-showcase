// Primer promotion — grounded lookup for portfolio / platform / cross-instrument questions.
//
// BUSINESS PURPOSE: the curated product-portfolio & electroporation-technology primer (DOC-000) holds
// the authoritative answer to "what is the Arbor platform", "difference between Aspen and Spruce", "how does flow
// electroporation work" — but its high-level overview prose embeds FAR from a user's "what is / difference
// between" phrasing, so dense + BM25 never surface it (measured: ABSENT from the top-50 for "difference between
// Aspen and Spruce"; rank ~7 for "what is the Arbor platform", below the k=8 generation set). The query then
// soft-refuses ("I do not have that information") even though the answer lives in the corpus. This promotes the
// primer's own most-relevant chunks into the retrieved set for exactly those queries — "better LOOKUP, not
// injected knowledge" (ADR-0002): the answer stays grounded and cited. Spike 25 added the primer + a clarify
// suppression but never wired it into retrieval; this closes that gap.
// CRITICALITY: MED (recall for conceptual/portfolio queries; a no-op for every other intent and for a snapshot
// without the primer). DEPENDS ON: cosine (retriever.go), Store.Rows, hasHardwareFaultMarker (clarify.go).
package rag

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"patronus/pkg/deployment"
)

// primerDocIDPrefix identifies the DOC-000 primer by its stable, deliberate "000" numbering (the foundational,
// first document). A snapshot lacking it (e.g. the separate email corpus) degrades to a graceful no-op.
const primerDocIDPrefix = "doc:doc-000-"

// maxPrimerPromote caps how many primer chunks lead the context: the product-lineup chunk plus at most one
// detail chunk. document_qa retrieves k>=8, so this never crowds out the supporting manual/spec hits.
const maxPrimerPromote = 2

// The instrument matcher lives in condense.go (instrumentNameRe), built from the taxonomy. This file used
// to declare its own copy of the same pattern.

// portfolioTermRe matches explicit portfolio / platform / foundational-technology vocabulary the primer owns.
// Deliberately NARROW — unlike clarify.isPortfolioOrOverviewQuery, which also fires on generic "system" /
// "line" / "volume" / "transfer" and a bare "is/does/can" prefix. Those false positives are harmless for
// SUPPRESSING a clarify prompt, but would inject overview prose into an unrelated maintenance question if they
// drove PROMOTION (e.g. "can I clean the fluidic lines with IPA" → "line" + "can " → wrong).
//
// The product family's NAME ("<family> platform", "<family> instruments") comes from the deployment vocabulary,
// quoted, so this file names no product line.
var portfolioTermRe = regexp.MustCompile(`(?i)\b(portfolio|product\s+(family|line)|instrument\s+family|` +
	regexp.QuoteMeta(familyWord) + `\s+(family|line|platform|instruments?)|the\s+platform|flow\s+electroporation|` +
	`static\s+(vs\.?|versus)\s+flow|electroporation\s+(technology|principles?|fundamentals?))\b`)

// familyWord is the product family's name as it appears in a lowercased query ("arbor").
var familyWord = strings.ToLower(deployment.Default.ProductFamily.Name)

// comparativeCueRe matches a definitional / comparative cue. On its own it is NOT portfolio-specific (a query
// can compare error codes) — it counts only alongside an instrument name or the product family's name.
var comparativeCueRe = regexp.MustCompile(`(?i)\b(what\s+(is|are)|difference|differ|compare|comparison|versus|vs\.?|overview\s+of)\b`)

// isPortfolioPromotionQuery reports whether a query is a portfolio / platform / cross-instrument question the
// DOC-000 primer answers — the TIGHT trigger for promotion. A hardware-fault query is never one. Pure.
func isPortfolioPromotionQuery(query string) bool {
	if hasHardwareFaultMarker(query) {
		return false
	}
	low := strings.ToLower(query)
	if portfolioTermRe.MatchString(low) {
		return true
	}
	distinct := map[string]bool{}
	for _, m := range instrumentNameRe.FindAllString(low, -1) {
		distinct[m] = true
	}
	if len(distinct) >= 2 { // a cross-instrument comparison
		return true
	}
	// One instrument (or the family's name) plus a definitional/comparative cue: "what is the Aspen", "Spruce vs …".
	return (len(distinct) == 1 || strings.Contains(low, familyWord)) && comparativeCueRe.MatchString(low)
}

// portfolioPromotionApplies gates promotion on BOTH the document_qa intent (never procedural/case — those want
// the manual or the case, not the primer) and the tight portfolio detector.
func portfolioPromotionApplies(query, promptStyle string) bool {
	return promptStyle == "document_qa" && isPortfolioPromotionQuery(query)
}

// promotePrimerChunks moves the DOC-000 primer's most query-relevant chunks to the FRONT of the selected hits,
// so a portfolio/platform/comparative answer is grounded in the authoritative primer that dense+BM25 could not
// surface. It ranks the primer's OWN chunks by cosine to the query (a handful of dot products), prepends up to
// maxPrimerPromote, de-duplicated, capped at k — the same shape as promoteExactCodeMatches. No primer in the
// snapshot → no-op.
func promotePrimerChunks(qv []float64, store *Store, hits []Hit, k int) []Hit {
	if store == nil || len(qv) == 0 {
		return hits
	}
	type scored struct {
		h Hit
		d float64
	}
	var prim []scored
	for _, r := range store.Rows {
		if r.Source == "document.figure" || len(r.Vector) == 0 || !strings.HasPrefix(r.DocID, primerDocIDPrefix) {
			continue
		}
		prim = append(prim, scored{r, 1.0 - cosine(qv, r.Vector)})
	}
	if len(prim) == 0 {
		return hits // primer absent from this snapshot — graceful no-op
	}
	slices.SortStableFunc(prim, func(a, b scored) int { return cmp.Compare(a.d, b.d) }) // nearest first
	if len(prim) > maxPrimerPromote {
		prim = prim[:maxPrimerPromote]
	}
	seen := make(map[string]bool, len(hits)+len(prim))
	out := make([]Hit, 0, len(hits)+len(prim))
	for _, p := range prim {
		if !seen[p.h.ID] {
			out = append(out, p.h)
			seen[p.h.ID] = true
		}
	}
	for _, h := range hits {
		if !seen[h.ID] {
			out = append(out, h)
			seen[h.ID] = true
		}
	}
	if len(out) > k {
		out = out[:k]
	}
	return out
}

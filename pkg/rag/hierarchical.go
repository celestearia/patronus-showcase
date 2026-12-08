// Hierarchical retrieval — Stage 1 (spike 16, validated: fused top-5 recall 0.82 -> 1.73).
//
// BUSINESS PURPOSE: the goal-vs-procedure gap buries a procedure chunk at dense rank 300-500+ in the whole
// corpus (1 of 5,602), out of any rerankable pool. Routing to the few documents whose BEST chunk is nearest
// the query first, then pooling only those docs' chunks, puts the buried chunk into a small pool at rank ~8 —
// within reach of the Stage-2 cross-encoder, which then lifts it into the top-5. Neither stage helps alone
// (routing inherits the same dense signal; the flat reranker can't reach rank 400) — the value is the pair.
// CRITICALITY: MED (retrieval recall for goal-phrased procedural queries; off unless enabled). Pure over Hits.
package rag

import (
	"cmp"
	"slices"
	"strings"

	"patronus/pkg/source"
)

// hierMaxFigures caps how many figure chunks the hierarchical path attaches to a reranked answer.
const hierMaxFigures = 4

// figureMaxDistance is a LOOSE cosine-distance backstop for attaching a same-document figure — it drops only
// clearly-unrelated figures (cover pages, unrelated sections), NOT a fine relevance filter. Recalibrated for
// qwen3-embedding:0.6b (was 0.45, tuned for bge-m3). CAVEAT — measured on this corpus, qwen3 collapses the
// separation the old floor relied on: relevant figures range 0.245–0.331 (UI screenshots) up to 0.506–0.556
// (hardware photos, e.g. the CMOS battery), while genuinely off-topic figures overlap that same band
// (upgrade-doc shots on a clock query sit 0.358–0.553). So NO absolute value cleanly splits relevant from
// off-topic under qwen3 — 0.45 silently dropped the CMOS hardware photos (the "images disappeared" regression),
// and any value high enough to keep them also admits some off-topic ones. Relevance is therefore carried by the
// same-document restriction + the correct primary doc (WithNearestFigures, which now skips figure-less cases),
// with this floor only pruning the far tail (a doc's cover/general figures sit ≥ 0.63). A robust per-figure
// relevance signal (caption rerank / VLM check) is a separate effort.
const figureMaxDistance = 0.60

// RerankFn reorders a candidate pool best-first (Stage 2). Injected by the caller (gorag) so pkg/rag stays free
// of HTTP/model dependencies — the same seam as QueryMode.ContextFn. A nil RerankFn, or one returning an error,
// leaves the pool order unchanged (fail-open on the ranking; the pool is already dense-sorted).
type RerankFn func(query string, pool []Hit) ([]Hit, error)

// figureChunkIndex extracts the numeric index from a figure chunk ID (e.g. "doc:abc#fig12" -> 12).
// Returns -1 if no "#fig" marker is found.
func figureChunkIndex(id string) int {
	idx := strings.LastIndex(id, "#fig")
	if idx < 0 {
		return -1
	}
	n := 0
	for i := idx + 4; i < len(id); i++ {
		b := id[i]
		if b < '0' || b > '9' {
			return -1
		}
		n = n*10 + int(b-'0')
	}
	return n
}

// RouteAndPool is Stage 1: from a DEEP dense result (nearest-first, Distance populated), route to the topDocs
// documents with the nearest best chunk (max-pool over each doc's chunks), then return those docs' chunks,
// nearest-first, capped at poolSize — the small candidate set Stage 2 reranks. Returns nil for an empty input
// or non-positive bounds. Stable: ties in a doc's best distance keep dense (≈ rank) order.
func RouteAndPool(dense []Hit, topDocs, poolSize int) []Hit {
	if len(dense) == 0 || topDocs <= 0 || poolSize <= 0 {
		return nil
	}
	best := map[string]float64{} // doc_id -> its nearest chunk's distance
	order := make([]string, 0)   // docs in first-seen order (dense is nearest-first, so ≈ doc rank)
	for _, h := range dense {
		if d, seen := best[h.DocID]; !seen {
			best[h.DocID] = h.Distance
			order = append(order, h.DocID)
		} else if h.Distance < d {
			best[h.DocID] = h.Distance
		}
	}
	slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(best[a], best[b]) })
	if len(order) > topDocs {
		order = order[:topDocs]
	}
	keep := make(map[string]bool, len(order))
	for _, d := range order {
		keep[d] = true
	}
	pool := make([]Hit, 0, poolSize)
	for _, h := range dense { // dense is already nearest-first -> pool preserves that order
		if keep[h.DocID] {
			pool = append(pool, h)
			if len(pool) == poolSize {
				break
			}
		}
	}
	return pool
}

// hierLexicalSlots caps how many top BM25 (lexical) chunks are blended into the rerank pool ahead of the
// dense-routed ones — enough to rescue a distinctive-term procedure that dense routing dropped, without letting
// lexical matches crowd out dense recall.
const hierLexicalSlots = 10

// BlendLexical puts the top BM25 TEXT hits at the FRONT of the rerank pool, then the dense-routed pool, deduped
// and capped at poolSize. Dense routing alone (top-N docs by cosine) misses a procedure whose DOCUMENT BM25
// nails but dense ranks low ("CMOS battery replacement" — a distinctive term dense under-weights), so the
// Stage-2 cross-encoder never sees it and the query soft-refuses even though the normal (RRF-fused) path answers.
// Blending the lexical leg in lets the reranker arbitrate dense-recall vs lexical-recall candidates. FRONT
// placement matters when the rerank worker is DOWN: Rerank then falls back to pool order, so a lexical candidate
// must already lead to reach generation. Figures are never blended (reranking is text-only).
func BlendLexical(bm25Hits, dense []Hit, poolSize int) []Hit {
	if poolSize <= 0 {
		return dense
	}
	out := make([]Hit, 0, poolSize)
	seen := make(map[string]bool, poolSize)
	add := func(h Hit) bool {
		if len(out) >= poolSize || seen[h.ID] || h.Source == "document.figure" {
			return false
		}
		out = append(out, h)
		seen[h.ID] = true
		return true
	}
	lex := 0
	for _, h := range bm25Hits { // lexical-strong first: survive the cap and lead the worker-down fallback
		if lex >= hierLexicalSlots {
			break
		}
		if add(h) {
			lex++
		}
	}
	for _, h := range dense { // then dense-routed breadth
		add(h)
	}
	return out
}

// Rerank applies Stage 2 to a routed pool and returns the top-k, falling back to the pool's own (dense) order
// when rerank is nil or errors — so an unavailable reranker degrades to routed-only retrieval, never a failure.
func Rerank(query string, pool []Hit, rerank RerankFn, k int) []Hit {
	out := pool
	if rerank != nil {
		if reordered, err := rerank(query, pool); err == nil && len(reordered) > 0 {
			out = reordered
		}
	}
	if len(out) > k {
		out = out[:k]
	}
	return out
}

// MergeRerankDense builds the generation hit set as rerank PRECISION + dense BREADTH: the first half comes from
// the reranked order (the best procedure chunk, which is the whole point of Stage 2), the rest fills from the
// dense-nearest order (deduped). Reason: the reranker collapses a query onto its single best method, but a dense
// leg that already ranks a second method high (e.g. the clock's NTP sync at dense rank 7) must survive so the
// answer can still propose the alternative — MMR can't rescue it because the two methods are vector-similar.
func MergeRerankDense(reranked, dense []Hit, k int) []Hit {
	out := make([]Hit, 0, k)
	seen := make(map[string]bool)
	add := func(src []Hit, limit int) {
		n := 0
		for _, h := range src {
			if n >= limit || len(out) >= k {
				break
			}
			if seen[h.ID] {
				continue
			}
			seen[h.ID] = true
			out = append(out, h)
			n++
		}
	}
	add(reranked, (k+1)/2) // rerank top-half (precision)
	add(dense, k)          // fill the rest from the dense-nearest (breadth / alternative methods)
	return out
}

// WithNearestFigures appends up to maxFigures document.figure chunks to the reranked TEXT hits.
// It selects the most relevant document's figures, limits to maxFigures, and sorts them in
// sequential document order (ascending page/chunk index) so multi-step procedures appear in the
// correct chronological sequence without step compression.
// figuresForDoc collects up to maxFigures figures of docID from the dense pool that sit inside the
// relevance floor, skipping images already shown. Accepted images are marked in `seen` so a later
// candidate document cannot re-offer the same picture.
func figuresForDoc(dense []Hit, docID string, maxFigures int, seen map[string]bool) []Hit {
	var out []Hit
	for _, h := range dense {
		if len(out) >= maxFigures {
			break
		}
		if h.Source != "document.figure" || h.DocID != docID {
			continue // one document donates the figures — never a mix
		}
		if h.Distance > figureMaxDistance {
			continue // relevance floor: too far from the query is off-topic even within the primary doc
		}
		img := strings.TrimSpace(h.Image)
		if img == "" || seen[img] {
			continue
		}
		seen[img] = true
		out = append(out, h)
	}
	return out
}

func WithNearestFigures(textHits []Hit, dense []Hit, maxFigures int) []Hit {
	out := textHits
	if len(textHits) == 0 || maxFigures <= 0 {
		return out
	}
	// Primary document = the doc of the TOP reranked text hit — the manual the answer leads with and is about.
	// NOT "most text hits": a tangential manual can contribute MORE retrieved chunks than the one the answer is
	// actually grounded in (a Calibration manual out-hitting the Operating manual on a clock question), and it
	// would then donate its figures — the wrong-doc "random image" symptom. The top reranked hit is the single
	// best signal of what the answer is about — EXCEPT a Salesforce case (sfcase:) owns no figure chunks (figures
	// live only in doc: manuals) and frequently ranks #1 on a troubleshooting query (the prompt overlaps the
	// customer's problem description), so keying figures off it silently drops EVERY manual figure (the reported
	// "images disappeared" regression). Skip past cases to the first manual among the text hits.
	seen := make(map[string]bool) // images already present, to dedupe
	for _, h := range textHits {
		if img := strings.TrimSpace(h.Image); img != "" {
			seen[img] = true
		}
	}

	// Primary document = the first non-case text hit. A CASE owns no figure chunks and often ranks #1 on a
	// troubleshooting query, so keying off it drops every manual figure. The question is about the KIND of
	// hit, not about Salesforce: a Zendesk, Zammad or GLPI ticket owns no figures either, so the registry is
	// asked rather than a vendor prefix matched (see pkg/source).
	primary := ""
	for _, h := range textHits {
		if !source.IsCaseDocID(h.DocID) {
			primary = h.DocID
			break
		}
	}
	if primary == "" {
		return out // case-only answer → show none
	}

	candidates := figuresForDoc(dense, primary, maxFigures, seen)

	// FALL THROUGH ONLY IF THE PRIMARY DOCUMENT DONATES NOTHING *AND* IS NOT WHAT THE ANSWER IS ABOUT.
	//
	// "A missing figure beats a wrong one" still holds: when the primary genuinely owns the answer, an
	// absence of near figures means show none — a tangential manual must never donate (the "random image"
	// symptom). But a document can lead the ranking on ONE chunk while the answer is grounded elsewhere,
	// and then the absence is an artefact of ranking rather than a fact about the answer.
	//
	// MEASURED (the reported "no images" regression): on "procedure for swapping the CMOS battery on an
	// Aspen" the pool put QA-30 "Managing a Salesforce Case" first among documents on a SINGLE text hit.
	// QA-30 owns 98 figures but its nearest sits at 0.684, outside the floor, so selection dead-ended —
	// while the instruction sheet, contributing TWO text hits, had 24 figures inside it.
	//
	// So the test is dominance, not mere presence: fall through only to a document the answer draws on
	// MORE than the primary. Where the primary dominates (the invariant case: primary 2 hits, secondary 1)
	// nothing is borrowed and the answer still shows no figure.
	if len(candidates) == 0 {
		hitsPerDoc := map[string]int{}
		for _, h := range textHits {
			if !source.IsCaseDocID(h.DocID) {
				hitsPerDoc[h.DocID]++
			}
		}
		for _, h := range textHits { // rank order, so the best-supported alternative wins
			if h.DocID == primary || source.IsCaseDocID(h.DocID) {
				continue
			}
			if hitsPerDoc[h.DocID] <= hitsPerDoc[primary] {
				continue // not better supported than the primary — borrowing here is the wrong-doc bug
			}
			if c := figuresForDoc(dense, h.DocID, maxFigures, seen); len(c) > 0 {
				candidates = c
				break
			}
		}
	}
	if len(candidates) == 0 {
		return out // nothing near the query in any better-supported document — a missing figure beats a wrong one
	}

	// Sort candidate figures by document sequential index so that Step 1 comes before Step 2.
	slices.SortStableFunc(candidates, func(a, b Hit) int {
		idxA := figureChunkIndex(a.ID)
		idxB := figureChunkIndex(b.ID)
		if idxA >= 0 && idxB >= 0 && idxA != idxB {
			return cmp.Compare(idxA, idxB)
		}
		return 0
	})

	return append(out, candidates...)
}

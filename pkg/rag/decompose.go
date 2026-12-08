// Entity-balanced retrieval — grounded lookup for cross-instrument comparison questions.
//
// BUSINESS PURPOSE: a comparison question ("what is the difference between the Aspen and Spruce") is embedded as ONE
// query vector, and that averaged vector pulls the better-documented side (the Aspen) plus the DOC-000 primer and
// crowds the other side (the Spruce) out of the top-k — even though the corpus holds a full Arbor Spruce manual (274
// chunks). The model is then handed only one side and correctly refuses for want of the other ("the context
// does not contain the Spruce"), so an answerable question looks like a knowledge gap. Measured: a Spruce-only query
// retrieves and answers from the Spruce manual perfectly; only the *comparison* fails. This surfaces each named
// instrument's own chunks with a focused per-entity retrieval and promotes them into the context, so the model
// can synthesise a grounded comparison from facts that are all present. "Better LOOKUP, not injected knowledge"
// (ADR-0002): it only reorders what retrieval can already reach — it injects nothing and is a no-op when a named
// instrument has no chunk of its own in the corpus.
// CRITICALITY: MED (recall for cross-instrument comparisons; a no-op for single-instrument and instrument-free
// queries). DEPENDS ON: Store.DenseSearch (scope-respecting), cosine, the taxonomy matcher (condense.go).
package rag

import (
	"context"
	"strings"
)

// perEntityQuota caps how many of each named instrument's own chunks are promoted into a cross-instrument
// comparison. Small by design: with two instruments plus the DOC-000 primer's two chunks this is 2 + 2 + 2 = 6
// of a k>=8 context, leaving room for the fused hits — enough to describe each side without crowding them out.
const perEntityQuota = 2

// entityCandidatePool is how many dense candidates to scan per entity for one that actually mentions it. Small:
// a focused single-entity vector ranks that instrument's own chunks at the very top, so the mention is near.
const entityCandidatePool = 20

// comparisonEntities returns the DISTINCT Arbor instrument names in a cross-instrument comparison (2+ named),
// canonicalised (aspen -> Aspen) in first-seen order; nil for a single-instrument or instrument-free query.
// Matching and casing both come from the taxonomy (instrumentNameRe / canonicalInstrument, condense.go). Pure.
func comparisonEntities(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range instrumentNameRe.FindAllString(strings.ToLower(query), -1) {
		name := canonicalInstrument(m)
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// entityFocusQuery builds a single-entity search query from a comparison question by dropping every instrument
// name and anchoring on the kept one, so its embedding pulls that instrument's own chunks instead of the
// averaged vector a two-instrument question produces. Keeps the question's intent words ("difference between").
// Pure.
func entityFocusQuery(question, keep string) string {
	stripped := instrumentNameRe.ReplaceAllString(question, " ")
	return strings.Join(strings.Fields(keep+" "+stripped), " ")
}

// promoteEntityBalance guarantees each instrument named in a cross-instrument comparison contributes its own
// chunks to the retrieved context. For each entity it runs a focused, scope-respecting dense search, keeps only
// text chunks that actually mention that instrument (the balance guard — a focused vector can still rank the
// better-documented side high), and round-robin promotes the top perEntityQuota per entity to the FRONT of the
// hits (deduped, capped at k) — the same post-selection promotion shape as promotePrimerChunks. It is a no-op
// for fewer than two entities, a nil store/embedder, an entity with no mentioning chunk, or an embed error
// (fail-open: skip that entity, keep the rest). Grounded lookup — surfaces only chunks retrieval can reach.
func promoteEntityBalance(ctx context.Context, store *Store, emb Embedder, question string, entities []string, hits []Hit, k int, scope string) []Hit {
	if store == nil || emb == nil || len(entities) < 2 {
		return hits
	}
	picks := make([][]Hit, len(entities))
	for i, e := range entities {
		fv, err := emb.Embed(ctx, entityFocusQuery(question, e))
		if err != nil || len(fv) == 0 {
			continue // fail-open: skip this entity, keep the others
		}
		needle := strings.ToLower(e)
		for _, h := range store.DenseSearch(fv, entityCandidatePool, scope) {
			if h.Source == "document.figure" {
				continue // comparisons are answered in prose; figures are attached separately
			}
			if !strings.Contains(strings.ToLower(h.Text), needle) && !strings.Contains(strings.ToLower(h.Title), needle) {
				continue // must actually be about THIS instrument
			}
			picks[i] = append(picks[i], h)
			if len(picks[i]) >= perEntityQuota {
				break
			}
		}
	}
	// Round-robin interleave so every entity gets its top chunk before any gets its second — fair under the k-cap
	// even for a 3- or 4-way comparison. Dedup against the existing hits and across entities (a chunk that names
	// both instruments is promoted once).
	seen := make(map[string]bool, len(hits)+len(entities)*perEntityQuota)
	out := make([]Hit, 0, len(hits)+len(entities)*perEntityQuota)
	for round := 0; round < perEntityQuota; round++ {
		for i := range picks {
			if round < len(picks[i]) {
				if h := picks[i][round]; !seen[h.ID] {
					out = append(out, h)
					seen[h.ID] = true
				}
			}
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

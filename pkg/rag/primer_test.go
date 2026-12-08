package rag

import (
	"testing"
)

// The tight portfolio detector must FIRE on portfolio/platform/cross-instrument questions and stay SILENT on
// procedural, maintenance, case, and code queries — the false positives that would inject overview prose into
// an unrelated answer (the reason clarify.isPortfolioOrOverviewQuery is unsafe to reuse for promotion).
func TestIsPortfolioPromotionQuery(t *testing.T) {
	fire := []string{
		"what is the Arbor platform",
		"what is the difference between the Aspen and Spruce",
		"Are Aspen, Spruce, Ginkgo, and Vine all Arbor instruments?",
		"compare the Ginkgo and Vine",
		"how does flow electroporation work",
		"give me an overview of the Acme product portfolio",
		"static vs flow electroporation",
		"what is the Aspen", // one instrument + definitional cue
	}
	silent := []string{
		"can I clean the fluidic lines with IPA",             // "line" + "can " tricks the clarify detector — must NOT fire here
		"how do I set the clock on the Ginkgo",               // procedural, single instrument, no cue
		"what is the difference between error 104 and 105",   // codes, no instrument/arbor
		"the Ginkgo screen is black after a software update", // fault marker
		"reset the Arbor password",                           // "arbor" but no comparative/definitional cue
		"increase the processing volume on the run",          // generic words the clarify detector over-matches
		"transfer the logs to a USB drive",                   // "transfer" — clarify over-matches, must not here
	}
	for _, q := range fire {
		if !isPortfolioPromotionQuery(q) {
			t.Errorf("expected portfolio promotion to FIRE on %q", q)
		}
	}
	for _, q := range silent {
		if isPortfolioPromotionQuery(q) {
			t.Errorf("expected portfolio promotion to stay SILENT on %q", q)
		}
	}
}

// Promotion is gated on the document_qa intent as well as the detector: a portfolio-shaped query routed as
// procedural (or any non-document_qa style) must NOT promote the primer.
func TestPortfolioPromotionApplies_IntentGate(t *testing.T) {
	q := "what is the difference between the Aspen and Spruce"
	if !portfolioPromotionApplies(q, "document_qa") {
		t.Errorf("document_qa portfolio query should apply")
	}
	for _, style := range []string{"procedural", "case_query", "prose_generation", "email_draft", ""} {
		if portfolioPromotionApplies(q, style) {
			t.Errorf("style %q must NOT apply primer promotion", style)
		}
	}
}

// promotePrimerChunks ranks the primer's OWN chunks by cosine to the query, prepends up to maxPrimerPromote
// (deduped, capped at k), and is a no-op when the snapshot has no primer.
func TestPromotePrimerChunks(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "doc:doc-000-primer#0", DocID: "doc:doc-000-primer", Source: "document", Text: "platform overview", Vector: []float64{1, 0}},
		{ID: "doc:doc-000-primer#1", DocID: "doc:doc-000-primer", Source: "document", Text: "static vs flow", Vector: []float64{0, 1}},
		{ID: "doc:doc-000-primer#fig0", DocID: "doc:doc-000-primer", Source: "document.figure", Text: "fig", Vector: []float64{1, 0}},
		{ID: "maunal#0", DocID: "doc:manual", Source: "document", Text: "clock steps", Vector: []float64{1, 0}},
	}}
	// qv aligned with primer#0 -> it is the nearest primer chunk and must lead.
	hits := []Hit{{ID: "maunal#0"}, {ID: "x#0"}}
	out := promotePrimerChunks([]float64{1, 0}, store, hits, 8)
	if len(out) == 0 || out[0].ID != "doc:doc-000-primer#0" {
		t.Fatalf("nearest primer chunk must lead, got %v", idsOf(out))
	}
	// The figure chunk is never promoted (portfolio answers are prose).
	for _, h := range out {
		if h.ID == "doc:doc-000-primer#fig0" {
			t.Errorf("primer figure must not be promoted, got %v", idsOf(out))
		}
	}
	// At most maxPrimerPromote primer chunks.
	nPrim := 0
	for _, h := range out {
		if h.DocID == "doc:doc-000-primer" {
			nPrim++
		}
	}
	if nPrim > maxPrimerPromote {
		t.Errorf("promoted %d primer chunks, cap is %d", nPrim, maxPrimerPromote)
	}
	// Dedup: a primer chunk already present in hits must not double.
	dup := promotePrimerChunks([]float64{1, 0}, store, []Hit{{ID: "doc:doc-000-primer#0", DocID: "doc:doc-000-primer"}}, 8)
	seen := 0
	for _, h := range dup {
		if h.ID == "doc:doc-000-primer#0" {
			seen++
		}
	}
	if seen != 1 {
		t.Errorf("primer#0 must appear exactly once (dedup), got %d in %v", seen, idsOf(dup))
	}
	// Cap at k.
	capped := promotePrimerChunks([]float64{1, 0}, store, []Hit{{ID: "a"}, {ID: "b"}, {ID: "c"}}, 3)
	if len(capped) != 3 {
		t.Errorf("output must be capped at k=3, got %d", len(capped))
	}
	// No-op when the snapshot has no primer.
	noPrimer := &Store{Rows: []Hit{{ID: "manual#0", DocID: "doc:manual", Source: "document", Vector: []float64{1, 0}}}}
	base := []Hit{{ID: "manual#0"}, {ID: "y"}}
	got := promotePrimerChunks([]float64{1, 0}, noPrimer, base, 8)
	if len(got) != len(base) || got[0].ID != "manual#0" {
		t.Errorf("no-primer snapshot must be a no-op, got %v", idsOf(got))
	}
}

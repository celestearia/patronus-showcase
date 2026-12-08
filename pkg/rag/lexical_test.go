package rag

import (
	"context"
	"fmt"
	"testing"
)

func TestHasLexicalRescue(t *testing.T) {
	caseHit := Hit{Title: "Case 00003374: boot fault", Text: "resolution notes", CaseNumber: "00003374"}
	errHit := Hit{Text: "Clear alert E-402 by reseating the board."}
	cases := []struct {
		query string
		hits  []Hit
		want  bool
	}{
		{"what happened in case 00003374", []Hit{caseHit}, true}, // 8-digit case number, matched
		{"what happened in case 00003374", []Hit{errHit}, false}, // code present but no chunk carries it
		{"how do I reset the clock", []Hit{caseHit}, false},      // no code in the query
		{"clear error E-402", []Hit{errHit}, true},               // letter-code, matched
		{"clear error E-402", []Hit{caseHit}, false},             // code present, not in the hit
		{"", nil, false}, // degenerate
		{"turn it off 12 times", []Hit{{Text: "12 times"}}, false}, // bare 2-digit is not a code signal
	}
	for _, c := range cases {
		if got := hasLexicalRescue(c.query, c.hits); got != c.want {
			t.Errorf("hasLexicalRescue(%q) = %v, want %v", c.query, got, c.want)
		}
	}
}

// A lexical-exact code query whose dense hits are all far (past the gate) is RESCUED when BM25 matched the
// code; the same dense-far query WITHOUT a code still refuses. Grounding still runs after generation.
func TestAnswer_LexicalRescue(t *testing.T) {
	qv := []float64{1, 0}       // query vector...
	chunkVec := []float64{0, 1} // ...orthogonal to the chunk -> cosine 0 -> distance 1.0 > 0.45 (gate refuses)
	store := &Store{Rows: []Hit{{
		ID: "c1", Source: "salesforce.case", Title: "Case 00003374: boot fault", CaseNumber: "00003374",
		Text: "The Ginkgo would not boot. Case 00003374 resolution: reseat the SBC board.", Vector: chunkVec,
	}}}
	bm25 := NewBM25(store.Rows)
	emb := fakeEmb{v: qv}
	gen := fakeGen{out: "Case 00003374: reseat the SBC board to clear the boot fault."}
	ctx := context.Background()
	mode := QueryMode{Scope: "salesforce.case", GroundingFloor: 0.4}

	noCode, err := Answer(ctx, store, bm25, emb, gen, "how do I fix a boot problem", 5, mode)
	if err != nil {
		t.Fatal(err)
	}
	if !noCode.Refused {
		t.Errorf("a dense-far query with NO code must still refuse, got %+v", noCode)
	}

	withCode, err := Answer(ctx, store, bm25, emb, gen, "what happened in case 00003374", 5, mode)
	if err != nil {
		t.Fatal(err)
	}
	if withCode.Refused {
		t.Errorf("a lexical-exact case-number query must be rescued past the dense gate, got refused: %+v", withCode)
	}
}

// A procedural query carrying a distinctive error/part CODE is rescued past the dense gate on the normal path
// (lexical rescue), but the hierarchical rerank path (spike 16) gated on the dense floor WITHOUT the rescue
// exemption and never ran BM25 — so the SAME answerable query was refused there. Regression for the BM25/
// lexical-rescue bypass on the rerank path. Case-number lookups dodge this by never using rerank (see the
// QueryMode.Rerank doc), but error/part codes ride the procedural/document_qa intents straight onto it.
func TestAnswer_LexicalRescue_RerankPath(t *testing.T) {
	qv := []float64{1, 0}       // query vector...
	chunkVec := []float64{0, 1} // ...orthogonal to the chunk -> cosine 0 -> distance 1.0 > 0.45 gate (refuses)
	newStore := func() *Store {
		return &Store{Rows: []Hit{{
			ID: "d1", Source: "document", DocID: "ginkgo-manual", Title: "Ginkgo service manual",
			Text: "To clear alert E-402, reseat the high-voltage board and power-cycle the Ginkgo.", Vector: chunkVec,
		}}}
	}
	emb := fakeEmb{v: qv}
	gen := fakeGen{out: "Clear alert E-402 by reseating the high-voltage board."}
	ctx := context.Background()
	const q = "how do I clear alert E-402 on the Ginkgo"

	// Control: the normal (non-rerank) procedural path RESCUES the exact-code query past the dense gate.
	store := newStore()
	base := QueryMode{Scope: "document", GroundingFloor: 0.4}
	normal, err := Answer(ctx, store, NewBM25(store.Rows), emb, gen, q, 5, base)
	if err != nil {
		t.Fatal(err)
	}
	if normal.Refused {
		t.Fatalf("control: the normal path must rescue the exact-code query, got refused: %+v", normal)
	}

	// The rerank path must ALSO rescue it. Identity reranker = a live worker that leaves the pool order unchanged.
	store = newStore()
	reranked := base
	reranked.Rerank = func(_ string, p []Hit) ([]Hit, error) { return p, nil }
	got, err := Answer(ctx, store, NewBM25(store.Rows), emb, gen, q, 5, reranked)
	if err != nil {
		t.Fatal(err)
	}
	if got.Refused {
		t.Fatalf("the rerank path must ALSO rescue the exact-code query (BM25/rescue bypass), got refused: %+v", got)
	}
}

// The rerank path must not only PASS the gate for a code query but actually DELIVER the code chunk to
// generation. When the code chunk is dense-far, Stage-1 routing (top-5 docs by nearest chunk) drops its
// document from the pool entirely, so a bare gate exemption would answer from the wrong (near) chunks and
// then fail grounding. Promotion of the BM25 exact-code carrier is what puts the right chunk in front — so
// this test FAILS under a gate-only fix and passes only with the promotion. Guards the "green test hides an
// execution defect" trap: the simpler single-chunk test above cannot distinguish the two fixes.
func TestAnswer_LexicalRescue_RerankPath_RoutingDrop(t *testing.T) {
	qv := []float64{1, 0}
	near := []float64{1, 0} // aligned with the query -> distance 0 -> wins Stage-1 routing
	far := []float64{0, 1}  // orthogonal -> distance 1.0 -> the code doc, crowded out of the top-5
	rows := []Hit{{
		ID: "code#0", Source: "document", DocID: "ginkgo-manual", Title: "Ginkgo service manual",
		Text: "To clear alert E-402, reseat the high-voltage board and power-cycle the Ginkgo.", Vector: far,
	}}
	// Five NEAR documents with no code: they win Stage-1 routing (hierTopDocs=5) and crowd out the code doc.
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("near%d", i)
		rows = append(rows, Hit{
			ID: id + "#0", Source: "document", DocID: id, Title: "Arbor platform notes",
			Text: "Adjust the system clock from the settings menu on the Arbor platform.", Vector: near,
		})
	}
	store := &Store{Rows: rows}
	emb := fakeEmb{v: qv}
	gen := fakeGen{out: "Clear alert E-402 by reseating the high-voltage board and power-cycling the Ginkgo."}
	mode := QueryMode{Scope: "document", GroundingFloor: 0.4,
		Rerank: func(_ string, p []Hit) ([]Hit, error) { return p, nil }} // identity: a live worker on a wash

	got, err := Answer(context.Background(), store, NewBM25(store.Rows), emb, gen,
		"how do I clear alert E-402 on the Ginkgo", 5, mode)
	if err != nil {
		t.Fatal(err)
	}
	if got.Refused {
		t.Fatalf("routing dropped the dense-far code doc; promotion must still deliver it, got refused: %+v", got)
	}
	if got.Grounding <= 0 {
		t.Fatalf("answer must be grounded on the promoted code chunk, got grounding %v: %+v", got.Grounding, got)
	}
}

// The hierarchical rerank path must surface a procedure whose DOCUMENT BM25 nails but dense routing drops — a
// distinctive multi-word term, not a code (so lexical rescue does not fire). "CMOS battery replacement" lives in
// a doc that is dense-far from "swap the CMOS battery", so RouteAndPool (top-5 dense docs) never pools it and the
// query soft-refuses, while the normal RRF-fused path answers. BlendLexical puts the BM25 hit in the pool so the
// reranker (or, worker down, the pool order) reaches it. Regression for the general BM25-into-rerank-pool gap.
func TestAnswer_RerankPath_BlendsLexicalProcedure(t *testing.T) {
	qv := []float64{1, 0}
	near := []float64{1, 0} // dense-aligned -> wins the top-5 routing
	far := []float64{0, 1}  // the CMOS procedure doc -> dense-dropped
	rows := []Hit{{
		ID: "cmos#0", DocID: "doc:power-up-inspection", Source: "document", Title: "Arbor Power-up Inspection",
		Text:   "Arbor CMOS battery replacement: locate and unplug the CMOS battery from the SBC, then install the new coin cell.",
		Vector: far,
	}}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("near%d", i)
		rows = append(rows, Hit{ID: id + "#0", DocID: id, Source: "document",
			Title: "Operating Manual", Text: "General operating notes for the Arbor instrument.", Vector: near})
	}
	store := &Store{Rows: rows}
	emb := fakeEmb{v: qv}
	gen := fakeGen{out: "To replace the CMOS battery, locate and unplug it from the SBC and install the new coin cell."}
	// identity reranker == a live worker that leaves order unchanged, and also the worker-down fallback (pool order).
	mode := QueryMode{Scope: "document", GroundingFloor: 0.4, PromptStyle: "procedural",
		Rerank: func(_ string, p []Hit) ([]Hit, error) { return p, nil }}

	res, err := Answer(context.Background(), store, NewBM25(store.Rows), emb, gen,
		"what is the procedure for swapping the CMOS battery", 5, mode)
	if err != nil {
		t.Fatal(err)
	}
	if res.Refused {
		t.Fatalf("rerank path must surface the BM25-strong CMOS procedure doc, got refused: %+v", res)
	}
	found := false
	for _, c := range res.Chunks {
		if c == "cmos#0" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the CMOS procedure chunk must reach generation, chunks=%v", res.Chunks)
	}
}

func TestPromoteExactCodeMatches(t *testing.T) {
	bm25 := []Hit{
		{ID: "other1", Text: "generic case notes"},
		{ID: "target", Title: "Case 00003374: boot fault", CaseNumber: "00003374", Text: "resolution"},
	}
	fused := []Hit{{ID: "other1"}, {ID: "other2"}, {ID: "other3"}}
	out := promoteExactCodeMatches("what happened in case 00003374", bm25, fused, 5)
	if len(out) == 0 || out[0].ID != "target" {
		t.Errorf("the exact-code match must lead, got %+v", idsOf(out))
	}
	// no code -> unchanged
	same := promoteExactCodeMatches("how do I reset", bm25, fused, 5)
	if len(same) != len(fused) || same[0].ID != "other1" {
		t.Errorf("no-code query should leave hits unchanged, got %+v", idsOf(same))
	}
	// dedup: target already in fused should not appear twice
	out2 := promoteExactCodeMatches("case 00003374", bm25, []Hit{{ID: "target", CaseNumber: "00003374"}, {ID: "x"}}, 5)
	n := 0
	for _, h := range out2 {
		if h.ID == "target" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("target must appear exactly once (dedup), got %d in %+v", n, idsOf(out2))
	}
}

func idsOf(hits []Hit) []string {
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	return ids
}

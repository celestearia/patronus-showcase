package rag

import (
	"errors"
	"slices"
	"testing"
)

func h(id, doc string, dist float64) Hit { return Hit{ID: id, DocID: doc, Distance: dist} }

func ids(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, x := range hits {
		out[i] = x.ID
	}
	return out
}

// Routing picks the docs with the NEAREST best chunk, and the pool keeps only those docs' chunks, nearest-first.
func TestRouteAndPoolRoutesByBestChunk(t *testing.T) {
	dense := []Hit{
		h("a1", "docA", 0.30), // docA best 0.30
		h("b1", "docB", 0.35), // docB best 0.35
		h("a2", "docA", 0.40),
		h("c1", "docC", 0.50), // docC best 0.50
		h("b2", "docB", 0.60),
		h("d1", "docD", 0.70), // docD best 0.70 -> dropped at topDocs=3
	}
	pool := RouteAndPool(dense, 3, 10) // keep docA/docB/docC, drop docD
	if got := ids(pool); !slices.Equal(got, []string{"a1", "b1", "a2", "c1", "b2"}) {
		t.Fatalf("pool = %v; want a1,b1,a2,c1,b2 (top-3 docs, nearest-first)", got)
	}
}

// A gold chunk buried deep in a doc still enters the pool as long as the DOC routes (its best chunk is near).
func TestRouteAndPoolKeepsDeepChunkOfRoutedDoc(t *testing.T) {
	dense := []Hit{
		h("near", "docA", 0.30), // docA routes on this
		h("x", "docX", 0.31),    // filler doc
		h("y", "docY", 0.32),    // filler doc
		h("gold", "docA", 0.55), // the buried gold, same doc as "near"
	}
	pool := RouteAndPool(dense, 1, 10) // only docA
	if got := ids(pool); !slices.Equal(got, []string{"near", "gold"}) {
		t.Fatalf("pool = %v; want near,gold (both docA chunks)", got)
	}
}

func TestRouteAndPoolCapsPoolSize(t *testing.T) {
	dense := []Hit{h("a", "d", 0.1), h("b", "d", 0.2), h("c", "d", 0.3)}
	if got := ids(RouteAndPool(dense, 5, 2)); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("pool = %v; want a,b (capped at 2)", got)
	}
}

func TestRouteAndPoolDegenerate(t *testing.T) {
	if RouteAndPool(nil, 5, 10) != nil {
		t.Error("nil dense should give nil pool")
	}
	if RouteAndPool([]Hit{h("a", "d", 0.1)}, 0, 10) != nil {
		t.Error("topDocs=0 should give nil pool")
	}
	if RouteAndPool([]Hit{h("a", "d", 0.1)}, 5, 0) != nil {
		t.Error("poolSize=0 should give nil pool")
	}
}

// MergeRerankDense takes the first half from the reranked order (precision) and fills the rest from dense order
// (breadth), deduped — so a dense-near alternative the reranker demoted still reaches context.
func TestMergeRerankDense(t *testing.T) {
	h2 := func(id string) Hit { return Hit{ID: id} }
	reranked := []Hit{h2("r1"), h2("r2"), h2("r3"), h2("r4")}
	// dense order: r2 is a dupe; "ntp" is the dense-near alternative the reranker pushed to r4
	dense := []Hit{h2("r1"), h2("ntp"), h2("r2"), h2("r3"), h2("r4")}
	got := ids(MergeRerankDense(reranked, dense, 4))
	// half=2 from rerank (r1,r2), then dense fills skipping dupes: ntp, r3
	if !slices.Equal(got, []string{"r1", "r2", "ntp", "r3"}) {
		t.Fatalf("merged = %v; want r1,r2,ntp,r3 (rerank half + dense breadth incl. the alternative)", got)
	}
}

func TestMergeRerankDenseDegenerate(t *testing.T) {
	if got := MergeRerankDense(nil, nil, 5); len(got) != 0 {
		t.Errorf("empty inputs -> empty, got %v", ids(got))
	}
	only := []Hit{{ID: "a"}, {ID: "b"}}
	if got := ids(MergeRerankDense(only, nil, 5)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("rerank-only should pass through, got %v", got)
	}
}

// WithNearestFigures attaches the nearest figure chunks (deduped by image, capped) after the text hits — and
// crucially takes them by DENSE order, so a rerank-inflated junk figure never reaches the answer.
func TestWithNearestFigures(t *testing.T) {
	text := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo"}, {ID: "t2", Source: "document", DocID: "ginkgo"}}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("ginkgo#fig1", "ginkgo", "ginkgo-clock.png", 0.30),    // same doc, nearest -> kept
		{ID: "x", Source: "document", DocID: "ginkgo"},            // a text chunk in dense — ignored by the picker
		fig("spruce#fig1", "spruce", "spruce-clock.png", 0.31),    // OTHER doc -> dropped (cross-instrument dupe)
		fig("ginkgo#fig2", "ginkgo", "ginkgo-clock.png", 0.35),    // dupe image -> skipped
		fig("ginkgo#fig3", "ginkgo", "", 0.36),                    // no image -> skipped
		fig("ginkgo#fig4", "ginkgo", "ginkgo-internet.png", 0.40), // same doc -> kept
	}
	out := WithNearestFigures(text, dense, 3)
	if ids(out)[0] != "t1" || ids(out)[1] != "t2" {
		t.Fatalf("text hits must come first, got %v", ids(out))
	}
	figs := ids(out)[2:]
	if len(figs) != 2 || figs[0] != "ginkgo#fig1" || figs[1] != "ginkgo#fig4" {
		t.Fatalf("figures = %v; want ginkgo#fig1,ginkgo#fig4 (same-doc, deduped; other-instrument dropped)", figs)
	}
}

// Sequential ordering: even if a later step (e.g. #fig48) has lower cosine distance than an earlier step (#fig47),
// WithNearestFigures sorts them in ascending chunk/page sequence so Step 1 comes before Step 2.
func TestWithNearestFiguresSortsSequentially(t *testing.T) {
	text := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo"}}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("ginkgo#fig48", "ginkgo", "date-dialog.png", 0.25), // Step 2 (lower distance)
		fig("ginkgo#fig47", "ginkgo", "admin-menu.png", 0.35),  // Step 1 (higher distance)
		fig("ginkgo#fig49", "ginkgo", "ntp-sync.png", 0.45),    // Step 3
	}
	out := WithNearestFigures(text, dense, 4)
	figs := ids(out)[1:]
	if len(figs) != 3 || figs[0] != "ginkgo#fig47" || figs[1] != "ginkgo#fig48" || figs[2] != "ginkgo#fig49" {
		t.Fatalf("figures = %v; want ginkgo#fig47,ginkgo#fig48,ginkgo#fig49 (sorted in step sequence)", figs)
	}
}

// Fallback: when the primary text-hit document has no figure chunks (e.g., an upgrade guide without screenshots),
// WithNearestFigures falls back to the top secondary document that DOES have figures.
// A missing figure beats a WRONG one: when the primary document (the top-hit doc the answer is about) has no
// figures, show NONE — never a tangential document's. Donating ginkgo's figures to an sw31 answer is exactly the
// "random image" symptom (a Calibration screenshot on a clock answer).
func TestWithNearestFiguresNoCrossDocFallback(t *testing.T) {
	text := []Hit{
		{ID: "t1", Source: "document", DocID: "sw31"}, // top hit = the answer's doc — has NO figures
		{ID: "t2", Source: "document", DocID: "sw31"},
		{ID: "t3", Source: "document", DocID: "ginkgo"}, // secondary doc DOES have figures — must NOT be borrowed
	}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("ginkgo#fig47", "ginkgo", "admin-menu.png", 0.30),
		fig("ginkgo#fig48", "ginkgo", "date-dialog.png", 0.35),
	}
	out := WithNearestFigures(text, dense, 3)
	if figs := ids(out)[3:]; len(figs) != 0 {
		t.Fatalf("primary doc has no figures → want NONE, got cross-doc %v", figs)
	}
}

// Regression (the "how do I change the clock" wrong-image bug): a document can hold a procedure as TEXT while
// its only figures are unrelated — an upgrade guide's hardware-upgrade shots surfacing on a software clock
// answer. Those are the primary doc's nearest figures, so they used to ride along regardless. The relevance
// floor now drops any figure farther than figureMaxDistance from the query, EVEN in the primary doc, so a wrong
// image never reaches the answer — while a genuinely near figure in the same doc is still kept.
func TestWithNearestFiguresDropsOffTopicByDistance(t *testing.T) {
	text := []Hit{{ID: "t1", Source: "document", DocID: "doc:sw31"}}
	fig := func(id, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: "doc:sw31", Image: img, Distance: dist}
	}
	// Far same-doc figures — a doc's cover/general pages sit ≥ ~0.63 under qwen3 — are dropped by the loose backstop.
	far := []Hit{fig("doc:sw31#fig1", "cover.png", 0.68), fig("doc:sw31#fig2", "toc.png", 0.72)}
	if figs := ids(WithNearestFigures(text, far, 4))[1:]; len(figs) != 0 {
		t.Fatalf("far off-topic figures (dist > %.2f) must be dropped, got %v", figureMaxDistance, figs)
	}
	// A near same-doc figure is kept — INCLUDING a qwen3 hardware photo at ~0.51 that the old 0.45 floor wrongly
	// dropped (the "images disappeared" regression). The on-topic case must not regress to zero.
	near := []Hit{fig("doc:sw31#figA", "step.png", 0.51)}
	if figs := ids(WithNearestFigures(text, near, 4))[1:]; len(figs) != 1 || figs[0] != "doc:sw31#figA" {
		t.Fatalf("a near same-doc figure (qwen3 hardware photo ~0.51) must be kept, got %v", figs)
	}
}

// A Salesforce case ranks #1 on a troubleshooting query but owns no figure chunks; WithNearestFigures must skip
// past it to the first manual (doc:) and attach ITS figures, not silently return zero. Regression for the
// reported "images disappeared" on procedural queries where a case is the top hit.
func TestWithNearestFiguresSkipsCaseForPrimary(t *testing.T) {
	text := []Hit{
		{ID: "sfcase:00001713#0", Source: "salesforce.case", DocID: "sfcase:00001713"}, // top hit = case (no figures)
		{ID: "manual#0", Source: "document", DocID: "doc:power-up"},                    // the actual manual
	}
	dense := []Hit{{ID: "doc:power-up#fig21", Source: "document.figure", DocID: "doc:power-up", Image: "cmos.png", Distance: 0.51}}
	if figs := ids(WithNearestFigures(text, dense, 4))[2:]; len(figs) != 1 || figs[0] != "doc:power-up#fig21" {
		t.Fatalf("figures must come from the manual, skipping the figure-less case, got %v", figs)
	}
	// A case-ONLY answer (no manual among the hits) attaches nothing, never a tangential doc's figures.
	caseOnly := []Hit{{ID: "sfcase:1#0", Source: "salesforce.case", DocID: "sfcase:1"}}
	if got := WithNearestFigures(caseOnly, dense, 4); len(got) != 1 {
		t.Fatalf("a case-only answer must attach no figures, got %v", ids(got))
	}
}

// The primary doc is the TOP reranked hit's doc, NOT the doc with the most text hits: a tangential manual can
// contribute more retrieved chunks than the one the answer leads with. Here "cal" has more hits (and a NEARER
// figure), but "op" is the top hit (the answer's doc) — figures must come from "op". Regression for a clock
// answer showing Calibration-manual figures.
func TestWithNearestFiguresPrimaryIsTopHitNotMostHits(t *testing.T) {
	text := []Hit{
		{ID: "t1", Source: "document", DocID: "op"},  // TOP hit = the doc the answer is about (1 text hit)
		{ID: "t2", Source: "document", DocID: "cal"}, // a tangential doc with MORE text hits (2)
		{ID: "t3", Source: "document", DocID: "cal"},
	}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("cal#fig1", "cal", "calibration.png", 0.20), // nearer, but the WRONG document
		fig("op#fig1", "op", "clock.png", 0.40),
	}
	out := WithNearestFigures(text, dense, 3)
	if figs := ids(out)[3:]; len(figs) != 1 || figs[0] != "op#fig1" {
		t.Fatalf("figures = %v; want only op#fig1 (top-hit doc), not the more-hit cal doc's nearer figure", figs)
	}
}

func TestWithNearestFiguresSkipsAlreadyPresentImage(t *testing.T) {
	text := []Hit{{ID: "t1", Source: "document.figure", DocID: "ginkgo", Image: "clock.png"}} // already carries it
	dense := []Hit{{ID: "clock", Source: "document.figure", DocID: "ginkgo", Image: "clock.png", Distance: 0.3}}
	if got := WithNearestFigures(text, dense, 3); len(got) != 1 {
		t.Fatalf("a figure whose image is already present must not be re-added, got %v", ids(got))
	}
}

// Cross-instrument regression: when text hits span instruments (the same procedure is in every manual), figures
// come ONLY from the dominant/primary document — a Ginkgo answer must not attach an Aspen manual screenshot, even a
// nearer one. This is the "random image" the FSE saw.
func TestWithNearestFiguresPrimaryDocOnly(t *testing.T) {
	text := []Hit{
		{ID: "t1", Source: "document", DocID: "ginkgo"},
		{ID: "t2", Source: "document", DocID: "ginkgo"}, // ginkgo dominates (2)
		{ID: "t3", Source: "document", DocID: "aspen"},  // aspen secondary (1)
	}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("aspen#fig1", "aspen", "aspen-clock.png", 0.30),    // NEARER, but from the secondary instrument -> dropped
		fig("ginkgo#fig1", "ginkgo", "ginkgo-clock.png", 0.35), // primary document -> kept
	}
	figs := ids(WithNearestFigures(text, dense, 2))[3:]
	if len(figs) != 1 || figs[0] != "ginkgo#fig1" {
		t.Fatalf("figures = %v; want only ginkgo#fig1 (Aspen figure dropped even though Aspen is a text-hit doc)", figs)
	}
}

// Rerank reorders when the fn succeeds, and falls back to the pool's own order on nil/error/empty.
func TestRerankFallsBackSafely(t *testing.T) {
	pool := []Hit{h("a", "d", 0.1), h("b", "d", 0.2), h("c", "d", 0.3)}
	reverse := func(_ string, p []Hit) ([]Hit, error) {
		out := make([]Hit, len(p))
		for i := range p {
			out[len(p)-1-i] = p[i]
		}
		return out, nil
	}
	if got := ids(Rerank("q", pool, reverse, 2)); !slices.Equal(got, []string{"c", "b"}) {
		t.Fatalf("reranked top-2 = %v; want c,b", got)
	}
	if got := ids(Rerank("q", pool, nil, 2)); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("nil rerank should keep pool order, got %v", got)
	}
	failing := func(_ string, _ []Hit) ([]Hit, error) { return nil, errors.New("worker down") }
	if got := ids(Rerank("q", pool, failing, 3)); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("failed rerank should keep pool order, got %v", got)
	}
	empty := func(_ string, _ []Hit) ([]Hit, error) { return nil, nil }
	if got := ids(Rerank("q", pool, empty, 3)); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("empty rerank result should keep pool order, got %v", got)
	}
}

// TestWithNearestFiguresFallsThroughAWeaklySupportedPrimary is named for the reported "no images"
// regression. MEASURED on the live corpus: for "procedure for swapping the CMOS battery on an Aspen" the
// pool put QA-30 "Managing a Salesforce Case" first among documents on a SINGLE text hit. QA-30 owns 98
// figures but its nearest sits at 0.684 — outside the floor — so selection dead-ended and the answer lost
// every figure, while the instruction sheet (TWO text hits) had 24 figures inside the floor.
//
// The pair with TestWithNearestFiguresNoCrossDocFallback is the point: there the primary DOMINATES (2 hits
// vs 1) and nothing may be borrowed; here it does not (1 hit vs 2) and the better-supported document wins.
func TestWithNearestFiguresFallsThroughAWeaklySupportedPrimary(t *testing.T) {
	text := []Hit{
		{ID: "c1", Source: "salesforce.case", DocID: "sfcase:00001713"},
		{ID: "t1", Source: "document", DocID: "qa30"}, // leads the docs on ONE hit, owns no near figures
		{ID: "c2", Source: "salesforce.case", DocID: "sfcase:00001729"},
		{ID: "t2", Source: "document", DocID: "sheet"}, // the answer's real doc: TWO hits
		{ID: "t3", Source: "document", DocID: "sheet"},
	}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("qa30#fig1", "qa30", "sf-case-list.png", 0.68), // outside the floor — must not be used
		fig("sheet#fig2", "sheet", "cmos-battery.png", 0.48),
		fig("sheet#fig3", "sheet", "sbc-connector.png", 0.51),
	}
	out := WithNearestFigures(text, dense, 3)
	figs := ids(out)[len(text):]
	if len(figs) != 2 || figs[0] != "sheet#fig2" || figs[1] != "sheet#fig3" {
		t.Fatalf("figures = %v; want the better-supported doc's figures (sheet#fig2, sheet#fig3)", figs)
	}
}

// And the floor still binds inside the fall-through: a better-supported doc whose figures are ALL far must
// contribute nothing, or the fall-through becomes the wrong-image bug by another route.
func TestWithNearestFiguresFallThroughStillRespectsTheFloor(t *testing.T) {
	text := []Hit{
		{ID: "t1", Source: "document", DocID: "qa30"},
		{ID: "t2", Source: "document", DocID: "sheet"},
		{ID: "t3", Source: "document", DocID: "sheet"},
	}
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	dense := []Hit{
		fig("qa30#fig1", "qa30", "a.png", 0.68),
		fig("sheet#fig2", "sheet", "b.png", 0.91), // better supported, but far from the query
	}
	if figs := ids(WithNearestFigures(text, dense, 3))[3:]; len(figs) != 0 {
		t.Fatalf("want NONE (every candidate beyond the floor), got %v", figs)
	}
}

// TestWithNearestFiguresIgnoresCasesWhenPickingThePrimaryDoc covers the guard that decides which document
// donates figures when a TICKET outranks every manual.
//
// WHY IT EXISTS: a case owns no figure chunks and routinely ranks #1 on a troubleshooting query, so keying
// the primary document off hits[0] attaches nothing and the answer silently loses every figure — the
// "images disappeared" regression. The guard was there, but nothing tested it: removing it left the whole
// suite green (found by mutation). It is also the exact guard that had to generalise past Salesforce, so it
// is covered here for every ticketing system rather than only the one the corpus happens to hold today.
func TestWithNearestFiguresIgnoresCasesWhenPickingThePrimaryDoc(t *testing.T) {
	fig := func(id, doc, img string, dist float64) Hit {
		return Hit{ID: id, Source: "document.figure", DocID: doc, Image: img, Distance: dist}
	}
	// Every ticketing system must behave identically: the ticket is the top hit and owns no figures.
	for _, ticket := range []struct{ docID, chunkSource string }{
		{"sfcase:00001369", "salesforce.case"},
		{"zdticket:4821", "zendesk.ticket"},
		{"zmticket:77", "zammad.ticket"},
		{"glpiticket:12", "glpi.ticket"},
	} {
		t.Run(ticket.chunkSource, func(t *testing.T) {
			text := []Hit{
				{ID: "c1", Source: ticket.chunkSource, DocID: ticket.docID}, // the ticket outranks the manual
				{ID: "t1", Source: "document", DocID: "aspen"},
			}
			dense := []Hit{fig("aspen#fig1", "aspen", "aspen-clock.png", 0.30)}
			out := WithNearestFigures(text, dense, 3)
			got := ids(out)
			if len(got) != 3 || got[2] != "aspen#fig1" {
				t.Fatalf("hits = %v; the manual's figure must still attach when a %s outranks it",
					got, ticket.chunkSource)
			}
			// The text hits themselves must be untouched and in order — the guard picks the primary DOC, it
			// does not filter the ticket out of the answer.
			if got[0] != "c1" || got[1] != "t1" {
				t.Fatalf("text hits = %v; the guard must not drop or reorder them", got[:2])
			}
		})
	}

	// And a ticket must never DONATE a figure, even if one is somehow attributed to its doc id: the figure
	// belongs to a document, and a case citing it does not make the case its owner.
	text := []Hit{{ID: "c1", Source: "salesforce.case", DocID: "sfcase:00001369"}}
	dense := []Hit{fig("sfcase:00001369#fig1", "sfcase:00001369", "leaked.png", 0.10)}
	if got := ids(WithNearestFigures(text, dense, 3)); len(got) != 1 {
		t.Fatalf("hits = %v; a case must not donate figures attributed to it", got)
	}
}

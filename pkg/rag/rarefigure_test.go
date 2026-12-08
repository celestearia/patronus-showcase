package rag

import "testing"

// The rescue exists because a figure chunk carries its image's full transcription, so a value printed only
// inside a screenshot is INDEXED yet unreachable: figure chunks are excluded from the rerank pool, so they
// surface only when their parent document wins on PROSE.
//
// Its danger is the mirror of its purpose. Admitting figures too easily re-opens the irrelevant-screenshot
// failure the exclusion was added to prevent, so the must-NOT-promote cases below carry the weight.

func rareFixture() (*BM25, []Hit) {
	rows := []Hit{}
	// "procedure" and "screenshot" appear everywhere; "maxsuper2" and "4001" almost nowhere.
	for i := 0; i < 60; i++ {
		rows = append(rows, Hit{ID: "bulk" + itoa(i), Source: "document",
			Text: "procedure screenshot instrument acme step"})
	}
	rows = append(rows,
		Hit{ID: "f1", Source: "document.figure", DocID: "ginkgo", Image: "users.png",
			Text: "Figure from Ginkgo Manual, page 24.\nUser Name Role Name\nmaxsuper2 Supervisor max super"},
		Hit{ID: "f2", Source: "document.figure", DocID: "spruce", Image: "events.png",
			Text: "Figure from Spruce Manual, page 111.\nEvent 4001 Alert Authentication failure"},
		Hit{ID: "f3", Source: "document.figure", DocID: "aspen", Image: "generic.png",
			Text: "Figure from Aspen Manual.\nA procedure screenshot of the instrument"},
	)
	return NewBM25(rows), rows
}

func TestRareTermFigureRescueSurfacesAValueOnlyInsideAnImage(t *testing.T) {
	bm, rows := rareFixture()
	hits := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo", Text: "prose that never names the users"}}
	out := promoteRareTermFigures("what users are configured, is maxsuper2 one", rows, hits, bm, 2)
	if len(out) != 2 || out[1].ID != "f1" {
		t.Fatalf("the figure carrying maxsuper2 was not rescued: %v", ids(out))
	}
}

func TestRareTermFigureRescueWorksForAFourDigitCode(t *testing.T) {
	// codeToken deliberately excludes bare 4-digit runs ("a year/quantity"), so alert codes like 4001 get
	// no help from the existing rescue. Corpus rarity is what makes them safe to match here.
	bm, rows := rareFixture()
	hits := []Hit{{ID: "t1", Source: "document", DocID: "spruce", Text: "prose"}}
	out := promoteRareTermFigures("what is alert code 4001", rows, hits, bm, 2)
	if len(out) != 2 || out[1].ID != "f2" {
		t.Fatalf("the figure carrying 4001 was not rescued: %v", ids(out))
	}
}

func TestRareTermFigureRescueIgnoresCommonWords(t *testing.T) {
	// The failure this must not become: a query of ordinary words dragging in screenshots.
	bm, rows := rareFixture()
	hits := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo", Text: "prose"}}
	for _, q := range []string{
		"what is the procedure",
		"show me a screenshot of the instrument",
		"acme step procedure screenshot",
	} {
		if out := promoteRareTermFigures(q, rows, hits, bm, 2); len(out) != 1 {
			t.Errorf("query %q promoted %d figures; common words must promote none", q, len(out)-1)
		}
	}
}

func TestRareTermFigureRescueIgnoresRareWordsWithoutADigit(t *testing.T) {
	// "swap" measured df=12 on the live corpus — inside the rarity threshold, but an ordinary verb.
	// Rarity alone would promote screenshots for "swapping the battery"; the digit requirement stops it.
	bm, rows := rareFixture()
	rows = append(rows, Hit{ID: "f4", Source: "document.figure", DocID: "x", Image: "sw.png",
		Text: "Figure. swap the assembly"})
	bm = NewBM25(rows)
	hits := []Hit{{ID: "t1", Source: "document", DocID: "x", Text: "prose"}}
	if out := promoteRareTermFigures("procedure for swapping the battery", rows, hits, bm, 2); len(out) != 1 {
		t.Fatalf("a rare but digit-free word promoted %d figures; want none", len(out)-1)
	}
}

func TestRareTermFigureRescueIsBoundedAndDeduplicated(t *testing.T) {
	bm, rows := rareFixture()
	for i := 0; i < 6; i++ { // many figures all carrying the token
		rows = append(rows, Hit{ID: "extra" + itoa(i), Source: "document.figure", DocID: "ginkgo",
			Image: "extra" + itoa(i) + ".png", Text: "maxsuper2 appears here too"})
	}
	bm = NewBM25(rows)
	hits := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo", Text: "prose"}}
	out := promoteRareTermFigures("maxsuper2", rows, hits, bm, 2)
	if got := len(out) - 1; got != 2 {
		t.Fatalf("promoted %d figures; the rescue must stay bounded at 2", got)
	}
	// An image already attached must not be re-offered.
	withImg := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo"}, {ID: "f1", Source: "document.figure",
		DocID: "ginkgo", Image: "users.png", Text: "maxsuper2"}}
	out2 := promoteRareTermFigures("maxsuper2", rows, withImg, bm, 2)
	seen := map[string]int{}
	for _, h := range out2 {
		if h.Image != "" {
			seen[h.Image]++
		}
	}
	for img, n := range seen {
		if n > 1 {
			t.Fatalf("image %s attached %d times", img, n)
		}
	}
}

func TestRareTermFigureRescueNeverPromotesNonFigures(t *testing.T) {
	bm, rows := rareFixture()
	rows = append(rows, Hit{ID: "txt", Source: "document", DocID: "ginkgo", Text: "maxsuper2 in prose"})
	bm = NewBM25(rows)
	hits := []Hit{{ID: "t1", Source: "document", DocID: "ginkgo", Text: "prose"}}
	for _, h := range promoteRareTermFigures("maxsuper2", rows, hits, bm, 2)[1:] {
		if h.Source != "document.figure" {
			t.Fatalf("promoted a non-figure chunk %q; this lane is only for values hidden inside images", h.ID)
		}
	}
}

func TestRareTermFigureRescueDegradesSafely(t *testing.T) {
	bm, rows := rareFixture()
	hits := []Hit{{ID: "t1", Source: "document"}}
	for _, tc := range []struct {
		name string
		out  []Hit
	}{
		{"nil bm25", promoteRareTermFigures("maxsuper2", rows, hits, nil, 2)},
		{"empty query", promoteRareTermFigures("", rows, hits, bm, 2)},
		{"zero budget", promoteRareTermFigures("maxsuper2", rows, hits, bm, 0)},
		{"no bm25 hits", promoteRareTermFigures("maxsuper2", nil, hits, bm, 2)},
	} {
		if len(tc.out) != 1 {
			t.Errorf("%s: changed the hits (%d); must degrade to a no-op", tc.name, len(tc.out))
		}
	}
}

// TestRareTermFigureRescueIgnoresCommonDigitBearingTokens closes a hole mutation testing exposed: every
// common-word case above is digit-free, so the digit rule alone rejected them and the RARITY threshold was
// never exercised. Raising maxRescueDF to 2000 left the suite green. A version-like token ("v2") is both
// common AND digit-bearing, so only the DF threshold can stop it.
func TestRareTermFigureRescueIgnoresCommonDigitBearingTokens(t *testing.T) {
	rows := []Hit{}
	for i := 0; i < 60; i++ { // "v2" everywhere -> high df
		rows = append(rows, Hit{ID: "bulk" + itoa(i), Source: "document", Text: "instrument v2 revision"})
	}
	rows = append(rows, Hit{ID: "f1", Source: "document.figure", DocID: "d", Image: "a.png",
		Text: "Figure. instrument v2 revision screen"})
	bm := NewBM25(rows)
	if df := bm.df["v2"]; df <= maxRescueDF {
		t.Fatalf("fixture broken: v2 df=%d must exceed maxRescueDF=%d to test the threshold", df, maxRescueDF)
	}
	hits := []Hit{{ID: "t1", Source: "document", DocID: "d", Text: "prose"}}
	if out := promoteRareTermFigures("which v2 revision is this", rows, hits, bm, 2); len(out) != 1 {
		t.Fatalf("a COMMON digit-bearing token promoted %d figures; the rarity threshold must stop it", len(out)-1)
	}
}

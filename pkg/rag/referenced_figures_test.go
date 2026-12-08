package rag

import "testing"

// referencedFigures must keep only the figures the answer cites, drop the rest (an image pulled by nearness but
// never referenced — e.g. a home-screen shot for a clock question), and PRESERVE the labels so the surviving
// [Figure N] markers still map to the right image.
func TestReferencedFigures_DropsUnreferenced(t *testing.T) {
	// Plain IDs (no "#fig" suffix) => figureChunkIndex is -1 => stable input order => Figure 1,2,3.
	hits := []Hit{
		{Source: "document.figure", Image: "home.jpg", Text: "the home screen", Title: "Manual", DocID: "d1", ID: "d1-a"},
		{Source: "document.figure", Image: "step1.jpg", Text: "step 1: select Time", Title: "Manual", DocID: "d1", ID: "d1-b"},
		{Source: "document.figure", Image: "step2.jpg", Text: "step 2: adjust", Title: "Manual", DocID: "d1", ID: "d1-c"},
	}
	answer := "Select the Time button [Figure 2]. Then adjust the values [Figure 3]."

	got := referencedFigures(answer, hits)
	if len(got) != 2 {
		t.Fatalf("want the 2 referenced figures, got %d: %+v", len(got), got)
	}
	if got[0].Label != "Figure 2" || got[1].Label != "Figure 3" {
		t.Errorf("labels must be preserved (not renumbered), got %q, %q", got[0].Label, got[1].Label)
	}
	for _, figure := range got {
		if figure.Image == "home.jpg" {
			t.Error("the unreferenced home-screen figure must be dropped")
		}
	}

	// No VALID label referenced (the model copied the document's own figure numbers) -> fall back to ALL
	// retrieved figures rather than losing the images; the client anchors them by caption similarity.
	if all := referencedFigures("Press the Time button (see Figure 47), then adjust it (Figure 48).", hits); len(all) != 3 {
		t.Errorf("citing only unknown figure numbers should fall back to all figures, got %d", len(all))
	}
	// No figure hits -> nil (nothing to fall back to).
	if none := referencedFigures("[Figure 1]", nil); none != nil {
		t.Errorf("no figure hits should yield nil, got %+v", none)
	}
}

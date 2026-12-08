package rag

import (
	"strings"
	"testing"
)

// answerFigures must build the caller list from the SAME figureRefs the prompt uses, so labels align with the
// [Figure N] markers: figure hits get sequential labels in retrieval order, are deduped by image, and text
// chunks are ignored. The caption drops the "Figure from ..." provenance header.
func TestAnswerFigures(t *testing.T) {
	hits := []Hit{
		{ID: "d#0", Source: "document", Text: "Open the settings menu."},
		{ID: "d#fig0", Source: "document.figure", Image: "clock.png", Title: "Ginkgo Manual",
			Text: "Figure from Ginkgo Manual, page 4.\nA screenshot of the clock-adjust dialog."},
		{ID: "d#fig1", Source: "document.figure", Image: "clock.png", Title: "Ginkgo Manual",
			Text: "Figure from Ginkgo Manual, page 4.\nduplicate image, different chunk"},
		{ID: "d#fig2", Source: "document.figure", Image: "reset.png", Title: "Aspen Manual",
			Text: "Figure from Aspen Manual.\nThe rear reset switch."},
	}
	got := answerFigures(hits)
	if len(got) != 2 {
		t.Fatalf("want 2 figures (deduped by image), got %d: %+v", len(got), got)
	}
	if got[0].Label != "Figure 1" || got[0].Image != "clock.png" || got[0].Title != "Ginkgo Manual" {
		t.Errorf("figure 1 mismatch: %+v", got[0])
	}
	if got[0].Caption != "A screenshot of the clock-adjust dialog." {
		t.Errorf("caption should strip provenance header, got %q", got[0].Caption)
	}
	if got[1].Label != "Figure 2" || got[1].Image != "reset.png" {
		t.Errorf("figure 2 mismatch (label must stay sequential after the deduped dup): %+v", got[1])
	}
}

// answerFigures sorts figures from the same document in ascending chunk/page index order so Step 1 comes before Step 2.
func TestAnswerFiguresSortsSameDocSequentially(t *testing.T) {
	hits := []Hit{
		{ID: "ginkgo#fig48", DocID: "ginkgo", Source: "document.figure", Image: "date-dialog.png", Title: "Ginkgo Manual",
			Text: "Figure from Ginkgo Manual, page 46.\nStep 2 dialog."},
		{ID: "ginkgo#fig47", DocID: "ginkgo", Source: "document.figure", Image: "admin-menu.png", Title: "Ginkgo Manual",
			Text: "Figure from Ginkgo Manual, page 46.\nStep 1 menu."},
	}
	got := answerFigures(hits)
	if len(got) != 2 {
		t.Fatalf("want 2 figures, got %d", len(got))
	}
	if got[0].Label != "Figure 1" || got[0].Image != "admin-menu.png" {
		t.Errorf("figure 1 should be step 1 (admin-menu.png), got %+v", got[0])
	}
	if got[1].Label != "Figure 2" || got[1].Image != "date-dialog.png" {
		t.Errorf("figure 2 should be step 2 (date-dialog.png), got %+v", got[1])
	}
}

// No figure chunk retrieved => nil, not an empty non-nil slice (so the envelope omits the field).
func TestAnswerFiguresNoneRetrieved(t *testing.T) {
	if got := answerFigures([]Hit{{ID: "d#0", Source: "document", Text: "text only"}}); got != nil {
		t.Errorf("no figure hits should yield nil, got %+v", got)
	}
	if got := answerFigures(nil); got != nil {
		t.Errorf("nil hits should yield nil, got %+v", got)
	}
}

// figureCaption strips only a genuine provenance header; text without one is returned whole (and a header
// with no following description falls back to the whole text rather than an empty caption).
func TestFigureCaption(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Figure from X, page 2.\nThe described thing.", "The described thing."},
		{"Figure from X.\nline one\nline two", "line one\nline two"},
		{"No header here, just a caption.", "No header here, just a caption."},
		{"Figure from X.", "Figure from X."}, // header only, no newline -> fall back to whole
		{"  Figure from X.\n  padded desc  ", "padded desc"},
		// Regression (parity with Python _figure_description): drop the trailing "Context: <page text>"
		// retrieval-noise line the ingest appends to ~91% of figures — it must never reach the caption.
		{"Figure from X, page 5.\nThe described thing.\nContext: noisy running page text", "The described thing."},
		{"Figure from X.\nline one\nContext: noise\nline two", "line one\nline two"},
	}
	for _, c := range cases {
		if got := figureCaption(c.in); got != c.want {
			t.Errorf("figureCaption(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

// REGRESSION: figureCaption predated spike_31's additive OCR tier and never learned to cut it, so the
// literal page transcription appended after "Text in image:" was rendered as the figure's caption. In the
// Canvas that put a document's numbered procedure ("1.2 Add LAN Cable … 4.1 Remove Instrument Cover …")
// underneath an unrelated photograph — and because the transcription sometimes loops, the same paragraph
// repeated four times. Measured on the shipped corpus: 2,700 of 3,066 figures carry a tier, 384 of them
// with a fragment repeated 3+ times, captions running to 10,475 characters. The tier stays INDEXED (it is
// how a value that exists only inside an image is findable); it must not reach the screen.
func TestFigureCaptionDropsTheOCRTranscriptionTier(t *testing.T) {
	// The exact record behind the reported bug, trimmed to one loop of its transcription.
	const real = "Figure from SW3.1 Upgrade Instructions, page 7.\n" +
		"A photo showing the interior of an instrument chassis, focusing on a circular hole in a metal panel. " +
		"A person's hand is partially visible on the right side of the frame.\n" +
		"Text in image:\n" +
		"1.2 Add LAN Cable Only Update: Add LAN Cable 3.0 Equipment: 3.1 T15T Pin in Star Drive Bit " +
		"4.0 Instructions: 4.1 Remove Instrument Cover: 4.1.1 Power down and unplug the power to the instrument"

	got := figureCaption(real)
	if strings.Contains(got, "Text in image") {
		t.Errorf("the OCR marker leaked into the caption: %q", got)
	}
	for _, leak := range []string{"Add LAN Cable", "Remove Instrument Cover", "Star Drive Bit", "4.1.1"} {
		if strings.Contains(got, leak) {
			t.Errorf("transcribed page text %q leaked into the caption: %q", leak, got)
		}
	}
	if !strings.HasPrefix(got, "A photo showing the interior") {
		t.Errorf("the real description was lost: %q", got)
	}
	if strings.HasSuffix(got, ":") || strings.HasSuffix(got, "\n") {
		t.Errorf("caption ends mid-structure: %q", got)
	}
}

func TestFigureCaptionOCRTierShapes(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"tier on its own line", "Figure from D, page 1.\nA pump.\nText in image:\n1.0 Steps", "A pump."},
		{"tier inline after the description", "Figure from D, page 1.\nA pump. Text in image: 1.0 Steps", "A pump."},
		{"no tier is untouched", "Figure from D, page 1.\nA pump assembly on a bench.", "A pump assembly on a bench."},
		{"tier plus a Context line", "Figure from D, page 1.\nA pump.\nContext: page noise\nText in image:\nsteps", "A pump."},
		{"description spanning two lines", "Figure from D, page 1.\nA pump.\nSeen from above.\nText in image:\nx", "A pump.\nSeen from above."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := figureCaption(tc.in); got != tc.want {
				t.Errorf("figureCaption() = %q, want %q", got, tc.want)
			}
		})
	}
}

// A transcription-only figure (a scanned table with no prose description) must keep its text rather than
// render captionless — an empty caption is a worse outcome than a long one.
func TestFigureCaptionKeepsATranscriptionOnlyFigure(t *testing.T) {
	got := figureCaption("Figure from D, page 9.\nText in image:\nAlert 4060 Report generation failed")
	if strings.TrimSpace(got) == "" {
		t.Fatal("a transcription-only figure must not produce an empty caption")
	}
	if !strings.Contains(got, "4060") {
		t.Errorf("the only content available was dropped: %q", got)
	}
}

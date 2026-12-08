package gorag

import (
	"testing"

	"patronus/pkg/rag"
)

// mapFigures maps to the browser envelope and fail-closes on unrenderable entries (missing label or image),
// mirroring the Python worker path so a half-populated figure never reaches the client.
func TestMapFigures(t *testing.T) {
	got := mapFigures([]rag.Figure{
		{Label: "Figure 1", Image: "a.png", Caption: "cap a", Title: "Doc A"},
		{Label: "Figure 2", Image: ""},          // no image -> dropped
		{Label: "", Image: "c.png"},             // no label -> dropped
		{Label: " Figure 3 ", Image: " b.png "}, // trimmed, kept
	})
	if len(got) != 2 {
		t.Fatalf("want 2 renderable figures, got %d: %+v", len(got), got)
	}
	if got[0].Label != "Figure 1" || got[0].Image != "a.png" || got[0].Caption != "cap a" || got[0].Title != "Doc A" {
		t.Errorf("figure 1 mapped wrong: %+v", got[0])
	}
	if got[1].Label != "Figure 3" || got[1].Image != "b.png" {
		t.Errorf("figure 3 should be trimmed and kept: %+v", got[1])
	}
}

func TestMapFiguresEmpty(t *testing.T) {
	if got := mapFigures(nil); got != nil {
		t.Errorf("nil in -> nil out, got %+v", got)
	}
	if got := mapFigures([]rag.Figure{{Label: "", Image: ""}}); len(got) != 0 {
		t.Errorf("all-unrenderable -> empty, got %+v", got)
	}
}

package rag

import (
	"strings"
	"testing"
)

func TestChunkOrdinal(t *testing.T) {
	cases := []struct {
		id     string
		prefix string
		n      int
		ok     bool
	}{
		{"doc:man-45#7", "doc:man-45", 7, true},
		{"doc:man-45#0", "doc:man-45", 0, true},
		{"doc:a#b#12", "doc:a#b", 12, true}, // only the LAST # separates the ordinal
		{"doc:man-45#fig0", "", 0, false},   // figures have no step continuity
		{"doc:man-45", "", 0, false},        // no ordinal
		{"", "", 0, false},
		{"doc:x#", "", 0, false},
		{"doc:x#-1", "doc:x", -1, true}, // parses; the caller's +1 lookup simply won't exist
		{"doc:x#1e3", "", 0, false},     // not a plain integer
	}
	for _, c := range cases {
		p, n, ok := chunkOrdinal(c.id)
		if ok != c.ok || (ok && (p != c.prefix || n != c.n)) {
			t.Errorf("chunkOrdinal(%q) = (%q,%d,%v), want (%q,%d,%v)", c.id, p, n, ok, c.prefix, c.n, c.ok)
		}
	}
}

// The continuation test must accept the real MAN-45 boundaries and reject unrelated sections/prose.
func TestContinuesProcedure(t *testing.T) {
	cases := []struct {
		name, cur, next string
		want            bool
	}{
		{"deeper child (8.2.3.2 -> 8.2.3.2.1)", "8.2.3.1 Seat the tube\n8.2.3.2 Close the key\n", "8.2.3.2.1 Verify the seal\n", true},
		{"next sibling (8.2.8 -> 8.2.9)", "8.2.7 Start\n8.2.8 Wait\n", "8.2.9 Set the rate\n", true},
		{"parent's next (8.2.13 -> 8.3)", "8.2.13 Record\n", "8.3 Post-check\n", true},
		{"unrelated section (8 -> 12)", "8.2.13 Record\n", "12.1 Appendix A\n", false},
		{"prose successor", "8.2.8 Wait\n", "The instrument is shipped with a calibration certificate.\n", false},
		{"prose parent", "This document describes the calibration.\n", "8.2.9 Set the rate\n", false},
		{"both prose", "Some narrative.\n", "More narrative.\n", false},
		{"empty", "", "", false},
		{"mid-line number is not a step", "See rev 2.0 for details\n", "8.1 Start\n", false},
	}
	for _, c := range cases {
		if got := continuesProcedure(c.cur, c.next); got != c.want {
			t.Errorf("%s: continuesProcedure = %v, want %v", c.name, got, c.want)
		}
	}
}

// procStore builds a document whose steps continue across chunks 0..3, plus an unrelated doc and a figure.
func procStore() *Store {
	return &Store{Rows: []Hit{
		{ID: "doc:p#0", DocID: "p", Source: "document", Text: "8.1 Pre-check\n8.1.1 Power on\n"},
		{ID: "doc:p#1", DocID: "p", Source: "document", Text: "8.2.1 Open the panel\n8.2.2 Seat the tube\n"},
		{ID: "doc:p#2", DocID: "p", Source: "document", Text: "8.2.3 Close the key\n8.2.4 Start processing\n"},
		{ID: "doc:p#3", DocID: "p", Source: "document", Text: "12.1 Appendix - warranty terms\n"},
		{ID: "doc:p#fig0", DocID: "p", Source: "document.figure", Text: "Figure 1"},
		{ID: "doc:other#0", DocID: "other", Source: "document", Text: "3.1 Unrelated procedure\n"},
	}}
}

// The core fix: a selected chunk whose procedure continues in the next chunk gets that successor appended,
// directly after it, so the steps reach the model in order.
func TestStitchProcedureSiblings_AppendsContinuation(t *testing.T) {
	s := procStore()
	hits := []Hit{s.Rows[1]} // steps 8.2.1-8.2.2; the procedure continues in #2
	out := StitchProcedureSiblings(s, hits)
	if len(out) != 2 {
		t.Fatalf("expected the continuation to be stitched, got %d hits", len(out))
	}
	if out[0].ID != "doc:p#1" || out[1].ID != "doc:p#2" {
		t.Errorf("successor must follow its parent, got %s then %s", out[0].ID, out[1].ID)
	}
}

// A successor from a DIFFERENT top-level section (an appendix) is not a continuation — do not pull it in.
func TestStitchProcedureSiblings_RejectsUnrelatedSection(t *testing.T) {
	s := procStore()
	out := StitchProcedureSiblings(s, []Hit{s.Rows[2]}) // #2 ends 8.2.4; #3 is appendix 12.1
	if len(out) != 1 {
		t.Errorf("an unrelated next section must NOT be stitched, got %d hits", len(out))
	}
}

// Never duplicate a chunk that selection already included.
func TestStitchProcedureSiblings_NoDuplicateWhenAlreadySelected(t *testing.T) {
	s := procStore()
	out := StitchProcedureSiblings(s, []Hit{s.Rows[1], s.Rows[2]})
	if len(out) != 2 {
		t.Fatalf("already-selected successor must not be duplicated, got %d", len(out))
	}
	seen := map[string]int{}
	for _, h := range out {
		seen[h.ID]++
	}
	for id, n := range seen {
		if n > 1 {
			t.Errorf("chunk %s appears %d times", id, n)
		}
	}
}

// Context tokens are the TTFT cost, so stitching is capped even when many hits have continuations.
func TestStitchProcedureSiblings_RespectsCap(t *testing.T) {
	rows := []Hit{}
	for i := 0; i < 12; i++ {
		rows = append(rows, Hit{ID: "doc:p#" + string(rune('0'+i)), DocID: "p", Source: "document"})
	}
	// Build 6 independent docs, each a parent+continuation pair, and select every parent.
	s := &Store{}
	var hits []Hit
	for d := 0; d < 6; d++ {
		doc := "doc:d" + strings.Repeat("x", d)
		parent := Hit{ID: doc + "#0", DocID: doc, Source: "document", Text: "8.1 Start\n8.2 Next\n"}
		child := Hit{ID: doc + "#1", DocID: doc, Source: "document", Text: "8.3 Continue\n"}
		s.Rows = append(s.Rows, parent, child)
		hits = append(hits, parent)
	}
	out := StitchProcedureSiblings(s, hits)
	if added := len(out) - len(hits); added > maxStitchedSiblings {
		t.Errorf("stitched %d siblings, cap is %d", added, maxStitchedSiblings)
	}
}

// Degenerate inputs must be safe no-ops, and a figure never stitches.
func TestStitchProcedureSiblings_Degenerate(t *testing.T) {
	s := procStore()
	if got := StitchProcedureSiblings(nil, []Hit{s.Rows[1]}); len(got) != 1 {
		t.Error("nil store must be a no-op")
	}
	if got := StitchProcedureSiblings(s, nil); got != nil {
		t.Error("nil hits must stay nil")
	}
	if got := StitchProcedureSiblings(s, []Hit{}); len(got) != 0 {
		t.Error("empty hits must stay empty")
	}
	if got := StitchProcedureSiblings(s, []Hit{s.Rows[4]}); len(got) != 1 { // the figure
		t.Error("a figure must never stitch a successor")
	}
	if got := StitchProcedureSiblings(s, []Hit{{ID: "no-ordinal", Source: "document"}}); len(got) != 1 {
		t.Error("an id without an ordinal must be a no-op")
	}
	// A successor that does not exist in the store (last chunk of a doc) must not panic or add anything.
	if got := StitchProcedureSiblings(s, []Hit{s.Rows[5]}); len(got) != 1 {
		t.Error("a missing successor must be a no-op")
	}
}

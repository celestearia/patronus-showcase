package rag

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// dirEmbedder is a deterministic direction-per-instrument embedder: a focused query anchors on one instrument
// name (entityFocusQuery prepends it), so we map that instrument to a basis vector. Lets a test predict exactly
// which corpus chunk a focused per-entity search ranks nearest, without a real embedding model.
type dirEmbedder struct{ err error }

func (d dirEmbedder) Embed(_ context.Context, text string) ([]float64, error) {
	if d.err != nil {
		return nil, d.err
	}
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "aspen"):
		return []float64{1, 0, 0, 0}, nil
	case strings.Contains(low, "spruce"):
		return []float64{0, 1, 0, 0}, nil
	case strings.Contains(low, "ginkgo"):
		return []float64{0, 0, 1, 0}, nil
	case strings.Contains(low, "vine"):
		return []float64{0, 0, 0, 1}, nil
	}
	return []float64{1, 1, 1, 1}, nil
}

func contains(hits []Hit, id string) bool {
	for _, h := range hits {
		if h.ID == id {
			return true
		}
	}
	return false
}

// comparisonEntities fires only on 2+ DISTINCT instruments, canonicalises case, dedups, preserves first-seen
// order, and stays nil for single-instrument / instrument-free queries.
func TestComparisonEntities(t *testing.T) {
	cases := []struct {
		q    string
		want []string
	}{
		{"what is the difference between the Aspen and Spruce", []string{"Aspen", "Spruce"}},
		{"compare GINKGO and vine and the ginkgo", []string{"Ginkgo", "Vine"}}, // dedup + case-insensitive
		{"Aspen vs Spruce vs Ginkgo", []string{"Aspen", "Spruce", "Ginkgo"}},   // order preserved
		{"what is the Aspen", nil},       // single instrument
		{"how do I set the clock", nil},  // none
		{"", nil},                        // empty
		{"a battery status matrix", nil}, // 'aspen'/'spruce' must not match inside words
	}
	for _, c := range cases {
		got := comparisonEntities(c.q)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("comparisonEntities(%q) = %v, want %v", c.q, got, c.want)
		}
	}
}

// entityFocusQuery drops every instrument name and anchors on the kept one, keeping the intent words.
func TestEntityFocusQuery(t *testing.T) {
	got := entityFocusQuery("what is the difference between the Aspen and Spruce", "Spruce")
	low := strings.ToLower(got)
	if !strings.HasPrefix(got, "Spruce ") {
		t.Errorf("focus query must anchor on the kept instrument, got %q", got)
	}
	if strings.Contains(low, "aspen") {
		t.Errorf("focus query must drop the OTHER instrument, got %q", got)
	}
	if !strings.Contains(low, "difference") {
		t.Errorf("focus query must keep the intent words, got %q", got)
	}
}

// THE FIX: a comparison whose base hits contain only the better-documented side (Aspen) must gain the other
// side's (Spruce) own chunk from the corpus, so the model can compare grounded facts instead of refusing.
func TestPromoteEntityBalance_SurfacesMissingSide(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Arbor Aspen static bench research", Vector: []float64{1, 0, 0, 0}},
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Arbor Spruce flow electroporation scale-up", Vector: []float64{0, 1, 0, 0}},
	}}
	base := []Hit{{ID: "aspen#0"}} // averaged query got only the Aspen side
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "difference between Aspen and Spruce",
		[]string{"Aspen", "Spruce"}, base, 8, "")
	if !contains(out, "spruce#0") {
		t.Fatalf("the missing Spruce side must be promoted, got %v", idsOf(out))
	}
	if !contains(out, "aspen#0") {
		t.Errorf("the Aspen side must be retained, got %v", idsOf(out))
	}
}

// No-op guards: fewer than two entities, nil store, and nil embedder all return the hits unchanged.
func TestPromoteEntityBalance_NoOpGuards(t *testing.T) {
	store := &Store{Rows: []Hit{{ID: "aspen#0", Source: "document", Text: "Aspen", Vector: []float64{1, 0, 0, 0}}}}
	base := []Hit{{ID: "x"}}
	if got := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "what is the Aspen", []string{"Aspen"}, base, 8, ""); len(got) != 1 || got[0].ID != "x" {
		t.Errorf("single entity must be a no-op, got %v", idsOf(got))
	}
	if got := promoteEntityBalance(context.Background(), nil, dirEmbedder{}, "Aspen vs Spruce", []string{"Aspen", "Spruce"}, base, 8, ""); len(got) != 1 {
		t.Errorf("nil store must be a no-op, got %v", idsOf(got))
	}
	if got := promoteEntityBalance(context.Background(), store, nil, "Aspen vs Spruce", []string{"Aspen", "Spruce"}, base, 8, ""); len(got) != 1 {
		t.Errorf("nil embedder must be a no-op, got %v", idsOf(got))
	}
}

// An entity with no chunk of its own in the corpus contributes nothing (grounded: never invents a side).
func TestPromoteEntityBalance_AbsentEntityContributesNothing(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Arbor Aspen bench", Vector: []float64{1, 0, 0, 0}},
	}} // no Spruce chunk anywhere
	base := []Hit{{ID: "aspen#0"}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "difference between Aspen and Spruce",
		[]string{"Aspen", "Spruce"}, base, 8, "")
	for _, h := range out {
		if strings.Contains(strings.ToLower(h.Text), "spruce") {
			t.Errorf("must not fabricate a Spruce side, got %v", idsOf(out))
		}
	}
	if !contains(out, "aspen#0") {
		t.Errorf("Aspen side must remain, got %v", idsOf(out))
	}
}

// The mention filter is the balance guard: a chunk a focused vector ranks nearest but which does NOT name the
// instrument is skipped in favour of one that does — otherwise the better-documented side leaks back in.
func TestPromoteEntityBalance_MentionFilter(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Arbor Aspen bench", Vector: []float64{1, 0, 0, 0}},
		{ID: "generic", DocID: "doc:x", Source: "document", Text: "flow electroporation overview", Vector: []float64{0, 1, 0, 0}}, // nearest to Spruce query, no mention
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Arbor Spruce flow", Vector: []float64{0, 0.9, 0, 0}},     // mentions Spruce, slightly farther
	}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "difference between Aspen and Spruce",
		[]string{"Aspen", "Spruce"}, []Hit{{ID: "aspen#0"}}, 8, "")
	if contains(out, "generic") {
		t.Errorf("a chunk that does not name the instrument must not be promoted, got %v", idsOf(out))
	}
	if !contains(out, "spruce#0") {
		t.Errorf("the Spruce-mentioning chunk must be promoted, got %v", idsOf(out))
	}
}

// A figure chunk is never promoted even when it names the instrument and ranks nearest (comparisons are prose).
func TestPromoteEntityBalance_SkipsFigures(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Arbor Aspen bench", Vector: []float64{1, 0, 0, 0}},
		{ID: "sprucefig", DocID: "doc:spruce", Source: "document.figure", Text: "Spruce panel photo", Vector: []float64{0, 1, 0, 0}},
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Arbor Spruce flow", Vector: []float64{0, 0.9, 0, 0}},
	}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "Aspen vs Spruce", []string{"Aspen", "Spruce"}, []Hit{{ID: "aspen#0"}}, 8, "")
	if contains(out, "sprucefig") {
		t.Errorf("a figure must not be promoted, got %v", idsOf(out))
	}
	if !contains(out, "spruce#0") {
		t.Errorf("the Spruce text chunk must be promoted, got %v", idsOf(out))
	}
}

// Dedup: a chunk already present in the base hits is not duplicated by promotion.
func TestPromoteEntityBalance_Dedup(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Arbor Aspen bench", Vector: []float64{1, 0, 0, 0}},
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Arbor Spruce flow", Vector: []float64{0, 1, 0, 0}},
	}}
	base := []Hit{{ID: "aspen#0"}, {ID: "spruce#0"}} // Spruce already present
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "Aspen vs Spruce", []string{"Aspen", "Spruce"}, base, 8, "")
	n := 0
	for _, h := range out {
		if h.ID == "spruce#0" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("spruce#0 must appear exactly once, got %d in %v", n, idsOf(out))
	}
}

// Round-robin balance: every entity gets its TOP chunk before any entity gets its second, so a k-cap can't
// starve one side.
func TestPromoteEntityBalance_RoundRobinOrder(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Aspen primary", Vector: []float64{1, 0, 0, 0}},
		{ID: "aspen#1", DocID: "doc:aspen", Source: "document", Text: "Aspen secondary", Vector: []float64{0.9, 0.05, 0, 0}},
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Spruce primary", Vector: []float64{0, 1, 0, 0}},
		{ID: "spruce#1", DocID: "doc:spruce", Source: "document", Text: "Spruce secondary", Vector: []float64{0, 0.9, 0.05, 0}},
	}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "Aspen vs Spruce", []string{"Aspen", "Spruce"}, nil, 8, "")
	// Expect the two primaries ahead of the two secondaries.
	pos := map[string]int{}
	for i, h := range out {
		pos[h.ID] = i
	}
	if !(pos["aspen#0"] < pos["aspen#1"] && pos["spruce#0"] < pos["spruce#1"] && pos["spruce#0"] < pos["aspen#1"]) {
		t.Errorf("round-robin order violated: %v", idsOf(out))
	}
}

// The output is capped at k, and entity promotions take precedence (they lead), so an over-budget base is
// trimmed from the tail.
func TestPromoteEntityBalance_CapAtK(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "aspen#0", DocID: "doc:aspen", Source: "document", Text: "Aspen", Vector: []float64{1, 0, 0, 0}},
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Spruce", Vector: []float64{0, 1, 0, 0}},
	}}
	base := []Hit{{ID: "b0"}, {ID: "b1"}, {ID: "b2"}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "Aspen vs Spruce", []string{"Aspen", "Spruce"}, base, 3, "")
	if len(out) != 3 {
		t.Fatalf("must cap at k=3, got %d (%v)", len(out), idsOf(out))
	}
	if !contains(out, "aspen#0") || !contains(out, "spruce#0") {
		t.Errorf("both promoted sides must survive the cap, got %v", idsOf(out))
	}
}

// Fail-open: an embed error skips the affected entities rather than dropping the base hits or panicking.
func TestPromoteEntityBalance_EmbedErrorFailsOpen(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "spruce#0", DocID: "doc:spruce", Source: "document", Text: "Arbor Spruce flow", Vector: []float64{0, 1, 0, 0}},
	}}
	base := []Hit{{ID: "aspen#0"}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{err: errors.New("embed down")},
		"Aspen vs Spruce", []string{"Aspen", "Spruce"}, base, 8, "")
	if len(out) != 1 || out[0].ID != "aspen#0" {
		t.Errorf("embed error must leave the base hits unchanged, got %v", idsOf(out))
	}
}

// Scope is respected: a case-scoped comparison must not promote a document chunk (the scope filter in
// DenseSearch excludes out-of-scope sources).
func TestPromoteEntityBalance_RespectsScope(t *testing.T) {
	store := &Store{Rows: []Hit{
		{ID: "sprucedoc", DocID: "doc:spruce", Source: "document", Text: "Arbor Spruce flow", Vector: []float64{0, 1, 0, 0}},
		{ID: "aspencase", DocID: "sfcase:1", Source: "salesforce.case", Text: "Aspen case note", Vector: []float64{1, 0, 0, 0}},
		{ID: "sprucecase", DocID: "sfcase:2", Source: "salesforce.case", Text: "Spruce case note", Vector: []float64{0, 1, 0, 0}},
	}}
	out := promoteEntityBalance(context.Background(), store, dirEmbedder{}, "Aspen vs Spruce", []string{"Aspen", "Spruce"},
		[]Hit{{ID: "aspencase"}}, 8, "salesforce.case")
	if contains(out, "sprucedoc") {
		t.Errorf("a document chunk must not be promoted under a case scope, got %v", idsOf(out))
	}
	if !contains(out, "sprucecase") {
		t.Errorf("the in-scope Spruce case chunk must be promoted, got %v", idsOf(out))
	}
}

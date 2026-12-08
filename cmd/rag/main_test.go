package main

import (
	"testing"

	"patronus/pkg/retrieval"
)

// targetRetrievalDepth guards against leaf-level manual chunks crowding canonical primer chunks out of
// context. It had no tests, so neither side of its threshold was pinned.
func TestTargetRetrievalDepth(t *testing.T) {
	qa := string(retrieval.IntentDocumentQA)
	for _, tc := range []struct {
		name  string
		k     int
		style string
		deep  bool
		want  int
	}{
		{"default intent keeps a small k", 3, "procedural", false, 3},
		{"document QA expands a small k", 3, qa, false, 8},
		{"deep expands a small k", 3, "procedural", true, 8},
		{"document QA AND deep still expands once", 3, qa, true, 8},
		{"k already at the floor is untouched", 8, qa, true, 8},
		{"k above the floor is never shrunk", 12, qa, true, 12},
		{"k above the floor without QA or deep", 12, "procedural", false, 12},
		{"boundary: k=7 expands", 7, qa, false, 8},
		{"boundary: k=8 does not", 8, qa, false, 8},
		{"zero k expands under QA", 0, qa, false, 8},
		{"zero k stays zero otherwise", 0, "procedural", false, 0},
		{"negative k expands under deep rather than going lower", -1, "procedural", true, 8},
		{"unknown style behaves like the default", 3, "not-a-real-intent", false, 3},
		{"empty style behaves like the default", 3, "", false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := targetRetrievalDepth(tc.k, tc.style, tc.deep); got != tc.want {
				t.Errorf("targetRetrievalDepth(%d, %q, %v) = %d, want %d", tc.k, tc.style, tc.deep, got, tc.want)
			}
		})
	}
}

// The expansion must never REDUCE the pool: that would silently drop context the caller asked for.
func TestTargetRetrievalDepthNeverShrinksTheRequestedK(t *testing.T) {
	for k := 0; k <= 32; k++ {
		for _, style := range []string{"procedural", string(retrieval.IntentDocumentQA), "case", "prose"} {
			for _, deep := range []bool{false, true} {
				if got := targetRetrievalDepth(k, style, deep); got < k {
					t.Errorf("k=%d style=%q deep=%v shrank to %d", k, style, deep, got)
				}
			}
		}
	}
}

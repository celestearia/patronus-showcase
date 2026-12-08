package rag

import (
	"strings"
	"testing"
)

// The cap protects num_ctx. Measured before it existed: figure chunk text grew to a max of 10,367 chars
// after the vision passes, and with 4 figures attached an answer put ~10,367 tokens into a num_ctx of
// 8,192 — the prompt could not fit its own context.

func TestFigureBlockCannotOverflowTheContextWindow(t *testing.T) {
	huge := strings.Repeat("| 04/19/22 | acme | 3062 | Audit | Anti virus scan completed. |\n", 400)
	if len(huge) < 20000 {
		t.Fatalf("fixture too small to test the overflow: %d", len(huge))
	}
	hits := make([]Hit, 0, 6)
	for i := 0; i < 6; i++ { // more than hierMaxFigures, to prove the BLOCK cap also holds
		hits = append(hits, Hit{Source: "document.figure", Image: string(rune('a'+i)) + ".png", Text: huge})
	}
	ctx := buildContext(hits)
	if len(ctx) > maxFigureBlockChars+2000 { // +header text
		t.Fatalf("figure block is %d chars — the cap did not hold", len(ctx))
	}
	// ~4 chars/token: the whole block must stay far inside an 8192-token window.
	if tokens := len(ctx) / 4; tokens > 3000 {
		t.Fatalf("figure block ~%d tokens; must stay well inside num_ctx 8192", tokens)
	}
}

func TestFigureCapKeepsWholeRowsNeverHalfARow(t *testing.T) {
	// A half row reads as data and would be quoted as if complete.
	rows := strings.Repeat("| 04/19/22 3:22 PM | acme | 3062 | Audit | Anti virus scan completed. |\n", 100)
	got := capFigurePromptText(rows, 1000)
	for _, line := range strings.Split(got, "\n") {
		if line == "" || strings.HasPrefix(line, "…") {
			continue
		}
		if !strings.HasSuffix(strings.TrimSpace(line), "|") {
			t.Fatalf("a row was cut mid-cell: %q", line)
		}
	}
	if !strings.Contains(got, "truncated") {
		t.Error("a truncated figure must say so, or the model quotes a partial table as complete")
	}
}

func TestFigureCapLeavesTypicalFiguresWhole(t *testing.T) {
	// Median figure text after the vision passes is ~722 chars; p90 ~1,405. Neither may be touched.
	for _, n := range []int{722, 1405, 2400} {
		text := strings.Repeat("a", n)
		if got := capFigurePromptText(text, maxFigurePromptChars); got != text {
			t.Errorf("a %d-char figure was truncated; the cap is meant to bite only at the tail", n)
		}
	}
}

func TestFigureCapIsNotAppliedToChunkTextItself(t *testing.T) {
	// Only the PROMPT is capped. The chunk text feeds the embedding, where recall needs every value.
	huge := strings.Repeat("value ", 3000)
	hits := []Hit{{Source: "document", Text: huge, Title: "T"}}
	if ctx := buildContext(hits); len(ctx) < len(huge) {
		t.Fatal("a non-figure context block was truncated; only figure text is capped")
	}
}

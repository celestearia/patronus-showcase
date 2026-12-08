package rag

import (
	"context"
	"testing"
)

// A model that returns an empty (or whitespace-only) answer must be caught as a DISTINCT refusal (reason
// "empty_answer") — NOT passed through the grounding gate. VerifyGrounding("") returns grounded=true, which
// would otherwise ship a HIGH-confidence "(no answer)" (the reported think-exhaustion failure). A non-empty
// grounded answer is unaffected.
func TestAnswer_EmptyAnswerRefusedNotGrounded(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Title: "Ginkgo Manual",
		Text: "The clock is set from the settings menu on the touchscreen.", Vector: vec}}}
	bm25 := NewBM25(store.Rows)
	emb := fakeEmb{v: vec}
	ctx := context.Background()
	mode := QueryMode{PromptStyle: "procedural"}

	for _, out := range []string{"", "   \n\t  "} {
		res, err := Answer(ctx, store, bm25, emb, fakeGen{out: out}, "how do I set the clock", 3, mode)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused {
			t.Errorf("empty answer %q must be refused, not shipped as an answer: %+v", out, res)
		}
		if res.Reason != "empty_answer" {
			t.Errorf("empty answer %q must carry reason %q, got %q", out, "empty_answer", res.Reason)
		}
	}

	res, err := Answer(ctx, store, bm25, emb, fakeGen{out: "The clock is set from the settings menu."}, "how do I set the clock", 3, mode)
	if err != nil {
		t.Fatal(err)
	}
	if res.Refused {
		t.Errorf("a non-empty grounded answer must not be refused: %+v", res)
	}
}

// An empty answer on the BypassGrounding (prose/email) path is also caught — an empty draft is a failure, not a
// silent empty result.
func TestAnswer_EmptyAnswerRefusedOnBypassGrounding(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Text: "case notes", Vector: vec}}}
	res, err := Answer(context.Background(), store, NewBM25(store.Rows), fakeEmb{v: vec}, fakeGen{out: ""},
		"draft an email", 3, QueryMode{PromptStyle: "prose_generation", BypassGrounding: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Refused || res.Reason != "empty_answer" {
		t.Errorf("an empty draft must be refused with reason empty_answer, got %+v", res)
	}
	if res.Drafted {
		t.Errorf("an empty reply must not be flagged Drafted, got %+v", res)
	}
}

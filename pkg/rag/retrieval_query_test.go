package rag

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// recordingEmb captures the string it was asked to embed, so a test can prove WHICH query drove retrieval.
type recordingEmb struct {
	v        []float64
	sawQuery string
}

func (r *recordingEmb) Embed(_ context.Context, q string) ([]float64, error) {
	r.sawQuery = q
	return r.v, nil
}

// recordingGen captures the question + context it was asked to generate from.
type recordingGen struct {
	out         string
	sawQuestion string
	sawContext  string
}

func (r *recordingGen) Generate(_ context.Context, question, context_, _ string) (string, error) {
	r.sawQuestion, r.sawContext = question, context_
	return r.out, nil
}

// RetrievalQuery splits the SEARCH string from the GENERATION prompt: an email draft retrieves on the resolved
// topic ("how do you set the clock on a Ginkgo") while the draft is still generated from the engineer's original
// compose instruction ("write an email about the above answer").
func TestRetrievalQueryOverride(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Title: "Ginkgo Manual",
		Text: "The clock is set from the settings menu on the touchscreen.", Vector: vec}}}
	emb := &recordingEmb{v: vec}
	gen := &recordingGen{out: "Subject: Clock\n\nDrafted body."}

	res, err := Answer(context.Background(), store, NewBM25(store.Rows), emb, gen,
		"write an email about the above answer", 1,
		QueryMode{BypassGrounding: true, RetrievalQuery: "how do you set the clock on a Ginkgo"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Refused {
		t.Fatalf("unexpected refusal: %+v", res)
	}
	if emb.sawQuery != "how do you set the clock on a Ginkgo" {
		t.Errorf("search must embed the RetrievalQuery override, embedded %q", emb.sawQuery)
	}
	if gen.sawQuestion != "write an email about the above answer" {
		t.Errorf("generation must use the ORIGINAL question, got %q", gen.sawQuestion)
	}
}

// An empty RetrievalQuery is the default: retrieval falls back to the question itself.
func TestRetrievalQueryEmptyUsesQuestion(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Text: "clock settings", Vector: vec}}}
	emb := &recordingEmb{v: vec}
	gen := &recordingGen{out: "body text"}

	if _, err := Answer(context.Background(), store, NewBM25(store.Rows), emb, gen,
		"how do you set the clock", 1, QueryMode{BypassGrounding: true}); err != nil {
		t.Fatal(err)
	}
	if emb.sawQuery != "how do you set the clock" {
		t.Errorf("with no override, search must embed the question, embedded %q", emb.sawQuery)
	}
}

// SECURITY: the override is applied AFTER the input gate, so a bad ORIGINAL prompt is still caught even when
// the override is benign — the override only ever feeds similarity search, never the gate or generation.
func TestRetrievalQueryOverrideDoesNotBypassInputGate(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Text: "clock settings", Vector: vec}}}
	emb := &recordingEmb{v: vec}
	gen := &recordingGen{out: "body"}

	// Original prompt "ab" is below minQueryChars; a valid override must NOT rescue it.
	res, err := Answer(context.Background(), store, NewBM25(store.Rows), emb, gen, "ab", 1,
		QueryMode{BypassGrounding: true, RetrievalQuery: "how do you set the clock on a Ginkgo"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Refused {
		t.Errorf("a too-short ORIGINAL prompt must refuse regardless of a valid override, got %+v", res)
	}
	if emb.sawQuery != "" {
		t.Errorf("a refused input must never reach retrieval; embedded %q", emb.sawQuery)
	}
}

// REGRESSION — the cap was applied BEFORE entity normalization, and normalization GROWS what it rewrites
// ("case 2824" -> "Case 00002824", four characters longer each time). A prompt that is mostly case shorthand
// — a pasted list of cases, which an engineer really does paste — expanded back past the embedder's context
// window after the cap had already run, which is the one thing the cap exists to prevent. Named for the bug.
func TestRetrievalQueryStaysInBudgetAfterEntityNormalization(t *testing.T) {
	vec := []float64{1, 0, 0}
	rows := []Hit{{ID: "d0", Source: "document", Title: "Ginkgo Manual", Text: "clock", Vector: vec}}
	// 400 real cases in the registry, so every shorthand reference in the prompt actually expands.
	var prompt string
	for i := 1; i <= 400; i++ {
		num := fmt.Sprintf("%08d", i)
		rows = append(rows, Hit{ID: "c" + num, Source: "salesforce.case", CaseNumber: num, Text: "case " + num, Vector: vec})
		prompt += fmt.Sprintf("case %d ", i)
	}
	store := &Store{Rows: rows}
	emb := &recordingEmb{v: vec}
	gen := &recordingGen{out: "An answer about the clock."}

	if _, err := Answer(context.Background(), store, NewBM25(store.Rows), emb, gen, prompt+"what do these have in common", 1,
		QueryMode{BypassGrounding: true}); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(emb.sawQuery)); n > maxRetrievalQueryChars {
		t.Errorf("the embedder was handed %d runes, over the %d budget — normalization expanded the query "+
			"after it was capped", n, maxRetrievalQueryChars)
	}
	// And normalization must still have HAPPENED: capping first would also have been "in budget".
	if !strings.Contains(emb.sawQuery, "Case 00000") {
		t.Errorf("case shorthand was not canonicalized in the retrieval query: %q", emb.sawQuery)
	}
}

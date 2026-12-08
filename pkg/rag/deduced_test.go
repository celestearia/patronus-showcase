package rag

import (
	"context"
	"strings"
	"testing"
)

func TestIsDeduced(t *testing.T) {
	yes := []string{
		"DEDUCED: No, it will not run without the import.",
		"  DEDUCED: with leading spaces",
		"\n\nDEDUCED:\nafter newlines",
		"DEDUCED:", // sentinel only
	}
	no := []string{
		"",
		"A normal answer.",
		"The manual mentions DEDUCED: mid-sentence, not leading.",
		"DEDUCED without a colon is not the marker.",
		"[[PROTEGO]] a ward, not a deduction",
	}
	for _, s := range yes {
		if !IsDeduced(s) {
			t.Errorf("IsDeduced(%q) = false, want true", s)
		}
	}
	for _, s := range no {
		if IsDeduced(s) {
			t.Errorf("IsDeduced(%q) = true, want false", s)
		}
	}
}

func TestStripDeduced(t *testing.T) {
	cases := []struct{ in, want string }{
		{"DEDUCED: No, it will not run.", "No, it will not run."},
		{"\n\nDEDUCED:\n\nBody text.", "Body text."},
		{"DEDUCED:", ""},
		{"A normal answer.", "A normal answer."},                         // no-op
		{"a quote of DEDUCED: mid-text", "a quote of DEDUCED: mid-text"}, // only strips a LEADING marker
	}
	for _, c := range cases {
		if got := StripDeduced(c.in); got != c.want {
			t.Errorf("StripDeduced(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// runStripper feeds pieces through the incremental stripper and returns the concatenated forwarded output.
func runStripper(pieces []string) string {
	var out strings.Builder
	w, f := leadingSentinelStripper(DeducedSentinel, func(s string) { out.WriteString(s) })
	for _, p := range pieces {
		w(p)
	}
	f()
	return out.String()
}

func TestLeadingSentinelStripper(t *testing.T) {
	cases := []struct {
		name   string
		pieces []string
		want   string
	}{
		{"marker in one piece", []string{"DEDUCED: No, it will not run."}, "No, it will not run."},
		{"marker split across pieces", []string{"DED", "UCED: ", "hi there"}, "hi there"},
		{"marker after leading newlines", []string{"\n\nDEDUCED:\nBody"}, "Body"},
		{"no marker, long enough to decide", []string{"Just a normal answer here."}, "Just a normal answer here."},
		{"no marker, streamed in small pieces", []string{"Ju", "st ", "a normal ", "answer"}, "Just a normal answer"},
		{"marker only", []string{"DEDUCED:"}, ""},
		{"short answer flushed (< sentinel length)", []string{"No."}, "No."},
		{"empty answer", []string{}, ""},
		{"ward passes through untouched", []string{"[[PROTEGO]] warded"}, "[[PROTEGO]] warded"},
		{"near-miss prefix passes through", []string{"DEDUCED without a colon here"}, "DEDUCED without a colon here"},
		{"empty pieces are ignored", []string{"", "DEDUCED: ", "", "ok"}, "ok"},
	}
	for _, c := range cases {
		if got := runStripper(c.pieces); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// A nil sink must yield no-op funcs (no panic) — AnswerStream may be called with onContent == nil.
func TestLeadingSentinelStripper_NilSink(t *testing.T) {
	w, f := leadingSentinelStripper(DeducedSentinel, nil)
	w("DEDUCED: anything")
	w(" more")
	f() // must not panic
}

// End-to-end through Answer: a model reply that LEADS with the sentinel is flagged Deduced, has the marker
// stripped from the answer, and — crucially — still had to PASS the grounding gate. An ungrounded deduction is
// refused all the same (the marker labels; it never loosens grounding), and an unmarked answer is not flagged.
func TestAnswer_DeducedMarker(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Title: "Ginkgo Manual",
		Text: "A processing assembly must be imported into the registry before the instrument will run it.", Vector: vec}}}
	bm25 := NewBM25(store.Rows)
	emb := fakeEmb{v: vec}
	ctx := context.Background()
	mode := QueryMode{PromptStyle: "procedural"}

	grounded := fakeGen{out: "DEDUCED: A processing assembly must be imported into the registry, so it will not run without the import."}
	res, err := Answer(ctx, store, bm25, emb, grounded, "can a non-imported processing assembly run", 3, mode)
	if err != nil {
		t.Fatal(err)
	}
	if res.Refused {
		t.Fatalf("a grounded deduction must not refuse: %+v", res)
	}
	if !res.Deduced {
		t.Errorf("res.Deduced must be true when the model leads with the sentinel")
	}
	if strings.Contains(res.Answer, DeducedSentinel) {
		t.Errorf("the sentinel must be stripped from the answer, got %q", res.Answer)
	}

	ungrounded := fakeGen{out: "DEDUCED: Yes, bananas quantum helicopter parachute avalanche."}
	res2, _ := Answer(ctx, store, bm25, emb, ungrounded, "can a non-imported processing assembly run", 3, mode)
	if !res2.Refused {
		t.Errorf("an UNGROUNDED deduction must still be refused — the marker must not loosen grounding, got %+v", res2)
	}

	unmarked := fakeGen{out: "A processing assembly must be imported into the registry to run."}
	res3, _ := Answer(ctx, store, bm25, emb, unmarked, "how do I add a processing assembly", 3, mode)
	if res3.Deduced {
		t.Errorf("an unmarked answer must not be flagged deduced, got %+v", res3)
	}
	if res3.Refused {
		t.Errorf("a normal grounded answer must not refuse, got %+v", res3)
	}
}

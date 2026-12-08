package rag

import (
	"context"
	"testing"
)

// splitThought must pull EVERY reasoning block out of the answer (AG's original kept only the first while
// stripping all — losing content on a multi-block trace) and leave clean answer text for the grounding gate.
func TestSplitThought(t *testing.T) {
	cases := []struct {
		name              string
		in                string
		wantThought, want string
	}{
		{"single think", "<think>because sky scatters blue</think>\nThe sky is blue.", "because sky scatters blue", "The sky is blue."},
		{"thought variant", "<thought>reasoning</thought>Answer.", "reasoning", "Answer."},
		{"no tags", "Just a plain grounded answer.", "", "Just a plain grounded answer."},
		{"multiple blocks joined", "<think>a</think>mid <think>b</think>end", "a\n\nb", "mid end"},
		{"empty thought trimmed", "<think>   </think>Answer.", "", "Answer."},
		{"empty input", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotT, gotA := splitThought(c.in)
			if gotT != c.wantThought || gotA != c.want {
				t.Errorf("splitThought(%q) = (%q, %q), want (%q, %q)", c.in, gotT, gotA, c.wantThought, c.want)
			}
		})
	}
}

// The reasoning trace must reach AnswerResult.Thought, and the grounding gate must run on the CLEAN answer —
// i.e. reasoning text (ungrounded by nature) must not drag a genuine answer below the grounding floor.
func TestAnswer_ThoughtSeparatedBeforeGrounding(t *testing.T) {
	store := &Store{Rows: []Hit{{
		ID: "c1", Source: "salesforce.case", Title: "Case 00003398: boot fault", CaseNumber: "00003398",
		Text: "The Ginkgo would not boot. Reseat the SBC board to clear the boot fault.", Vector: []float64{1, 0},
	}}}
	bm25 := NewBM25(store.Rows)
	emb := fakeEmb{v: []float64{1, 0}} // aligned → dense near → passes the gate
	// The model wraps its reasoning in <think> (as OllamaChat.Generate does for message.thinking); the answer
	// itself is grounded in the chunk. The reasoning is deliberately NOT grounded — it must be split off first.
	gen := fakeGen{out: "<think>The customer's Ginkgo won't boot; unrelated musings about xyzzy.</think>\nReseat the SBC board to clear the boot fault."}
	res, err := Answer(context.Background(), store, bm25, emb, gen, "how do I fix the boot fault", 5, QueryMode{GroundingFloor: 0.4})
	if err != nil {
		t.Fatal(err)
	}
	if res.Refused {
		t.Fatalf("answer must not refuse — reasoning was split off before grounding, got %+v", res)
	}
	if res.Thought != "The customer's Ginkgo won't boot; unrelated musings about xyzzy." {
		t.Errorf("Thought not captured: %q", res.Thought)
	}
	if res.Answer != "Reseat the SBC board to clear the boot fault." {
		t.Errorf("Answer should be the clean (reasoning-free) text, got %q", res.Answer)
	}
}

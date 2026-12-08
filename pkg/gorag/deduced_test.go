package gorag

import (
	"context"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// A grounded DEDUCTION (the answer model leads with the deduction sentinel) maps to MEDIUM confidence with a
// "verify" note, and the sentinel never leaks into a rendered block. Mirrors the Drafted → model_only mapping.
func TestGenerateChat_DeducedMarksMediumConfidence(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Title: "Ginkgo Manual",
		Text: "A processing assembly must be imported into the registry before the instrument will run it.", Vector: vec}}}
	emb := &recEmb{v: vec}
	gen := &recGen{out: "DEDUCED: A processing assembly must be imported into the registry, so it will not run without the import."}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: emb, gen: gen, k: 3}

	ans, err := rt.GenerateChat(context.Background(), llm.ChatRequest{
		Prompt:     "can a non-imported processing assembly run",
		PromptType: "troubleshoot",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Confidence != "medium" {
		t.Errorf("a deduced answer must be medium confidence, got %q", ans.Confidence)
	}
	var hasNote bool
	for _, b := range ans.Blocks {
		if b.Type == "note" && strings.Contains(b.Text, "Deduced from the retrieved context") {
			hasNote = true
		}
		if strings.Contains(b.Text, rag.DeducedSentinel) {
			t.Errorf("the sentinel must not appear in any rendered block: %q", b.Text)
		}
	}
	if !hasNote {
		t.Errorf("a deduced answer must carry the verify note, blocks=%+v", ans.Blocks)
	}
}

// A normal grounded answer (no sentinel) stays HIGH confidence with no deduced note — the marker is opt-in.
func TestGenerateChat_UnmarkedStaysHighConfidence(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Title: "Ginkgo Manual",
		Text: "A processing assembly must be imported into the registry before the instrument will run it.", Vector: vec}}}
	emb := &recEmb{v: vec}
	gen := &recGen{out: "A processing assembly must be imported into the registry to run."}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: emb, gen: gen, k: 3}

	ans, err := rt.GenerateChat(context.Background(), llm.ChatRequest{Prompt: "how do I add a processing assembly", PromptType: "troubleshoot"})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Confidence != "high" {
		t.Errorf("an unmarked grounded answer must be high confidence, got %q", ans.Confidence)
	}
	for _, b := range ans.Blocks {
		if strings.Contains(b.Text, "Deduced from the retrieved context") {
			t.Errorf("an unmarked answer must not carry the deduced note: %q", b.Text)
		}
	}
}

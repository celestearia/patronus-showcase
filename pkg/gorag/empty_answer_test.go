package gorag

import (
	"context"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// toggleGen is a Generator+ThinkToggler test double: it returns thinkOut when reasoning is on and noThinkOut when
// off, so a test can model "reasoning produced nothing, but a reasoning-off retry answers".
type toggleGen struct {
	thinkOut   string
	noThinkOut string
	think      bool
}

func (g toggleGen) Generate(_ context.Context, _, _, _ string) (string, error) {
	if g.think {
		return g.thinkOut, nil
	}
	return g.noThinkOut, nil
}

func (g toggleGen) WithThink(t bool) rag.Generator { g.think = t; return g }

// The reported failure: think ON produced NO answer (reasoning exhausted the budget). The gateway must NOT ship
// a high-confidence "(no answer)" — it retries with reasoning OFF, delivers the grounded answer, and notes that
// reasoning was dropped.
func TestGenerateChat_EmptyAnswerRetriesWithoutReasoning(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Title: "Vine Manual",
		Text: "A processing assembly must be imported into the registry before the instrument will run it.", Vector: vec}}}
	gen := toggleGen{thinkOut: "", noThinkOut: "A processing assembly must be imported into the registry to run.", think: true}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: &recEmb{v: vec}, gen: gen, k: 3}

	yes := true
	ans, err := rt.GenerateChat(context.Background(), llm.ChatRequest{
		Prompt: "how do I add a processing assembly", PromptType: "troubleshoot", Think: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Confidence == "refusal" {
		t.Fatalf("the reasoning-off retry should have recovered a grounded answer, got a refusal: %+v", ans)
	}
	var hasAnswer, hasNote, hasNoAnswerPlaceholder bool
	for _, b := range ans.Blocks {
		if strings.Contains(b.Text, "processing assembly must be imported") {
			hasAnswer = true
		}
		if b.Type == "note" && strings.Contains(b.Text, "without extended reasoning") {
			hasNote = true
		}
		if strings.Contains(b.Text, "(no answer)") {
			hasNoAnswerPlaceholder = true
		}
	}
	if !hasAnswer {
		t.Errorf("the recovered answer must render, blocks=%+v", ans.Blocks)
	}
	if !hasNote {
		t.Errorf("must note that extended reasoning was dropped, blocks=%+v", ans.Blocks)
	}
	if hasNoAnswerPlaceholder {
		t.Errorf("must never render the '(no answer)' placeholder, blocks=%+v", ans.Blocks)
	}
}

// think ON, and the reasoning-off retry ALSO yields nothing → an explicit, actionable refusal (points the user
// at Think), never a high-confidence "(no answer)".
func TestGenerateChat_EmptyAnswerFallbackWhenRetryAlsoEmpty(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Text: "x y z content", Vector: vec}}}
	gen := toggleGen{thinkOut: "", noThinkOut: "", think: true}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: &recEmb{v: vec}, gen: gen, k: 3}

	yes := true
	ans, err := rt.GenerateChat(context.Background(), llm.ChatRequest{
		Prompt: "how do I set the clock", PromptType: "troubleshoot", Think: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Confidence != "refusal" {
		t.Errorf("a double-empty result must be a refusal, got %q", ans.Confidence)
	}
	joined := ""
	for _, b := range ans.Blocks {
		joined += b.Text
	}
	if strings.Contains(joined, "(no answer)") {
		t.Errorf("must NOT render the '(no answer)' placeholder, got %q", joined)
	}
	if !strings.Contains(joined, "Think") {
		t.Errorf("the failure message must point the engineer at Think, got %q", joined)
	}
}

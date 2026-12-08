package gorag

import (
	"context"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// The compose card builds the email body from every block of the answer, so a note block the gateway appends
// is pasted into the bottom of the email the engineer sends. The boilerplate "Draft email — review it…" note
// was exactly that: a sentence the card already prints in its own banner, going out to a customer. Draft=true
// + confidence=model_only carry the signal structurally.
func TestGenerateChat_EmailDraftCarriesNoBoilerplateNote(t *testing.T) {
	ans := draftAnswer(t, "Subject: Your Aspen\n\nDear Dr Hale,\n\nThe clock battery is losing charge.\n\nRegards,")
	if !ans.Draft {
		t.Fatal("the answer is not marked as a draft, so the client will not render the compose card")
	}
	if ans.Confidence != "model_only" {
		t.Errorf("confidence = %q, want model_only — the structural signal that replaced the note", ans.Confidence)
	}
	for _, b := range ans.Blocks {
		if b.Type == "note" {
			t.Errorf("an email draft carries a note block that would be pasted into the email body: %q", b.Text)
		}
	}
}

// The OTHER drafting intent (prose_generation) is not rendered in the compose card, so it keeps its note.
// Removing it everywhere would have dropped the "this is not from your documents" warning from plain drafts.
func TestGenerateChat_ProseDraftKeepsItsDraftedNote(t *testing.T) {
	ans := proseAnswer(t, "Here is a short note you could send on.")
	var found bool
	for _, b := range ans.Blocks {
		if b.Type == "note" && strings.Contains(b.Text, "not from your documents") {
			found = true
		}
	}
	if !found {
		t.Errorf("a prose draft lost its Drafted note, blocks=%+v", ans.Blocks)
	}
}

// The audience backstop has to REACH the client: a draft that instructs the customer in internal work gets
// an advisory note block and loses its confidence. Without this the check could fire in pkg/rag and never be
// shown — a guardrail nothing reports.
func TestGenerateChat_EmailDraftAdvisesWhenItLeaksAnInternalProcedure(t *testing.T) {
	ans := draftAnswer(t, "Subject: Your Aspen\n\nDear Dr Hale,\n\n1. Please remove the rear panel.\n"+
		"2. Replace the coin cell on the logic board.\n\nRegards,")
	var advisory string
	for _, b := range ans.Blocks {
		if b.Type == "note" && strings.Contains(strings.ToLower(b.Text), "internal procedure") {
			advisory = b.Text
		}
	}
	if advisory == "" {
		t.Fatalf("no advisory reached the client for a draft carrying a service procedure, blocks=%+v", ans.Blocks)
	}
	if !strings.Contains(advisory, "may need to attend") {
		t.Errorf("the advisory does not tell the engineer what to write instead: %q", advisory)
	}
}

// draftAnswer / proseAnswer run one turn through the real runtime at the two customer-facing intents, with
// the model's reply fixed, so these tests assert the GATEWAY's handling of it rather than a model's mood.
func draftAnswer(t *testing.T, reply string) llm.Answer {
	t.Helper()
	return answerForPrompt(t, "write an email to the customer about the clock fault", reply)
}

func proseAnswer(t *testing.T, reply string) llm.Answer {
	t.Helper()
	return answerForPrompt(t, "draft a short note about the clock fault", reply)
}

func answerForPrompt(t *testing.T, prompt, reply string) llm.Answer {
	t.Helper()
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Title: "Aspen Manual",
		Text: "The real-time clock is backed by a coin cell on the single-board computer.", Vector: vec}}}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: &recEmb{v: vec}, gen: &recGen{out: reply}, k: 3}
	ans, err := rt.GenerateChat(context.Background(), llm.ChatRequest{Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	return ans
}

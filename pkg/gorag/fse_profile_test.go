package gorag

import (
	"context"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

func TestSenderIdentityBlock(t *testing.T) {
	if got := senderIdentityBlock("", ""); got != "" {
		t.Errorf("no name → empty block, got %q", got)
	}
	if got := senderIdentityBlock("   ", "FSE"); got != "" {
		t.Errorf("whitespace-only name → empty block, got %q", got)
	}
	full := senderIdentityBlock("Aria Celeste", "Field Service Engineer")
	if !strings.Contains(full, "Aria Celeste, Field Service Engineer") || !strings.Contains(full, "[Your name]") {
		t.Errorf("name+role block must name the signer and reject the placeholder, got %q", full)
	}
	nameOnly := senderIdentityBlock("Aria", "")
	if !strings.Contains(nameOnly, "Aria") || strings.Contains(nameOnly, "Aria,") {
		t.Errorf("name-only block must not append an empty role, got %q", nameOnly)
	}
}

// An email draft with a saved profile injects the SIGN-OFF IDENTITY into the generation context so the composer
// signs with the real name/role instead of a placeholder.
func TestGenerateChat_EmailDraftSignsWithProfile(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Text: "notes about the Aspen clock", Vector: vec}}}
	gen := &recGen{out: "Subject: Update\n\nDear [Name],\n\nHere is the update.\n\nAria Celeste\nField Service Engineer"}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: &recEmb{v: vec}, gen: gen, k: 1}

	_, err := rt.GenerateChat(context.Background(), llm.ChatRequest{
		Prompt: "draft an email to the customer", PromptType: "email_draft",
		SenderName: "Aria Celeste", SenderRole: "Field Service Engineer",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gen.sawContext, "SIGN-OFF IDENTITY") || !strings.Contains(gen.sawContext, "Aria Celeste, Field Service Engineer") {
		t.Errorf("the email context must carry the sender identity, got %q", gen.sawContext)
	}
}

// An email draft with NO profile (unset) injects no sign-off directive — the composer keeps its placeholder.
func TestGenerateChat_EmailDraftNoProfileKeepsPlaceholder(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &rag.Store{Rows: []rag.Hit{{ID: "d0", Source: "document", Text: "notes about the Aspen clock", Vector: vec}}}
	gen := &recGen{out: "Subject: Update\n\nDear [Name],\n\nHere is the update.\n\n[Your name]"}
	rt := &Runtime{store: store, bm25: rag.NewBM25(store.Rows), emb: &recEmb{v: vec}, gen: gen, k: 1}

	if _, err := rt.GenerateChat(context.Background(), llm.ChatRequest{
		Prompt: "draft an email to the customer", PromptType: "email_draft",
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gen.sawContext, "SIGN-OFF IDENTITY") {
		t.Errorf("no profile → no sign-off directive, got %q", gen.sawContext)
	}
}

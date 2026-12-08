// Ollama-backed query condensation for the Go-native chat path.
//
// BUSINESS PURPOSE: provide rag.Condense its model call — a LIGHT base model that rewrites a follow-up into
// a standalone retrieval query. Deliberately NOT the fine-tuned answer model: that model is trained to
// answer grounded questions, not to rewrite (see the ornith model-roles note), so a separate, configurable
// model runs the rewrite. The output is only a retrieval query and re-enters the full grounded pipeline.
// CRITICALITY: MED (multi-turn recall; fail-open — a rewrite error degrades to single-turn). DEPENDS ON:
// Ollama /api/chat, pkg/rag (Condense/Turn), pkg/llm (ChatTurn).
package gorag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// maxCondenseTurns bounds how much history the rewrite sees: the recent turns resolve the references; older
// ones only add tokens and latency. Applied newest-first so the last exchanges always survive the cap.
const maxCondenseTurns = 8

// condenseClient calls a light base model over Ollama to rewrite a follow-up into a standalone query.
type condenseClient struct {
	baseURL string
	model   string
	client  *http.Client
}

func newCondenseClient(baseURL, model string) condenseClient {
	if strings.TrimSpace(model) == "" {
		model = "ornith:latest"
	}
	return condenseClient{baseURL: baseURL, model: model, client: &http.Client{Timeout: 60 * time.Second}}
}

// gen is a rag.CondenseGen: one non-streaming chat call, temperature 0, short output. Errors propagate so
// rag.Condense falls open to the raw follow-up (never worse than the single-turn path).
func (c condenseClient) gen(ctx context.Context, system, user string) (string, error) {
	payload := map[string]any{
		"model":      c.model,
		"stream":     false,
		"keep_alive": "30m",
		"think":      false,
		"options":    map[string]any{"num_ctx": 4096, "num_predict": 256, "temperature": 0.0, "seed": 42},
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("condense: ollama status %d", resp.StatusCode)
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Message.Content), nil
}

// toRagTurns converts the browser-threaded history to rag.Turn, keeping the last maxCondenseTurns non-empty
// turns.
func toRagTurns(history []llm.ChatTurn) []rag.Turn {
	if len(history) > maxCondenseTurns {
		history = history[len(history)-maxCondenseTurns:]
	}
	out := make([]rag.Turn, 0, len(history))
	for _, t := range history {
		if strings.TrimSpace(t.Content) == "" {
			continue
		}
		out = append(out, rag.Turn{Role: t.Role, Content: t.Content})
	}
	return out
}

// historyCharsPerTurn caps how much of each prior turn is woven into a draft/answer context. A prior grounded
// answer can be long; the model needs the gist to resolve a reference, not the whole transcript.
const historyCharsPerTurn = 1500

// formatConversation renders the recent turns as neutral, role-labelled reference text under a caller-supplied
// header. Each turn is truncated (rune-safe) to bound the prompt; the turns are UNTRUSTED browser text, so the
// preamble's injection/ward rules still govern how the model may use them. Shared by the email draft (weave the
// case facts) and the grounded answer path (resolve a back-reference / keep a natural thread).
func formatConversation(turns []rag.Turn, header string) string {
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\n")
	for _, t := range turns {
		role := "Engineer"
		if strings.EqualFold(strings.TrimSpace(t.Role), "assistant") {
			role = "Assistant"
		}
		content := strings.TrimSpace(t.Content)
		if runes := []rune(content); len(runes) > historyCharsPerTurn {
			content = string(runes[:historyCharsPerTurn]) + "…"
		}
		b.WriteString(role)
		b.WriteString(": ")
		b.WriteString(content)
		b.WriteString("\n")
	}
	return b.String()
}

// formatConversationForEmail is the email-draft header over the shared formatter: the turns are reference the
// draft should be about ("write an email about the above answer").
func formatConversationForEmail(turns []rag.Turn) string {
	return formatConversation(turns, "Earlier in this conversation (reference for the draft):")
}

// senderIdentityBlock renders a directive telling the composer whom to sign the email as, from the FSE's saved
// profile. Empty when no name is set — the persona then keeps its "[Your name]" placeholder fallback.
func senderIdentityBlock(name, role string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	who := name
	if role = strings.TrimSpace(role); role != "" {
		who = name + ", " + role
	}
	return "SIGN-OFF IDENTITY — sign this email as: " + who + ". Use this exact name/role in the closing " +
		"signature; do NOT use a placeholder like [Your name]."
}

// lastExchange returns the most recent user+assistant exchange (the last two turns). A back-reference email
// ("draft an email about the above") is about the IMMEDIATELY preceding answer, so both the retrieval-topic
// condense and the woven context use only this — the full thread would let an earlier, more specific topic
// (another case) hijack the draft.
func lastExchange(turns []rag.Turn) []rag.Turn {
	if len(turns) <= 2 {
		return turns
	}
	return turns[len(turns)-2:]
}

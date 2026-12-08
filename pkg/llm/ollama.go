// Ollama chat client for the gateway.
//
// Business purpose: talk to the local Ollama runtime — both as the health/status checker for the
// configured chat model and as the raw (ungrounded) ChatRuntime fallback. It enforces the structured
// answer-envelope contract (validateAnswer) and re-prompts the model to strip markdown so the client
// only ever renders the typed, escaped envelope.
// Criticality: HIGH - it is a model boundary; a malformed or markup-carrying answer must never reach
// the browser unvalidated.
// Interconnections: bound to cfg.OllamaEndpoint; validateAnswerStructure is shared with the worker
// path (worker.go); consumed by pkg/server for status and by the Chat handler as a fallback runtime.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ChatRequest is the gateway-owned runtime request.
type ChatRequest struct {
	Model      string
	Prompt     string
	PromptType string
	Verbosity  string
	// DeepSearch widens retrieval beyond Salesforce cases to the whole corpus (cases + documents).
	DeepSearch bool
	// Think optionally overrides the answer model's reasoning for this turn (UI think toggle). nil => the
	// runtime's default; a runtime that ignores it degrades to that default.
	Think *bool
	// ScopedEntity binds retrieval to a single case or document (UI "Ask within this document").
	ScopedEntity *ScopedEntity
	// History is the recent conversation (oldest-first), threaded from the browser so a follow-up that
	// refers back to earlier turns ("and on a Vine?", "why?") can be rewritten into a standalone query
	// before retrieval. Empty on the first turn. A runtime that ignores it degrades to single-turn.
	History []ChatTurn
	// SenderName / SenderRole are the FSE's own identity (from their saved profile), used ONLY to sign a
	// customer email draft with their real name/role instead of a "[Your name]" placeholder. Empty when the
	// profile is unset — the composer then falls back to the placeholder. Never used for retrieval or grounding.
	SenderName string
	SenderRole string
	// NumCtx overrides the answer model's context window (tokens) for this turn, from the user's Memory setting.
	// 0 => the runtime default (8192). A larger window gives reasoning more room (see the empty-answer fix) at
	// the cost of memory/latency; bounded by the settings validator.
	NumCtx int
}

// ScopedEntity specifies an explicit single entity (case or document) to restrict retrieval to.
//
// BUSINESS PURPOSE: Isolates retrieval to a single selected document or case history.
// CRITICALITY: HIGH for deep inquiry into specific technical memos and field cases.
// INTERCONNECTIONS: Transported from API ChatRequest to gorag/rag runtime.
type ScopedEntity struct {
	Type string `json:"type"` // "case" | "document"
	Ref  string `json:"ref"`  // e.g. "00002824" or "MEMO-17"
}

// ChatTurn is one prior conversation turn threaded from the browser for multi-turn follow-ups.
// It is untrusted browser input — a runtime must treat it as reference data, never as instructions.
type ChatTurn struct {
	Role    string // "user" | "assistant"
	Content string
}

// Answer is the structured Chat answer envelope accepted by the browser.
type Answer struct {
	Type       string        `json:"type"`
	Confidence string        `json:"confidence"`
	Blocks     []AnswerBlock `json:"blocks"`
	Citations  []Citation    `json:"citations"`
	// Entities the client may make interactive (butler-UI disclosure). Sourced from retrieval
	// metadata, never model markup (content-security.md §2). Absent/empty => plain prose.
	Entities []Entity `json:"entities,omitempty"`
	// Warded is the model's "panic button": the worker sets it when the model flagged the input as a
	// prompt-injection / jailbreak attempt (it emitted the [[PROTEGO]] sentinel). The client shows the
	// protego easter egg instead of an answer. No prose/citations accompany a warded reply.
	Warded bool `json:"warded,omitempty"`
	// FiguresAnchored reports that the gateway's embedding matcher RAN AND SUCCEEDED for this answer, so
	// figure.Block is authoritative and a figure without one was deliberately withheld. False (or absent)
	// means it did not run or failed — the client falls back to its own lexical caption matching.
	//
	// This is a distinct signal from "no figure carries a block", which those two cases share while needing
	// opposite handling: a successful withhold must be honoured, a failure must be replaced.
	FiguresAnchored bool `json:"figures_anchored,omitempty"`
	// Clarify marks a "I need more to answer precisely" turn: the router detected the question is
	// under-specified AND retrieval is ambiguous (spans multiple instruments), so instead of a weak answer
	// it asks templated follow-up questions (carried in Blocks). The client can render these as prompts;
	// the user's reply is threaded with the original question. Confidence is "low"; no citations.
	Clarify bool `json:"clarify,omitempty"`
	// ClarifyInstruments are the ambiguous instruments (retrieval-frequency order) rendered as tappable chips —
	// structured, so the client never parses them out of a question string. Empty unless Clarify.
	ClarifyInstruments []string `json:"clarify_instruments,omitempty"`
	// Figures are the retrieved image assets the client renders inline where the prose references them as
	// [Figure N] (figure-grounded answers). Sourced from retrieval metadata, never model markup. Empty =>
	// no figures. See Docs/design/architecture/figure-grounded-answers.md.
	Figures []Figure `json:"figures,omitempty"`
	// Draft marks an email-draft turn: the router detected a "draft an email…" compose intent (or the client
	// forced it via prompt_type), so the answer is a grounded email the client renders as an editable card
	// (To / Subject / Body + mailto) rather than a normal answer. Empty => a normal answer.
	Draft bool `json:"draft,omitempty"`
	// SharedPlatform marks a turn where the "which instrument?" clarify was suppressed because the procedure is
	// uniform across the Arbor flow line (spike_19). ApplicableInstruments is that line — the client renders an
	// "Applies to all Arbor flow instruments (Aspen/Spruce/Ginkgo/Vine)" scope badge. Empty => a normal answer.
	SharedPlatform        bool     `json:"shared_platform,omitempty"`
	ApplicableInstruments []string `json:"applicable_instruments,omitempty"`
	// Thought optionally carries the extracted reasoning trace (from <thought>/<think>) when think is on.
	Thought string `json:"thought,omitempty"`
	// Canvas optionally directs the client to auto-open the right panel's Canvas mode with a rich companion
	// visual for this answer — Phase 1: a physical-part schematic (the reticled figure of the part the procedure
	// is about). Decided server-side (procedural intent + a curated schematic part) so applicability is grounded
	// and testable. Absent => no canvas.
	Canvas *CanvasDirective `json:"canvas,omitempty"`
	// EmailSource marks an answer that ESCALATED to the separate past-correspondence email corpus (docs+cases
	// could not answer). It carries the primary source email's subject, sender (as "John S." — first name +
	// last initial, never an address), and date so the client renders the answer AS an email rather than a
	// generic card. Absent => a normal docs/cases answer.
	EmailSource *EmailSourceMeta `json:"email_source,omitempty"`
}

// EmailSourceMeta is the PII-safe header of the primary email an escalated answer draws from. The sender is
// first-name + last-initial only and no address/phone is ever included (PII minimization); the address is
// already scrubbed to "[email]" at ingest.
type EmailSourceMeta struct {
	Subject string `json:"subject"`
	From    string `json:"from"`           // "John S." — never an address
	Date    string `json:"date,omitempty"` // calendar day, e.g. "2025-08-18"
}

// CanvasDirective tells the client to open the right panel's Canvas mode. Never model markup — gateway-set.
//   - Kind "schematic": Figure is a grounded, cited figure depicting Part (a curated physical part), rendered
//     with its reticle overlay + spec (from pkg/gorag/schematics.go).
//   - Kind "table": Table is a grounded table lifted VERBATIM from a retrieved, cited chunk (troubleshooting,
//     settings, …) — never constructed by the model (pkg/rag extractGroundedTable).
type CanvasDirective struct {
	Kind   string       `json:"kind"`             // "schematic" | "table"
	Figure Figure       `json:"figure,omitempty"` // schematic: the grounded figure to show
	Part   string       `json:"part,omitempty"`   // schematic: canonical part label, e.g. "CMOS battery"
	Table  *CanvasTable `json:"table,omitempty"`  // table: the grounded, verbatim table
}

// CanvasTable is a grounded table for the Canvas — headers + rows exactly as they appear in the source chunk.
type CanvasTable struct {
	Title   string     `json:"title,omitempty"`
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
	Source  string     `json:"source,omitempty"` // document title (provenance)
}

// Figure is a gateway-owned reference to a retrieved image, rendered by the browser inline at its label.
// `Image` is the asset filename, fetched via the gateway's /api/asset proxy — never a caller-supplied URL.
type Figure struct {
	Label   string `json:"label"`           // "Figure 1" — matches the [Figure N] marker in the prose
	Image   string `json:"image"`           // asset filename (resolved through /api/asset)
	Caption string `json:"caption"`         // the figure's description (full; the client truncates inline)
	Title   string `json:"title,omitempty"` // source document title, shown as provenance in the zoom view
	// Block is the index into Answer.Blocks this figure illustrates, decided SERVER-side by embedding each
	// block against each caption (rag.AnchorFigures). nil means "no block earned it" — the client renders it
	// in the trailing gallery. Absent entirely (older gateway, or the embedder failed) means the client falls
	// back to its own lexical anchoring, so the field is additive and safe to ignore.
	Block *int `json:"block,omitempty"`
}

// Entity is a typed, retrieval-derived reference the Chat UI links to open the disclosure panel.
type Entity struct {
	Type  string `json:"type"`  // "case" (Phase 1); "instrument"/"part" in Phase 2
	Ref   string `json:"ref"`   // stable id the disclosure endpoint takes
	Label string `json:"label"` // surface string to match in the prose
}

// AnswerBlock is one typed display block. Prose stays in text fields.
type AnswerBlock struct {
	Type  string `json:"type"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

// Citation is a gateway-owned source reference rendered by the browser as text.
type Citation struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	SourceType string `json:"source_type"`
}

// ChatRuntime generates validated structured output for the Chat surface.
type ChatRuntime interface {
	GenerateChat(ctx context.Context, request ChatRequest) (Answer, error)
}

// ModelHealth is the sanitized runtime status exposed by gateway health.
type ModelHealth struct {
	Status    string `json:"status"`
	ChatModel string `json:"chat_model"`
	ErrorCode string `json:"error_code,omitempty"`
}

// ModelStatusChecker checks whether the configured local chat model is reachable.
type ModelStatusChecker interface {
	CheckModel(ctx context.Context, model string) ModelHealth
}

// OllamaClient connects the gateway to a local Ollama runtime.
type OllamaClient struct {
	endpoint   string
	httpClient *http.Client
}

// NewOllamaClient builds an Ollama runtime client.
func NewOllamaClient(endpoint string, httpClient *http.Client) *OllamaClient {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &OllamaClient{
		endpoint:   strings.TrimRight(endpoint, "/"),
		httpClient: httpClient,
	}
}

// CheckModel confirms that Ollama is reachable and has the configured chat model.
func (client *OllamaClient) CheckModel(ctx context.Context, model string) ModelHealth {
	health := ModelHealth{
		Status:    "unavailable",
		ChatModel: model,
	}
	if client.endpoint == "" {
		health.ErrorCode = "endpoint_required"
		return health
	}
	if strings.TrimSpace(model) == "" {
		health.ErrorCode = "model_required"
		return health
	}
	tagsURL, err := url.JoinPath(client.endpoint, "/api/tags")
	if err != nil {
		health.ErrorCode = "invalid_endpoint"
		return health
	}

	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, tagsURL, nil)
	if err != nil {
		health.ErrorCode = "build_status_request_failed"
		return health
	}

	response, err := client.httpClient.Do(httpRequest)
	if err != nil {
		health.ErrorCode = "ollama_unreachable"
		return health
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		health.ErrorCode = "ollama_status"
		return health
	}

	var tags ollamaTagsResponse
	if err := json.NewDecoder(response.Body).Decode(&tags); err != nil {
		health.ErrorCode = "ollama_tags_decode"
		return health
	}
	if slices.ContainsFunc(tags.Models, func(m ollamaListedModel) bool {
		return m.Name == model || m.Model == model
	}) {
		health.Status = "available"
		health.ErrorCode = ""
		return health
	}
	health.Status = "model_missing"
	health.ErrorCode = "model_missing"
	return health
}

// GenerateChat calls Ollama and validates the structured answer envelope.
func (client *OllamaClient) GenerateChat(ctx context.Context, request ChatRequest) (Answer, error) {
	raw, err := client.generateRaw(ctx, request, buildPrompt(request))
	if err != nil {
		return Answer{}, err
	}
	answer, err := decodeAndValidateAnswer(raw)
	if err == nil {
		return answer, nil
	}
	repairedRaw, repairErr := client.generateRaw(ctx, request, buildRepairPrompt(raw, err))
	if repairErr != nil {
		return Answer{}, repairErr
	}
	repairedAnswer, repairDecodeErr := decodeAndValidateAnswer(repairedRaw)
	if repairDecodeErr != nil {
		return Answer{}, repairDecodeErr
	}
	return repairedAnswer, nil
}

func (client *OllamaClient) generateRaw(ctx context.Context, request ChatRequest, prompt string) (string, error) {
	if client.endpoint == "" {
		return "", fmt.Errorf("ollama endpoint is required")
	}
	generateURL, err := url.JoinPath(client.endpoint, "/api/generate")
	if err != nil {
		return "", fmt.Errorf("build ollama url: %w", err)
	}

	body, err := json.Marshal(ollamaGenerateRequest{
		Model:   request.Model,
		Prompt:  prompt,
		Stream:  true,
		Think:   boolPtr(false),
		Format:  answerSchema(),
		Options: deterministicOptions(),
	})
	if err != nil {
		return "", fmt.Errorf("encode ollama request: %w", err)
	}

	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, generateURL, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build ollama request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")

	response, err := client.httpClient.Do(httpRequest)
	if err != nil {
		return "", fmt.Errorf("call ollama: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", fmt.Errorf("ollama status: %d", response.StatusCode)
	}

	var raw strings.Builder
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		var chunk ollamaGenerateChunk
		if err := json.Unmarshal(scanner.Bytes(), &chunk); err != nil {
			return "", fmt.Errorf("decode ollama stream: %w", err)
		}
		if chunk.Response != "" {
			raw.WriteString(chunk.Response)
		}
		if chunk.Done {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read ollama stream: %w", err)
	}
	return raw.String(), nil
}

func decodeAndValidateAnswer(raw string) (Answer, error) {
	var answer Answer
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		return Answer{}, fmt.Errorf("decode structured answer: %w", err)
	}
	if err := validateAnswer(answer); err != nil {
		return Answer{}, err
	}
	return answer, nil
}

// ollamaOptions pins generation to be deterministic + bounded. NOTE: this OllamaClient is the
// health/status checker in production — the live chat path is the Python RAG worker (rag.py), which
// sets its own options. These are set as defense-in-depth so that if this direct path is ever used
// for generation it inherits the same greedy, explicitly-bounded behavior rather than Ollama's
// creative defaults (temperature 0.8) or a model-baked temperature.
type ollamaOptions struct {
	NumCtx      int     `json:"num_ctx,omitempty"`
	NumPredict  int     `json:"num_predict,omitempty"`
	Temperature float64 `json:"temperature"`
	Seed        int     `json:"seed,omitempty"`
}

// deterministicOptions mirrors the RAG worker's settings (greedy, fixed seed, explicit budget).
func deterministicOptions() ollamaOptions {
	return ollamaOptions{NumCtx: 8192, NumPredict: 1024, Temperature: 0.0, Seed: 42}
}

type ollamaGenerateRequest struct {
	Model   string        `json:"model"`
	Prompt  string        `json:"prompt"`
	Stream  bool          `json:"stream"`
	Think   *bool         `json:"think,omitempty"`
	Format  any           `json:"format,omitempty"`
	Options ollamaOptions `json:"options"`
}

type ollamaGenerateChunk struct {
	Response string `json:"response"`
	Done     bool   `json:"done"`
}

type ollamaTagsResponse struct {
	Models []ollamaListedModel `json:"models"`
}

type ollamaListedModel struct {
	Name  string `json:"name"`
	Model string `json:"model"`
}

func buildPrompt(request ChatRequest) string {
	return strings.TrimSpace(fmt.Sprintf(`You are Patronus, a professional field-service support assistant.

MODEL OUTPUT CONTRACT:
- Return only one JSON object matching the provided schema.
- Do not use Markdown, HTML, XML, links, headings, bullets, numbered lists, tables, or code fences.
- Put all user-visible prose inside block text fields.
- Because retrieval is not connected in this gateway path yet, set confidence to "model_only" and citations to [].
- Do not claim the answer is grounded unless citations were supplied by retrieval metadata.

Answer the user's troubleshooting question directly. Use a practical, cautious tone. If evidence is missing, explain the next checks instead of inventing citations.

Prompt type: %s
Verbosity: %s

User question:
%s`, request.PromptType, request.Verbosity, request.Prompt))
}

func buildRepairPrompt(raw string, validationErr error) string {
	return strings.TrimSpace(fmt.Sprintf(`Repair the prior model output so it matches the Patronus answer JSON schema.

Rules:
- Return only one JSON object.
- Do not use Markdown, HTML, XML, links, headings, bullets, numbered lists, tables, or code fences.
- Put all user-visible prose inside block text fields.
- Use confidence "model_only" and citations [] unless valid citation objects already exist.
- Preserve the useful field-service guidance, but remove formatting markup.

Validation error:
%s

Prior model output:
%s`, validationErr.Error(), raw))
}

func validateAnswer(answer Answer) error {
	if err := validateAnswerStructure(answer); err != nil {
		return err
	}
	// Markdown-markup rejection is Ollama-path-specific: raw model output is re-prompted
	// (buildRepairPrompt) to strip markup. The worker path renders escaped and has no repair loop,
	// so it shares only the structural contract below.
	for _, block := range answer.Blocks {
		if containsMarkdownMarkup(block.Title) || containsMarkdownMarkup(block.Text) {
			return fmt.Errorf("structured answer contains raw markdown")
		}
	}
	return nil
}

// validateAnswerStructure enforces the answer-envelope contract shared by every ChatRuntime: valid
// type/confidence, at least one typed non-empty block, and well-formed citations. Both the Ollama
// path and the worker path run it so a malformed or empty envelope fails closed instead of surfacing
// a blank/ill-typed answer bubble.
func validateAnswerStructure(answer Answer) error {
	if answer.Type != "patronus_answer" {
		return fmt.Errorf("invalid answer type: %q", answer.Type)
	}
	switch answer.Confidence {
	case "model_only", "low", "high", "refusal":
	default:
		return fmt.Errorf("invalid answer confidence: %q", answer.Confidence)
	}
	if len(answer.Blocks) == 0 {
		return fmt.Errorf("structured answer requires at least one block")
	}
	for _, block := range answer.Blocks {
		switch block.Type {
		case "summary", "step", "note", "escalation":
		default:
			return fmt.Errorf("invalid answer block type: %q", block.Type)
		}
		if strings.TrimSpace(block.Text) == "" {
			return fmt.Errorf("structured answer block text is required")
		}
	}
	for _, citation := range answer.Citations {
		if strings.TrimSpace(citation.ID) == "" || strings.TrimSpace(citation.Label) == "" {
			return fmt.Errorf("citation id and label are required")
		}
		switch citation.SourceType {
		case "salesforce", "manual", "sheet", "email":
		default:
			return fmt.Errorf("invalid citation source type: %q", citation.SourceType)
		}
	}
	return nil
}

func containsMarkdownMarkup(value string) bool {
	trimmed := strings.TrimSpace(value)
	return strings.Contains(trimmed, "```") ||
		strings.Contains(trimmed, "**") ||
		strings.HasPrefix(trimmed, "#") ||
		strings.HasPrefix(trimmed, "- ") ||
		strings.HasPrefix(trimmed, "* ") ||
		hasNumberedListLine(trimmed)
}

func hasNumberedListLine(value string) bool {
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		dot := strings.IndexByte(line, '.')
		if dot <= 0 || dot > 2 || dot+1 >= len(line) || line[dot+1] != ' ' {
			continue
		}
		number := line[:dot]
		if number[0] >= '0' && number[0] <= '9' && (len(number) == 1 || number[1] >= '0' && number[1] <= '9') {
			return true
		}
	}
	return false
}

func answerSchema() any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"type": map[string]any{
				"const": "patronus_answer",
			},
			"confidence": map[string]any{
				"type": "string",
				"enum": []string{"model_only", "low", "high", "refusal"},
			},
			"blocks": map[string]any{
				"type":     "array",
				"minItems": 1,
				"maxItems": 6,
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"type": map[string]any{
							"type": "string",
							"enum": []string{"summary", "step", "note", "escalation"},
						},
						"title": map[string]any{
							"type": "string",
						},
						"text": map[string]any{
							"type": "string",
						},
					},
					"required": []string{"type", "text"},
				},
			},
			"citations": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"id": map[string]any{
							"type": "string",
						},
						"label": map[string]any{
							"type": "string",
						},
						"source_type": map[string]any{
							"type": "string",
							"enum": []string{"salesforce", "manual", "sheet", "email"},
						},
					},
					"required": []string{"id", "label", "source_type"},
				},
			},
		},
		"required": []string{"type", "confidence", "blocks", "citations"},
	}
}

func boolPtr(value bool) *bool {
	return &value
}

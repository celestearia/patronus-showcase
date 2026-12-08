package llm

// Business purpose: ground Chat answers in the ingested corpus. This ChatRuntime calls the
// Python RAG worker's /api/ask, which retrieves from LanceDB, generates with the local model
// behind the spotlighting guardrails, and returns a cited answer. Using it (instead of a raw
// Ollama call) is what makes responses come from the scraped case data rather than the model's
// own memory.
// Criticality: HIGH - this is the grounding boundary.
// Interconnections: bound to cfg.WorkerEndpoint (Docs/adr/0003 topology,
// Docs/security/inter-service-contract.md); consumed by pkg/server; the worker owns retrieval
// + guardrails (services/ingest/.../rag.py, guardrails.py).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"patronus/pkg/httpx"
)

// StreamingChatRuntime is a ChatRuntime that also streams answer deltas as they are generated.
type StreamingChatRuntime interface {
	ChatRuntime
	// StreamChat calls onDelta for each scrubbed token chunk, then returns the final envelope.
	StreamChat(ctx context.Context, request ChatRequest, onDelta func(string)) (Answer, error)
}

// ThoughtStreamingChatRuntime streams the model's reasoning tokens AND answer tokens separately, so the gateway
// can relay a live "thinking" phase (onThought) before the answer (onAnswer) — the live reasoning
// panel. The Go-native RAG implements it; the worker path implements plain StreamingChatRuntime (answer only).
type ThoughtStreamingChatRuntime interface {
	ChatRuntime
	// StreamChatThought calls onThought for each reasoning delta and onAnswer for each answer delta (in that
	// order — reasoning fully precedes the answer), then returns the final envelope.
	StreamChatThought(ctx context.Context, request ChatRequest, onThought, onAnswer func(string)) (Answer, error)
}

// maxStreamedProseBytes bounds accumulated answer text so a runaway/compromised worker cannot
// drive unbounded memory (conventions: bounded loops). num_predict caps generation well below this.
const maxStreamedProseBytes = 256 * 1024

// WorkerAuthHeader carries the shared secret that authenticates the gateway to the worker.
const WorkerAuthHeader = "X-Patronus-Worker-Token"

// WorkerRuntime grounds answers through the Python RAG worker.
type WorkerRuntime struct {
	endpoint   string
	authToken  string
	topK       int
	httpClient *http.Client
	breaker    *httpx.EWMABreaker
}

// NewWorkerRuntime builds a RAG runtime bound to the worker endpoint. authToken, when non-empty,
// is sent on every request so no other local process can drive the worker (empty = single-host dev).
func NewWorkerRuntime(endpoint, authToken string, httpClient *http.Client) *WorkerRuntime {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &WorkerRuntime{
		endpoint:   strings.TrimRight(endpoint, "/"),
		authToken:  authToken,
		topK:       5,
		httpClient: httpClient,
		breaker:    httpx.DefaultEWMABreaker(),
	}
}

// allow reports whether the circuit breaker permits a worker call (fail-fast when the worker has
// been failing). record feeds the call's availability outcome back into the breaker.
func (runtime *WorkerRuntime) allow() bool {
	return runtime.breaker == nil || runtime.breaker.Allow()
}

func (runtime *WorkerRuntime) record(isError bool) {
	if runtime.breaker != nil {
		runtime.breaker.RecordOutcome(isError)
	}
}

func (runtime *WorkerRuntime) setHeaders(request *http.Request) {
	request.Header.Set("Content-Type", "application/json")
	if runtime.authToken != "" {
		request.Header.Set(WorkerAuthHeader, runtime.authToken)
	}
}

type workerAskRequest struct {
	Question   string `json:"question"`
	K          int    `json:"k"`
	DeepSearch bool   `json:"deep_search"`
}

type workerEntity struct {
	Type  string `json:"type"`
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

// workerCitation is the worker's structured citation: a case cites as source_type "salesforce" (its
// ref is the case number, openable in the UI); a document cites as "manual" with its title as label.
type workerCitation struct {
	Ref        string `json:"ref"`
	Label      string `json:"label"`
	SourceType string `json:"source_type"`
}

// workerFigure is the worker's retrieved image: `image` is the asset filename served via /api/asset.
type workerFigure struct {
	Label   string `json:"label"`
	Image   string `json:"image"`
	Caption string `json:"caption"`
	Title   string `json:"title"`
}

type workerAskResponse struct {
	Answer    string           `json:"answer"`
	Refused   bool             `json:"refused"`
	Warded    bool             `json:"warded"`
	Reason    string           `json:"reason"`
	Citations []workerCitation `json:"citations"`
	Entities  []workerEntity   `json:"entities"`
	Figures   []workerFigure   `json:"figures"`
}

// GenerateChat retrieves + generates a grounded answer through the worker and maps it to the
// browser answer envelope.
func (runtime *WorkerRuntime) GenerateChat(ctx context.Context, request ChatRequest) (Answer, error) {
	if !runtime.allow() {
		return Answer{}, httpx.ErrCircuitOpen
	}
	askURL, err := url.JoinPath(runtime.endpoint, "/api/ask")
	if err != nil {
		return Answer{}, fmt.Errorf("worker endpoint: %w", err)
	}
	body, err := json.Marshal(workerAskRequest{Question: request.Prompt, K: runtime.topK, DeepSearch: request.DeepSearch})
	if err != nil {
		return Answer{}, fmt.Errorf("encode worker request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, askURL, bytes.NewReader(body))
	if err != nil {
		return Answer{}, fmt.Errorf("build worker request: %w", err)
	}
	runtime.setHeaders(httpRequest)

	httpResponse, err := runtime.httpClient.Do(httpRequest)
	if err != nil {
		runtime.record(true)
		return Answer{}, fmt.Errorf("call worker: %w", err)
	}
	defer httpResponse.Body.Close()
	if httpResponse.StatusCode != http.StatusOK {
		runtime.record(true)
		return Answer{}, fmt.Errorf("worker status %d", httpResponse.StatusCode)
	}
	runtime.record(false) // worker reachable + 200: availability confirmed for the breaker

	var parsed workerAskResponse
	if err := json.NewDecoder(httpResponse.Body).Decode(&parsed); err != nil {
		return Answer{}, fmt.Errorf("decode worker response: %w", err)
	}
	envelope := workerAnswerToEnvelope(parsed)
	if err := validateAnswerStructure(envelope); err != nil {
		return Answer{}, fmt.Errorf("worker envelope: %w", err)
	}
	return envelope, nil
}

type workerStreamEvent struct {
	Type      string           `json:"type"`
	Text      string           `json:"text"`
	Answer    string           `json:"answer"`
	Reason    string           `json:"reason"`
	Citations []workerCitation `json:"citations"`
	Entities  []workerEntity   `json:"entities"`
	Figures   []workerFigure   `json:"figures"`
	Message   string           `json:"message"`
}

// StreamChat consumes the worker's SSE /api/ask/stream, forwarding each scrubbed delta via onDelta
// and accumulating the answer, then returns the same envelope shape as GenerateChat. Accumulation
// is byte-bounded; a worker error event or transport failure returns an error so the handler fails
// closed rather than emitting a partial/fabricated answer.
func (runtime *WorkerRuntime) StreamChat(ctx context.Context, request ChatRequest, onDelta func(string)) (Answer, error) {
	if !runtime.allow() {
		return Answer{}, httpx.ErrCircuitOpen
	}
	streamURL, err := url.JoinPath(runtime.endpoint, "/api/ask/stream")
	if err != nil {
		return Answer{}, fmt.Errorf("worker endpoint: %w", err)
	}
	body, err := json.Marshal(workerAskRequest{Question: request.Prompt, K: runtime.topK, DeepSearch: request.DeepSearch})
	if err != nil {
		return Answer{}, fmt.Errorf("encode worker request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, streamURL, bytes.NewReader(body))
	if err != nil {
		return Answer{}, fmt.Errorf("build worker request: %w", err)
	}
	runtime.setHeaders(httpRequest)

	httpResponse, err := runtime.httpClient.Do(httpRequest)
	if err != nil {
		runtime.record(true)
		return Answer{}, fmt.Errorf("call worker: %w", err)
	}
	defer httpResponse.Body.Close()
	if httpResponse.StatusCode != http.StatusOK {
		runtime.record(true)
		return Answer{}, fmt.Errorf("worker status %d", httpResponse.StatusCode)
	}
	runtime.record(false) // worker reachable + 200: availability confirmed for the breaker

	var prose strings.Builder
	var citations []workerCitation
	var entities []workerEntity
	var figures []workerFigure
	refused := false
	warded := false

	scanner := bufio.NewScanner(httpResponse.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var dataLine string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" { // blank line dispatches the accumulated event (dispatch on the JSON "type")
			if dataLine != "" {
				var ev workerStreamEvent
				if err := json.Unmarshal([]byte(dataLine), &ev); err == nil {
					switch ev.Type {
					case "delta":
						if prose.Len()+len(ev.Text) > maxStreamedProseBytes {
							return Answer{}, fmt.Errorf("worker answer exceeded %d bytes", maxStreamedProseBytes)
						}
						prose.WriteString(ev.Text)
						if onDelta != nil {
							onDelta(ev.Text)
						}
					case "refusal":
						refused = true
						prose.Reset()
						prose.WriteString(ev.Answer)
					case "done":
						citations = ev.Citations
						entities = ev.Entities
						figures = ev.Figures
					case "warded":
						// The model pushed the panic button (emitted [[PROTEGO]] for a jailbreak
						// attempt); stop consuming so the client shows the protego easter egg.
						warded = true
					case "error":
						return Answer{}, fmt.Errorf("worker error: %s", ev.Message)
					}
				}
			}
			dataLine = ""
			continue
		}
		if d, ok := strings.CutPrefix(line, "data: "); ok {
			dataLine = d
		}
	}
	if err := scanner.Err(); err != nil {
		return Answer{}, fmt.Errorf("read worker stream: %w", err)
	}
	if warded {
		// Panic button: no prose/citations — the client renders the protego easter egg.
		return Answer{
			Type:       "patronus_answer",
			Confidence: "refusal",
			Warded:     true,
			Blocks:     []AnswerBlock{{Type: "summary", Text: "Protego."}},
			Citations:  []Citation{},
		}, nil
	}
	envelope := workerAnswerToEnvelope(workerAskResponse{
		Answer: prose.String(), Refused: refused, Citations: citations, Entities: entities, Figures: figures,
	})
	if err := validateAnswerStructure(envelope); err != nil {
		return Answer{}, fmt.Errorf("worker stream envelope: %w", err)
	}
	return envelope, nil
}

// workerAnswerToEnvelope maps the worker's RAG result to the browser answer envelope. The
// worker already applied retrieval-confidence refusal + output scrub, so we trust its refused
// flag and citations; the model's own text is carried as prose (rendered escaped by the client).
func workerAnswerToEnvelope(result workerAskResponse) Answer {
	prose := strings.TrimSpace(result.Answer)
	if result.Warded {
		// Panic button: no prose/citations — the client renders the protego easter egg.
		return Answer{
			Type:       "patronus_answer",
			Confidence: "refusal",
			Warded:     true,
			Blocks:     []AnswerBlock{{Type: "summary", Text: "Protego."}},
			Citations:  []Citation{},
		}
	}
	if result.Refused {
		return Answer{
			Type:       "patronus_answer",
			Confidence: "refusal",
			Blocks:     []AnswerBlock{{Type: "summary", Text: prose}},
			Citations:  []Citation{},
		}
	}
	citations := make([]Citation, 0, len(result.Citations))
	for _, c := range result.Citations {
		ref := strings.TrimSpace(c.Ref)
		if ref == "" {
			continue
		}
		label := strings.TrimSpace(c.Label)
		if label == "" {
			label = ref
		}
		source := strings.TrimSpace(c.SourceType)
		if source == "" {
			source = "manual" // a citation with no declared source is a non-case document
		}
		citations = append(citations, Citation{ID: ref, Label: label, SourceType: source})
	}
	confidence := "high"
	if len(citations) == 0 {
		confidence = "low"
	}
	return Answer{
		Type:       "patronus_answer",
		Confidence: confidence,
		Blocks:     []AnswerBlock{{Type: "summary", Text: prose}},
		Citations:  citations,
		Entities:   workerEntitiesToEnvelope(result.Entities),
		Figures:    workerFiguresToEnvelope(result.Figures),
	}
}

// workerFiguresToEnvelope maps the worker's retrieved figures to the browser envelope, dropping any entry
// missing a label or image (unrenderable) so only figures the client can display and place survive.
func workerFiguresToEnvelope(raw []workerFigure) []Figure {
	figures := make([]Figure, 0, len(raw))
	for _, figure := range raw {
		label := strings.TrimSpace(figure.Label)
		image := strings.TrimSpace(figure.Image)
		if label == "" || image == "" {
			continue
		}
		figures = append(figures, Figure{Label: label, Image: image,
			Caption: strings.TrimSpace(figure.Caption), Title: strings.TrimSpace(figure.Title)})
	}
	return figures
}

// workerEntitiesToEnvelope maps the worker's retrieval-derived entities to the browser envelope,
// dropping any malformed entry (unknown type, empty ref/label) so only linkable entities survive.
func workerEntitiesToEnvelope(raw []workerEntity) []Entity {
	entities := make([]Entity, 0, len(raw))
	for _, entity := range raw {
		ref := strings.TrimSpace(entity.Ref)
		label := strings.TrimSpace(entity.Label)
		if entity.Type != "case" || ref == "" || label == "" {
			continue
		}
		entities = append(entities, Entity{Type: entity.Type, Ref: ref, Label: label})
	}
	return entities
}

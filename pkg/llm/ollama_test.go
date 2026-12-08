package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestOllamaClientGeneratesStructuredAnswer(t *testing.T) {
	t.Parallel()

	transport := &fakeRoundTripper{
		status: http.StatusOK,
		body: `{"response":"{\"type\":\"patronus_answer\",\"confidence\":\"model_only\",","done":false}` + "\n" +
			`{"response":"\"blocks\":[{\"type\":\"summary\",\"text\":\"Power is live.\"}],\"citations\":[]}","done":false}` + "\n" +
			`{"done":true}` + "\n",
	}
	client := NewOllamaClient("http://ollama.test", &http.Client{Transport: transport})

	answer, err := client.GenerateChat(context.Background(), ChatRequest{
		Model:      "ornith:latest",
		Prompt:     "Where do I start?",
		PromptType: "troubleshoot",
		Verbosity:  "standard",
	})

	if err != nil {
		t.Fatalf("generate chat: %v", err)
	}
	if transport.path != "/api/generate" || transport.method != http.MethodPost {
		t.Fatalf("unexpected request target: method=%s path=%s", transport.method, transport.path)
	}
	if transport.request.Model != "ornith:latest" || !transport.request.Stream {
		t.Fatalf("unexpected generate request: %#v", transport.request)
	}
	if transport.request.Think == nil || *transport.request.Think {
		t.Fatalf("ornith structured output must disable thinking: %#v", transport.request)
	}
	if transport.request.Format == nil {
		t.Fatalf("missing structured Ollama format schema")
	}
	if !strings.Contains(transport.request.Prompt, "Where do I start?") {
		t.Fatalf("prompt missing user text: %q", transport.request.Prompt)
	}
	if !strings.Contains(transport.request.Prompt, "Do not use Markdown") {
		t.Fatalf("prompt missing markdown ban: %q", transport.request.Prompt)
	}
	if answer.Type != "patronus_answer" || answer.Confidence != "model_only" {
		t.Fatalf("unexpected answer envelope: %#v", answer)
	}
	if len(answer.Blocks) != 1 || answer.Blocks[0].Text != "Power is live." {
		t.Fatalf("answer blocks = %#v", answer.Blocks)
	}
}

func TestOllamaClientSendsDeterministicOptions(t *testing.T) {
	t.Parallel()

	transport := &fakeRoundTripper{
		status: http.StatusOK,
		body: `{"response":"{\"type\":\"patronus_answer\",\"confidence\":\"model_only\",\"blocks\":[{\"type\":\"summary\",\"text\":\"ok\"}],\"citations\":[]}","done":false}` + "\n" +
			`{"done":true}` + "\n",
	}
	client := NewOllamaClient("http://ollama.test", &http.Client{Transport: transport})

	if _, err := client.GenerateChat(context.Background(), ChatRequest{Model: "ornith:latest", Prompt: "x"}); err != nil {
		t.Fatalf("generate chat: %v", err)
	}
	opts := transport.request.Options
	// Greedy + fixed seed + explicit budget: identical prompt -> identical answer, never clipped by a
	// creative default or a model-baked temperature.
	if opts.Temperature != 0.0 {
		t.Errorf("temperature must be 0 (greedy), got %v", opts.Temperature)
	}
	if opts.Seed != 42 {
		t.Errorf("seed must be pinned, got %d", opts.Seed)
	}
	if opts.NumPredict != 1024 {
		t.Errorf("num_predict must be an explicit 1024, got %d", opts.NumPredict)
	}
	if opts.NumCtx != 8192 {
		t.Errorf("num_ctx must be 8192, got %d", opts.NumCtx)
	}
}

func TestOllamaClientChecksAvailableModel(t *testing.T) {
	t.Parallel()

	transport := &fakeRoundTripper{
		status: http.StatusOK,
		body:   `{"models":[{"name":"ornith:latest","model":"ornith:latest"},{"name":"bge-m3:latest","model":"bge-m3:latest"}]}`,
	}
	client := NewOllamaClient("http://ollama.test", &http.Client{Transport: transport})

	health := client.CheckModel(context.Background(), "ornith:latest")

	if transport.path != "/api/tags" || transport.method != http.MethodGet {
		t.Fatalf("unexpected request target: method=%s path=%s", transport.method, transport.path)
	}
	if health.Status != "available" || health.ChatModel != "ornith:latest" || health.ErrorCode != "" {
		t.Fatalf("unexpected model health: %#v", health)
	}
}

func TestOllamaClientReportsMissingModel(t *testing.T) {
	t.Parallel()

	transport := &fakeRoundTripper{
		status: http.StatusOK,
		body:   `{"models":[{"name":"bge-m3:latest","model":"bge-m3:latest"}]}`,
	}
	client := NewOllamaClient("http://ollama.test", &http.Client{Transport: transport})

	health := client.CheckModel(context.Background(), "ornith:latest")

	if health.Status != "model_missing" || health.ChatModel != "ornith:latest" || health.ErrorCode != "model_missing" {
		t.Fatalf("unexpected model health: %#v", health)
	}
}

func TestOllamaClientRejectsMalformedStructuredAnswer(t *testing.T) {
	t.Parallel()

	transport := &fakeRoundTripper{
		status: http.StatusOK,
		bodies: []string{
			`{"response":"### Immediate steps\n1. **Replace it**","done":false}` + "\n" + `{"done":true}` + "\n",
			`{"response":"### Still markdown","done":false}` + "\n" + `{"done":true}` + "\n",
		},
	}
	client := NewOllamaClient("http://ollama.test", &http.Client{Transport: transport})

	_, err := client.GenerateChat(context.Background(), ChatRequest{
		Model:      "ornith:latest",
		Prompt:     "Where do I start?",
		PromptType: "troubleshoot",
		Verbosity:  "standard",
	})

	if err == nil {
		t.Fatalf("expected malformed answer to fail closed")
	}
	if transport.calls != 2 {
		t.Fatalf("expected one repair attempt, got %d calls", transport.calls)
	}
}

func TestOllamaClientRepairsMalformedStructuredAnswer(t *testing.T) {
	t.Parallel()

	transport := &fakeRoundTripper{
		status: http.StatusOK,
		bodies: []string{
			`{"response":"{\"type\":\"patronus_answer\",\"confidence\":\"model_only\",\"blocks\":[{\"type\":\"summary\",\"text\":\"1. Turn off power first.\"}],\"citations\":[]}","done":false}` + "\n" + `{"done":true}` + "\n",
			`{"response":"{\"type\":\"patronus_answer\",\"confidence\":\"model_only\",\"blocks\":[{\"type\":\"summary\",\"text\":\"Turn off power first.\"}],\"citations\":[]}","done":false}` + "\n" + `{"done":true}` + "\n",
		},
	}
	client := NewOllamaClient("http://ollama.test", &http.Client{Transport: transport})

	answer, err := client.GenerateChat(context.Background(), ChatRequest{
		Model:      "ornith:latest",
		Prompt:     "Where do I start?",
		PromptType: "troubleshoot",
		Verbosity:  "brief",
	})

	if err != nil {
		t.Fatalf("generate chat: %v", err)
	}
	if transport.calls != 2 {
		t.Fatalf("expected repair call, got %d calls", transport.calls)
	}
	if !strings.Contains(transport.requests[1].Prompt, "Repair the prior model output") {
		t.Fatalf("second prompt was not a repair prompt: %q", transport.requests[1].Prompt)
	}
	if answer.Blocks[0].Text != "Turn off power first." {
		t.Fatalf("answer = %#v", answer)
	}
}

type fakeRoundTripper struct {
	method   string
	path     string
	status   int
	body     string
	bodies   []string
	calls    int
	request  ollamaGenerateRequest
	requests []ollamaGenerateRequest
}

func (transport *fakeRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.method = request.Method
	transport.path = request.URL.Path
	if request.Body != nil {
		if err := json.NewDecoder(request.Body).Decode(&transport.request); err != nil && request.Method != http.MethodGet {
			return nil, err
		}
		if request.Method != http.MethodGet {
			transport.requests = append(transport.requests, transport.request)
		}
	}
	body := transport.body
	if len(transport.bodies) > transport.calls {
		body = transport.bodies[transport.calls]
	}
	transport.calls++
	return &http.Response{
		StatusCode: transport.status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}, nil
}

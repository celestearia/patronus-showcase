// Regression tests for the ingest embedder's refusal to guess a model.
//
// BUSINESS PURPOSE: newEmbedder used to default to "bge-m3". Because the corpus is qwen3-embedded and
// both models are 1024-dim, that default wrote vectors from the wrong latent space with nothing able to
// detect it: neither the Lance table nor the snapshot rows record which embedder produced them.
// CRITICALITY LEVEL: HIGH - silent corpus corruption.
package ingest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestEmbedBatch_RefusesAnEmptyModelWithoutCallingOllama asserts BOTH halves: the error, and that no
// request left the process. The second half is the one that matters — reaching Ollama without a model
// lets IT choose, which is the silent corruption this guards.
func TestEmbedBatch_RefusesAnEmptyModelWithoutCallingOllama(t *testing.T) {
	for _, model := range []string{"", "   ", "\t\n"} {
		var calls atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Write([]byte(`{"embeddings":[[1,0,0]]}`))
		}))
		defer server.Close()

		embedderUnderTest := newEmbedder(server.URL, model)
		vectors, err := embedderUnderTest.embedBatch(context.Background(), []string{"a chunk of text"})
		if err == nil {
			t.Errorf("model %q: want an error, got vectors %v", model, vectors)
		} else if !strings.Contains(err.Error(), "refusing to guess") {
			t.Errorf("model %q: error should say it refuses to guess; got %v", model, err)
		}
		if got := calls.Load(); got != 0 {
			t.Errorf("model %q: made %d Ollama call(s); an unset model must never reach the embedder", model, got)
		}
	}
}

// TestEmbedBatch_EmptyInputIsStillANoopEvenWithoutAModel pins the ordering of the two guards. The empty
// -input short-circuit comes FIRST, so a caller with nothing to embed is not forced to configure a model
// it will not use.
func TestEmbedBatch_EmptyInputIsStillANoopEvenWithoutAModel(t *testing.T) {
	vectors, err := newEmbedder("http://127.0.0.1:1", "").embedBatch(context.Background(), nil)
	if err != nil || vectors != nil {
		t.Errorf("empty input with no model: got (%v, %v), want (nil, nil)", vectors, err)
	}
}

// TestEmbedBatch_AConfiguredModelReachesOllamaAndIsSentVerbatim is the positive control: without it, a
// guard that rejected EVERY model would pass the tests above.
func TestEmbedBatch_AConfiguredModelReachesOllamaAndIsSentVerbatim(t *testing.T) {
	var body atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buffer := make([]byte, 512)
		n, _ := r.Body.Read(buffer)
		body.Store(string(buffer[:n]))
		w.Write([]byte(`{"embeddings":[[1,0,0]]}`))
	}))
	defer server.Close()

	vectors, err := newEmbedder(server.URL, "qwen3-embedding:0.6b").embedBatch(context.Background(), []string{"text"})
	if err != nil {
		t.Fatalf("a configured model must reach Ollama: %v", err)
	}
	if len(vectors) != 1 {
		t.Fatalf("want 1 vector, got %d", len(vectors))
	}
	sent, _ := body.Load().(string)
	if !strings.Contains(sent, `"qwen3-embedding:0.6b"`) {
		t.Errorf("the configured model must be sent verbatim; request body was %q", sent)
	}
}

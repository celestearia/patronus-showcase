// Embedding via Ollama bge-m3 — the same backend Python uses, so embedding values are identical by
// construction (the vectors depend only on the model + input text, not the ingest language).
//
// CONCURRENCY: this is where Go pays off over the Python ingest. Two multipliers stack:
//  1. request BATCHING — Ollama's /api/embed takes an array of inputs and returns all vectors in one
//     round-trip (vs Python's one-HTTP-call-per-chunk), amortizing HTTP + model-load overhead.
//  2. concurrent batches — a bounded worker pool sends several batches at once, so the GPU stays fed.
//
// The Python pipeline does neither well (GIL + per-item calls), which is the bulk of its ingest time.
package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type embedder struct {
	baseURL string
	model   string
	client  *http.Client
}

// newEmbedder builds the Ollama embedding client. It does NOT default the model: see embedBatch, which
// refuses an empty one. A guessed embedder is unrecoverable (both candidates are 1024-dim and neither the
// Lance table nor the snapshot rows record which produced them), so the only safe default is none.
func newEmbedder(baseURL, model string) *embedder {
	// A generous per-batch timeout; the shared client pools/reuses connections across concurrent batches.
	return &embedder{baseURL: baseURL, model: model, client: &http.Client{Timeout: 300 * time.Second}}
}

// embedBatch embeds a slice of texts in ONE Ollama /api/embed call, returning float32 vectors in input
// order. float32 matches the snapshot's stored precision (Python stores float32 in LanceDB too).
func (e *embedder) embedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(e.model) == "" {
		return nil, errors.New("ingest: no embedding model configured; refusing to guess one " +
			"(pass --embed-model or set EMBED_MODEL) — a wrong embedder corrupts the corpus undetectably")
	}
	body, err := json.Marshal(map[string]any{"model": e.model, "input": texts, "keep_alive": "30m"})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/embed: status %d", resp.StatusCode)
	}
	var out struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("ollama returned %d embeddings for %d inputs", len(out.Embeddings), len(texts))
	}
	vecs := make([][]float32, len(out.Embeddings))
	for i, e64 := range out.Embeddings {
		if len(e64) == 0 {
			return nil, fmt.Errorf("empty embedding at batch index %d", i)
		}
		v := make([]float32, len(e64))
		for j, x := range e64 {
			v[j] = float32(x)
		}
		vecs[i] = v
	}
	return vecs, nil
}

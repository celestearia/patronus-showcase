// Embeddings — 1:1 port of embed.py.
//
// BUSINESS PURPOSE: turn text into vectors. Primary backend is bge-m3 via Ollama; a deterministic
// hash backend (NOT semantic) exists only to exercise the pipeline without a model — which makes it
// the backend the parity tests use, since Python's _hash_embed is byte-identical here.
// CRITICALITY: HIGH.
package rag

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strings"
	"time"
)

const hashDim = 256

// Embedder is the seam both backends satisfy, so the retrieval path is model-agnostic and testable.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float64, error)
}

// HashEmbedder is the deterministic bag-of-words stand-in — exact port of embed._hash_embed
// (md5(token) % dim bucket, weight 1/(1+pos%32), then L2-normalize). Same bytes as Python.
type HashEmbedder struct{ Dim int }

func (h HashEmbedder) Embed(_ context.Context, text string) ([]float64, error) {
	dim := h.Dim
	if dim <= 0 {
		dim = hashDim
	}
	vector := make([]float64, dim)
	for position, token := range strings.Fields(strings.ToLower(text)) {
		sum := md5.Sum([]byte(token))
		bucket := new(big.Int).Mod(new(big.Int).SetBytes(sum[:]), big.NewInt(int64(dim)))
		vector[bucket.Int64()] += 1.0 / float64(1+position%32)
	}
	norm := 0.0
	for _, v := range vector {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	if norm == 0 {
		norm = 1.0
	}
	for i := range vector {
		vector[i] /= norm
	}
	return vector, nil
}

// embedNumCtx bounds the embedder's context window (and so its KV-cache footprint). Sized from the corpus: the
// longest chunk measured 4266 chars ≈ 1219 tokens, so 2048 keeps ~68% margin while reclaiming GBs from the
// model's multi-thousand-token default. Do NOT lower below the longest chunk — truncation corrupts vectors.
const embedNumCtx = 2048

// OllamaEmbedder calls the configured embedder via Ollama /api/embeddings — the production backend.
// (qwen3-embedding:0.6b ships today; the model is never defaulted here, see newOllamaEmbedder.)
type OllamaEmbedder struct {
	BaseURL string
	Model   string
	Client  *http.Client
}

func NewOllamaEmbedder(baseURL, model string) OllamaEmbedder {
	if model == "" {
		model = "qwen3-embedding:0.6b"
	}
	return OllamaEmbedder{BaseURL: baseURL, Model: model, Client: &http.Client{Timeout: 120 * time.Second}}
}

func (o OllamaEmbedder) Embed(ctx context.Context, text string) ([]float64, error) {
	// num_ctx is pinned small ON PURPOSE (spike_29 §9.4): ollama sizes the KV cache from the context window, and
	// qwen3-embedding's 32k default held 5.8 GB for a 0.6b model — memory that evicts the ANSWER model and causes
	// multi-second cold starts. 2048 covers the longest corpus chunk (measured 4266 chars ≈ 1219 tokens, so ~68%
	// margin) and any query (capped at maxQueryChars=500), so it is safe for cmd/reembed's full-chunk pass too —
	// too small would silently TRUNCATE a chunk and corrupt its vector.
	body, err := json.Marshal(map[string]any{
		"model": o.Model, "prompt": text, "keep_alive": "24h",
		"options": map[string]any{"num_ctx": embedNumCtx},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/api/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama embeddings: status %d", resp.StatusCode)
	}
	var out struct {
		Embedding []float64 `json:"embedding"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if err := validateVector(out.Embedding, text); err != nil {
		return nil, err
	}
	return out.Embedding, nil
}

// validateVector rejects a vector the retrieval math would silently misuse: empty, wrong dimension, NaN/Inf,
// or zero-norm (cosine divides by the norm). Shared by Embed and EmbedBatch so the two cannot drift.
//
// THE ERRORS CARRY A LENGTH, NEVER THE TEXT. These messages used to interpolate truncate(text, 40) — forty
// characters of whatever was being embedded, which is a figure caption on the anchoring path and the
// engineer's QUESTION on the retrieval path. pkg/gorag logged one of them with err=%v, so a malformed
// embedding response wrote corpus text to disk. The length distinguishes the failure modes that matter
// ("empty input" vs "the model returned nothing for real input"); the content never added anything.
// embed.py has always raised without the text — this restores that parity.
func validateVector(v []float64, text string) error {
	if len(v) == 0 {
		return fmt.Errorf("ollama embeddings: empty vector (input %d chars)", len(text))
	}
	if len(v) != 1024 {
		return fmt.Errorf("ollama embeddings: dimension mismatch (got %d, expected 1024; input %d chars)", len(v), len(text))
	}
	normSq := 0.0
	for _, f := range v {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("ollama embeddings: invalid float (NaN or Inf; input %d chars)", len(text))
		}
		normSq += f * f
	}
	if normSq == 0 {
		return fmt.Errorf("ollama embeddings: zero norm vector (input %d chars)", len(text))
	}
	return nil
}

// EmbedBatch vectorises many texts in ONE request via /api/embed (plural), where Embed uses the older
// /api/embeddings (singular, one prompt). Figure anchoring embeds every answer block plus every caption at
// once — 10-20 strings — and paying a round trip each would cost more than the embedding itself.
//
// This is the call the spike_34 latency figure (0.28 s on a SHORT answer) was measured with. It saves the
// per-request overhead only: ollama embeds the inputs serially at ~59 ms each, so cost stays linear in the
// number of texts. A sequential loop is
// several times slower, which is why AnchorFigures prefers this path and only falls back when the Embedder
// does not implement it.
func (o OllamaEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(map[string]any{
		"model": o.Model, "input": texts, "keep_alive": "24h",
		"options": map[string]any{"num_ctx": embedNumCtx},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama embed: status %d", resp.StatusCode)
	}
	var out struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	// A short reply would silently misalign every vector with the wrong text, so it is an error, not a trim.
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("ollama embed: got %d vectors for %d inputs", len(out.Embeddings), len(texts))
	}
	for i, v := range out.Embeddings {
		if err := validateVector(v, texts[i]); err != nil {
			return nil, err
		}
	}
	return out.Embeddings, nil
}

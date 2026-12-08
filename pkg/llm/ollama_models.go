// Ollama model inventory: what is installed, what is resident, and what it costs in memory.
//
// BUSINESS PURPOSE: Patronus runs five or six local models on one laptop — answer, embedder, reflex,
// condense, clarify classifier, and the cleaner's vision model — and they contend for the same RAM. An
// operator had no way to see which were actually loaded or what they were holding, so "the gateway got
// slow" or "an answer timed out" had no observable cause: a model evicted and reloaded looks identical to
// a model that was always there.
//
// WHAT IS MEASURED vs INFERRED: every number here comes from Ollama's own /api/ps and /api/tags. Nothing
// is estimated — an absent field stays zero and the surface renders it as unknown rather than as "0 B",
// because a confident zero is worse than an admitted gap.
// CRITICALITY: MED - observability only; no answer path depends on it, and every call fails soft.
// DEPENDENCIES: a reachable Ollama endpoint; both calls degrade to an empty inventory when it is down.
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// InstalledModel is a model Ollama has on disk.
type InstalledModel struct {
	Name string `json:"name"`
	// SizeBytes is the on-disk size. Zero means Ollama did not report one.
	SizeBytes int64 `json:"size_bytes"`
	// ParameterSize and Quantization come from Ollama's details block ("7.2B", "Q4_K_M"); empty when absent.
	ParameterSize string `json:"parameter_size,omitempty"`
	Quantization  string `json:"quantization,omitempty"`
	// ContextLength is the model's default context window, which is what makes a small model expensive:
	// the KV cache scales with it. Zero when Ollama did not report one.
	ContextLength int `json:"context_length,omitempty"`
}

// LoadedModel is a model currently resident in memory.
type LoadedModel struct {
	Name string `json:"name"`
	// ReportedBytes is OLLAMA'S OWN ACCOUNTING of the model's allocation — NOT the operating system's
	// resident set size, and not interchangeable with it. MEASURED on this machine: Ollama reported
	// 5.78 GB for a loaded embedder while the llama-server process's actual RSS was 4.21 GB, stable
	// across samples — a 27% overstatement. It is the right number for "what is this model costing
	// inside Ollama", and the wrong number to call RAM usage.
	//
	// SizeVRAMBytes is the part Ollama places on the GPU; on unified-memory Macs it equals ReportedBytes,
	// which is worth seeing rather than assuming.
	ReportedBytes int64 `json:"reported_bytes"`
	SizeVRAMBytes int64 `json:"size_vram_bytes"`
	// ExpiresAt is when Ollama will evict the model if it stays idle. Zero when not reported.
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	// ContextLength is the window this instance was loaded with — the single biggest reason resident size
	// exceeds on-disk size, because the KV cache scales with it. MEASURED on this machine: a 0.64 GB
	// embedder loaded at its 32k default held 5.78 GB, which is why pkg/rag/embed.go pins num_ctx to 2048.
	ContextLength int `json:"context_length,omitempty"`
}

type ollamaModelDetails struct {
	ParameterSize     string `json:"parameter_size"`
	QuantizationLevel string `json:"quantization_level"`
	// /api/tags reports the window here; /api/ps reports it at the top level. Both are read, and whichever
	// is populated wins — verified against a live Ollama rather than assumed.
	ContextLength int `json:"context_length"`
}

type ollamaInventoryModel struct {
	Name          string             `json:"name"`
	Model         string             `json:"model"`
	Size          int64              `json:"size"`
	SizeVRAM      int64              `json:"size_vram"`
	ExpiresAt     time.Time          `json:"expires_at"`
	ContextLength int                `json:"context_length"`
	Details       ollamaModelDetails `json:"details"`
}

// contextLength reads the window from whichever place this endpoint puts it.
func (m ollamaInventoryModel) contextLength() int {
	if m.ContextLength > 0 {
		return m.ContextLength
	}
	return m.Details.ContextLength
}

type ollamaInventoryResponse struct {
	Models []ollamaInventoryModel `json:"models"`
}

// name prefers the fully-qualified model tag, falling back to the display name.
func (m ollamaInventoryModel) name() string {
	if m.Model != "" {
		return m.Model
	}
	return m.Name
}

// fetchInventory GETs an Ollama inventory endpoint. Errors are returned rather than swallowed so the
// caller can say "Ollama is unreachable" instead of showing an empty list that looks like "no models".
func (client *OllamaClient) fetchInventory(ctx context.Context, path string) ([]ollamaInventoryModel, error) {
	if client.endpoint == "" {
		return nil, fmt.Errorf("ollama endpoint is not configured")
	}
	endpoint, err := url.JoinPath(client.endpoint, path)
	if err != nil {
		return nil, fmt.Errorf("invalid ollama endpoint: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build %s request: %w", path, err)
	}
	response, err := client.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("ollama unreachable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("ollama %s returned %d", path, response.StatusCode)
	}
	var decoded ollamaInventoryResponse
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return decoded.Models, nil
}

// LoadedModels reports the models resident in memory right now (Ollama's /api/ps).
func (client *OllamaClient) LoadedModels(ctx context.Context) ([]LoadedModel, error) {
	raw, err := client.fetchInventory(ctx, "/api/ps")
	if err != nil {
		return nil, err
	}
	loaded := make([]LoadedModel, 0, len(raw))
	for _, model := range raw {
		loaded = append(loaded, LoadedModel{
			Name:          model.name(),
			ReportedBytes: model.Size,
			SizeVRAMBytes: model.SizeVRAM,
			ExpiresAt:     model.ExpiresAt,
			ContextLength: model.contextLength(),
		})
	}
	return loaded, nil
}

// InstalledModels reports every model Ollama has on disk (Ollama's /api/tags).
func (client *OllamaClient) InstalledModels(ctx context.Context) ([]InstalledModel, error) {
	raw, err := client.fetchInventory(ctx, "/api/tags")
	if err != nil {
		return nil, err
	}
	installed := make([]InstalledModel, 0, len(raw))
	for _, model := range raw {
		installed = append(installed, InstalledModel{
			Name:          model.name(),
			SizeBytes:     model.Size,
			ParameterSize: model.Details.ParameterSize,
			Quantization:  model.Details.QuantizationLevel,
			ContextLength: model.contextLength(),
		})
	}
	return installed, nil
}

package ingest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/ingest"
	"patronus/pkg/rag"
)

// Regression: a snapshot written by the Go ingester recorded no embedding model, and the gateway's loader
// refuses an unstamped snapshot (it will not guess between same-dimension embedders) — so every `cmd/ingest`
// corpus was unservable, found when a demo corpus was built with it. The stamp is now written, and this test
// proves the loader the gateway actually uses accepts it, and still refuses a different configured model.
func TestIngestedSnapshotIsStampedWithItsEmbeddingModelAndLoads(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vectors := make([][]float64, len(request.Input))
		for i := range vectors {
			vectors[i] = []float64{1, 0, 0, float64(i + 1)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors})
	}))
	defer ollama.Close()

	dir := t.TempDir()
	doc := "# Calibrate the stage\n\n## Document Overview\n- **Document Type:** Markdown\n\n" +
		"## Content & Text Body\n\n" + strings.Repeat("Turn the actuator until the stage is level. ", 20) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "calibrate.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "corpus.db")
	const model = "qwen3-embedding:0.6b"
	if _, err := ingest.IngestDocuments(context.Background(), ingest.Options{
		Dir: dir, Out: out, OllamaURL: ollama.URL, EmbedModel: model, Batch: 8, Concurrency: 1,
	}); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	store, err := rag.LoadSnapshotWithModel(out, model)
	if err != nil {
		t.Fatalf("the gateway's loader refused a snapshot the Go ingester wrote: %v", err)
	}
	_ = store
	if _, err := rag.LoadSnapshotWithModel(out, "bge-m3"); err == nil {
		t.Fatal("a snapshot stamped with one embedder must be refused for a different configured embedder")
	}
}

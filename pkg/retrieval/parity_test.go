package retrieval

import (
	"context"
	"testing"

	"patronus/pkg/rag"
)

// TestGoRAGParity is the hermetic regression gate for the Go RAG (rewrite plan §8): no live Ollama, no
// Python — a fixture corpus embedded with the deterministic hash backend, fixed queries, and RECORDED
// expected outputs. It locks the three deterministic layers: dense retrieval order, intent gating, and
// friction ranking. Cross-language parity vs Python (dense 100% / BM25 0.83 / full 0.97) is covered by the
// spike harnesses, which need Ollama + the real corpus and so cannot run in CI.
func TestGoRAGParity(t *testing.T) {
	emb := rag.HashEmbedder{Dim: 256}
	ctx := context.Background()

	fixtures := []struct{ id, text, surface string }{
		{"clock", "reset the aspen clock in the settings menu on the touchscreen", "instrument_ui"},
		{"buffer", "electroporation buffer storage temperature and part number", "spec_sheet"},
		{"cli", "run the following command in the command prompt terminal to sync", "cli"},
		{"hw", "unplug the power cable and remove the panel with a screwdriver", "hardware_physical"},
	}
	var rows []rag.Hit
	for _, f := range fixtures {
		v, _ := emb.Embed(ctx, f.text)
		rows = append(rows, rag.Hit{ID: f.id, Text: f.text, Source: "document", Surface: f.surface, Vector: v})
	}
	store := &rag.Store{Rows: rows}
	bm25 := rag.NewBM25(rows)

	// Stage 1 — dense/full retrieval order is deterministic and correct (query strongly matches one doc).
	retrievalCases := map[string]string{
		"reset the aspen clock in the settings menu":     "clock",
		"electroporation buffer storage part number":     "buffer",
		"run the command in the command prompt terminal": "cli",
	}
	for query, wantTop := range retrievalCases {
		refusal, hits, _, err := RetrieveContextFixed(ctx, store, bm25, emb, query)
		if err != nil {
			t.Fatal(err)
		}
		if refusal != nil {
			t.Errorf("retrieval refused for %q (unexpected)", query)
			continue
		}
		if len(hits) == 0 || hits[0].ID != wantTop {
			t.Errorf("query %q top = %v, want %q", query, topID(hits), wantTop)
		}
	}

	// Stage 2 — intent gating is 100% on the recorded set.
	intentCases := map[string]string{
		"how do I reset the clock":               "procedural",
		"what is the part number for the buffer": "spec_lookup",
	}
	intentOK := 0
	for q, want := range intentCases {
		if ClassifyQueryIntent(q) == want {
			intentOK++
		}
	}
	if intentOK != len(intentCases) {
		t.Errorf("intent gating %d/%d, want 100%%", intentOK, len(intentCases))
	}

	// Stage 3 — friction ranking is 100%: the instrument_ui path must beat the hardware path.
	paths := ClusterAndRank([]rag.Hit{
		{ID: "hw", Surface: "hardware_physical", RRFScore: 0.030, Text: "unplug"},
		{ID: "ui", Surface: "instrument_ui", RRFScore: 0.025, Text: "tap"},
	}, 0.40)
	if len(paths) != 2 || paths[0].PathID != "ui" {
		t.Errorf("friction ranking wrong: %+v", paths)
	}
}

func topID(hits []rag.Hit) string {
	if len(hits) == 0 {
		return "<none>"
	}
	return hits[0].ID
}

// RetrieveContextFixed runs pkg/rag retrieval over the whole corpus (deep) with a fixed embedder — a thin
// deterministic wrapper for the gate.
func RetrieveContextFixed(ctx context.Context, store *rag.Store, bm25 *rag.BM25, emb rag.Embedder,
	query string) (*rag.AnswerResult, []rag.Hit, string, error) {
	return rag.RetrieveContext(ctx, store, bm25, emb, query, 5, rag.QueryMode{Scope: ""})
}

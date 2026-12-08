package rag

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestFigureTargetDocDiagnostic prints the real reranked text-hit order for a query against the live
// snapshot, so the figure-selection target document is observed rather than inferred from citation order.
// Skipped unless FIGDIAG_DB and FIGDIAG_Q are set.
func TestFigureTargetDocDiagnostic(t *testing.T) {
	db, q := os.Getenv("FIGDIAG_DB"), os.Getenv("FIGDIAG_Q")
	if db == "" || q == "" {
		t.Skip("FIGDIAG_DB/FIGDIAG_Q not set")
	}
	store, err := LoadSnapshotWithModel(db, "qwen3-embedding:0.6b")
	if err != nil {
		t.Fatal(err)
	}
	emb := NewOllamaEmbedder("http://127.0.0.1:11434", "qwen3-embedding:0.6b")
	qv, err := emb.Embed(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	bm := NewBM25(store.Rows)
	deep := store.DenseSearch(qv, hierDepth, "")
	bm25Hits := bm.Search(q, hierPoolSize, "")
	textDeep := make([]Hit, 0, len(deep))
	for _, h := range deep {
		if h.Source != "document.figure" {
			textDeep = append(textDeep, h)
		}
	}
	pool := BlendLexical(bm25Hits, RouteAndPool(textDeep, 5, hierPoolSize), hierPoolSize)
	textHits := MergeRerankDense(nil, pool, 8) // no reranker available here: pool order
	t.Logf("TEXT HIT ORDER (pool, no cross-encoder):")
	counts := map[string]int{}
	for i, h := range textHits {
		counts[h.DocID]++
		if i < 8 {
			t.Logf("  %d  %-16s %s", i, h.Source, h.DocID)
		}
	}
	first := ""
	for _, h := range textHits {
		if !strings.HasPrefix(h.DocID, "sfcase:") {
			first = h.DocID
			break
		}
	}
	t.Logf("first non-case doc (= targetDoc): %s  (contributes %d text hits)", first, counts[first])
	for d, n := range counts {
		if d != first && n > 0 && !strings.HasPrefix(d, "sfcase:") {
			t.Logf("   other grounded doc: %-58s %d hits", d, n)
		}
	}
	figs := WithNearestFigures(textHits, deep, hierMaxFigures)
	t.Logf("figures attached: %d", len(figs)-len(textHits))
}

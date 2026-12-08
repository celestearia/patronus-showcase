package rag

import (
	"fmt"
	"testing"
)

// The parallel DenseSearch must be indistinguishable from a sequential scan: no shard boundary may drop
// or duplicate a row, ordering must hold end-to-end, and the source filter must apply across shards.
func TestDenseSearchParallelSharding(t *testing.T) {
	const n = 2500 // > the ~1k-per-worker floor, so this genuinely fans out across cores
	rows := make([]Hit, n)
	for i := range rows {
		src := "document"
		if i%2 == 1 {
			src = "email"
		}
		rows[i] = Hit{ID: fmt.Sprintf("r%04d", i), Source: src, Vector: []float64{float64(i), 1}}
	}
	store := &Store{Rows: rows}
	q := []float64{6, 1} // exactly matches r0006 (even index -> "document")

	// Full deep scan: every row returned once, sorted ascending, nearest is the exact match.
	all := store.DenseSearch(q, n, "")
	if len(all) != n {
		t.Fatalf("sharded scan changed the row count: %d != %d (dropped/duplicated across shards)", len(all), n)
	}
	if all[0].ID != "r0006" || !approx(all[0].Distance, 0) {
		t.Fatalf("nearest = %s dist=%v, want r0006 @ 0", all[0].ID, all[0].Distance)
	}
	seen := map[string]bool{}
	for i, h := range all {
		if seen[h.ID] {
			t.Fatalf("duplicate row %s across shards", h.ID)
		}
		seen[h.ID] = true
		if i > 0 && h.Distance < all[i-1].Distance {
			t.Fatalf("not ascending at %d: %v < %v", i, h.Distance, all[i-1].Distance)
		}
	}

	// Source filter across shard boundaries: only the 1250 even ("document") rows survive.
	docs := store.DenseSearch(q, n, "document")
	if len(docs) != n/2 {
		t.Fatalf("filtered scan = %d rows, want %d", len(docs), n/2)
	}
	for _, h := range docs {
		if h.Source != "document" {
			t.Fatalf("filter leaked a %q row across a shard", h.Source)
		}
	}
}

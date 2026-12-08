package gorag

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"patronus/pkg/rag"
)

func poolOf(ids ...string) []rag.Hit {
	hits := make([]rag.Hit, len(ids))
	for i, id := range ids {
		hits[i] = rag.Hit{ID: id, Text: "text-" + id}
	}
	return hits
}

func idsOf(hits []rag.Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.ID
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A well-formed worker response reorders the pool by the returned id order; the sent pool carries the text.
func TestRerankReorders(t *testing.T) {
	var gotQuery string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string                      `json:"query"`
			Pool  []struct{ ID, Text string } `json:"pool"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotQuery = body.Query
		_ = json.NewEncoder(w).Encode(map[string]any{"ranked": []map[string]any{{"id": "c"}, {"id": "a"}, {"id": "b"}}})
	}))
	defer worker.Close()

	c := newRerankClient(worker.URL, "")
	out, err := c.rerank("how do I change the clock", poolOf("a", "b", "c"))
	if err != nil {
		t.Fatalf("rerank err: %v", err)
	}
	if gotQuery != "how do I change the clock" {
		t.Errorf("worker got query %q", gotQuery)
	}
	if !eq(idsOf(out), []string{"c", "a", "b"}) {
		t.Fatalf("reordered = %v; want c,a,b", idsOf(out))
	}
}

// A candidate the worker omits must be appended (never silently dropped), in pool order.
func TestRerankAppendsOmitted(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ranked": []map[string]any{{"id": "b"}}}) // omits a, c
	}))
	defer worker.Close()
	out, _ := newRerankClient(worker.URL, "").rerank("q", poolOf("a", "b", "c"))
	if !eq(idsOf(out), []string{"b", "a", "c"}) {
		t.Fatalf("got %v; want b,a,c (omitted appended in pool order)", idsOf(out))
	}
}

// Fail-OPEN: a worker error returns the pool UNCHANGED plus an error, so rag.Rerank keeps routed-only order.
func TestRerankFailsOpen(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	defer worker.Close()
	pool := poolOf("a", "b", "c")
	out, err := newRerankClient(worker.URL, "").rerank("q", pool)
	if err == nil {
		t.Fatal("want an error on 503")
	}
	if !eq(idsOf(out), []string{"a", "b", "c"}) {
		t.Fatalf("failed rerank must return pool unchanged, got %v", idsOf(out))
	}
}

func TestRerankEmptyPool(t *testing.T) {
	out, err := newRerankClient("http://127.0.0.1:0", "").rerank("q", nil)
	if err != nil || len(out) != 0 {
		t.Fatalf("empty pool should be a no-op, got %v err=%v", out, err)
	}
}

// An unreachable worker fails open too (no panic, pool preserved).
func TestRerankUnreachableWorker(t *testing.T) {
	pool := poolOf("a", "b")
	out, err := newRerankClient("http://127.0.0.1:0", "tok").rerank("q", pool)
	if err == nil {
		t.Fatal("want an error for an unreachable worker")
	}
	if !eq(idsOf(out), []string{"a", "b"}) {
		t.Fatalf("unreachable worker must return pool unchanged, got %v", idsOf(out))
	}
}

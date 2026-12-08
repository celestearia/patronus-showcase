// Rerank client — the gorag seam to the worker's Stage-2 cross-encoder (spike 16). Keeps pkg/rag free of HTTP:
// this builds a rag.RerankFn that POSTs the routed pool to the worker's /api/rerank and returns it reordered.
// CRITICALITY: MED (retrieval quality when enabled). DEPENDS ON: worker /api/rerank (patronus_ingest.rerank).
package gorag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"patronus/pkg/rag"
)

const workerAuthHeader = "X-Patronus-Worker-Token"

type rerankClient struct {
	url   string
	token string
	hc    *http.Client
}

func newRerankClient(endpoint, token string) *rerankClient {
	return &rerankClient{
		url:   strings.TrimRight(endpoint, "/") + "/api/rerank",
		token: token,
		hc:    &http.Client{Timeout: 20 * time.Second},
	}
}

// rerank posts the pool to the worker's cross-encoder and returns it reordered best-first. On ANY fault (worker
// down, non-200, bad body, empty result) it returns the pool UNCHANGED plus the error, so rag.Rerank degrades
// to routed-only order rather than failing the request. A pool item the worker omits is appended in pool order,
// so no candidate is ever silently dropped.
func (c *rerankClient) rerank(query string, pool []rag.Hit) ([]rag.Hit, error) {
	if len(pool) == 0 {
		return pool, nil
	}
	type item struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	reqItems := make([]item, len(pool))
	for i, h := range pool {
		reqItems[i] = item{ID: h.ID, Text: h.Text}
	}
	body, err := json.Marshal(map[string]any{"query": query, "pool": reqItems})
	if err != nil {
		return pool, err
	}
	req, err := http.NewRequest(http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return pool, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set(workerAuthHeader, c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return pool, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return pool, fmt.Errorf("rerank: status %d", resp.StatusCode)
	}
	var out struct {
		Ranked []struct {
			ID string `json:"id"`
		} `json:"ranked"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return pool, err
	}
	byID := make(map[string]rag.Hit, len(pool))
	for _, h := range pool {
		byID[h.ID] = h
	}
	reordered := make([]rag.Hit, 0, len(pool))
	seen := make(map[string]bool, len(pool))
	for _, r := range out.Ranked {
		if h, ok := byID[r.ID]; ok && !seen[r.ID] {
			reordered = append(reordered, h)
			seen[r.ID] = true
		}
	}
	if len(reordered) == 0 {
		return pool, fmt.Errorf("rerank: empty result")
	}
	for _, h := range pool { // any candidate the worker omitted keeps its place, no silent drops
		if !seen[h.ID] {
			reordered = append(reordered, h)
		}
	}
	return reordered, nil
}

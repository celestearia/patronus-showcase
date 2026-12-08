package llm

// Entity disclosure: the right-panel data source for the butler UI (Docs/plans/design/
// entity-disclosure-build.md).
//
// Business purpose: on an entity click, fetch that entity's curated facts + related items from the
// worker so the Chat surface can open its disclosure panel. Phase 1 handles cases only.
// Criticality: MEDIUM - reads already-scrubbed corpus facts; must fail closed (a worker error yields
// an error here, never a fabricated panel) and reuse the worker-auth channel.
// Interconnections: consumed by pkg/api (DiscloseEntity handler) and pkg/server; talks to the Python
// worker's /api/entity (services/ingest/.../web.py -> rag.disclose).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ErrEntityNotFound signals the worker had no disclosure for the requested entity (unknown/
// unsupported type or missing case). The handler maps it to a sanitized 404.
var ErrEntityNotFound = errors.New("entity not found")

// DisclosureData is the right-panel payload the browser renders (mirrors the worker output and the
// client's types.ts DisclosureData).
type DisclosureData struct {
	ID       string              `json:"id"`
	Kind     string              `json:"kind"`
	Title    string              `json:"title"`
	Facts    []DisclosureFact    `json:"facts"`
	Sections []DisclosureSection `json:"sections"`
	// Confidentiality is the document classification badge (e.g. "Confidential", "Proprietary"); empty
	// for non-document entities. Derived server-side from the source path, which is never itself exposed.
	Confidentiality string `json:"confidentiality,omitempty"`
	// Excerpt is a short, PII-scrubbed body preview for sources whose content isn't otherwise shown (email):
	// email addresses, phone numbers, and postal addresses are redacted and people reduced to "John S." by the
	// reflex before it is ever set. Empty for other entity kinds, or when the scrub was unavailable (the panel
	// then shows metadata only — content is never shown unscrubbed).
	Excerpt string `json:"excerpt,omitempty"`
}

// DisclosureFact is one label/value row in the panel header.
type DisclosureFact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// DisclosureSection is a titled list of related entities (e.g. "Related cases").
type DisclosureSection struct {
	Title string          `json:"title"`
	Rows  []DisclosureRow `json:"rows"`
}

// DisclosureRow is one related-entity row; ID lets the client drill in (Phase 3).
type DisclosureRow struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Meta  string `json:"meta"`
	Chip  string `json:"chip,omitempty"`
}

// EntityDiscloser fetches the disclosure panel for a typed entity reference.
type EntityDiscloser interface {
	DiscloseEntity(ctx context.Context, entityType, ref string) (DisclosureData, error)
}

type workerEntityRequest struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
}

// DiscloseEntity calls the worker's /api/entity and returns the typed disclosure. A worker 404
// becomes ErrEntityNotFound; any other non-200 or transport failure is an error so the handler
// fails closed rather than showing an empty/fabricated panel.
func (runtime *WorkerRuntime) DiscloseEntity(ctx context.Context, entityType, ref string) (DisclosureData, error) {
	entityURL, err := url.JoinPath(runtime.endpoint, "/api/entity")
	if err != nil {
		return DisclosureData{}, fmt.Errorf("worker endpoint: %w", err)
	}
	body, err := json.Marshal(workerEntityRequest{Type: entityType, Ref: ref})
	if err != nil {
		return DisclosureData{}, fmt.Errorf("encode entity request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, entityURL, bytes.NewReader(body))
	if err != nil {
		return DisclosureData{}, fmt.Errorf("build entity request: %w", err)
	}
	runtime.setHeaders(httpRequest)

	httpResponse, err := runtime.httpClient.Do(httpRequest)
	if err != nil {
		return DisclosureData{}, fmt.Errorf("call worker: %w", err)
	}
	defer httpResponse.Body.Close()
	if httpResponse.StatusCode == http.StatusNotFound {
		return DisclosureData{}, ErrEntityNotFound
	}
	if httpResponse.StatusCode != http.StatusOK {
		return DisclosureData{}, fmt.Errorf("worker status %d", httpResponse.StatusCode)
	}

	var parsed DisclosureData
	if err := json.NewDecoder(httpResponse.Body).Decode(&parsed); err != nil {
		return DisclosureData{}, fmt.Errorf("decode worker disclosure: %w", err)
	}
	return parsed, nil
}

// Package api — Admin corpus registry endpoint.
//
// BUSINESS PURPOSE: the operator plane's corpus panel proxied the PYTHON WORKER for LanceDB table counts and
// called the result "LanceDB corpus". Two things were wrong with that. It read "unreachable" on every
// Go-native deployment, because the worker is exactly what the Go query path replaced and it is not running.
// And LanceDB is the INGEST-side store: what an answer is actually grounded in is the exported SQLite
// snapshot the gateway loads at boot. So the panel reported a database chat does not read, by asking a
// service that is not running.
//
// This reports the corpora that actually answer, measured locally: the registry's rows plus a live probe of
// each one. No worker, no network — rag.VerifySnapshot answers in aggregate SQL (measured at 122 ms on the
// real 41 MB corpus), so every row can be probed on every request.
//
// CRITICALITY: MED — observability, but of the thing that decides what every answer is grounded in. A nil
// store fails closed rather than rendering an empty registry, because "no corpora registered" and "cannot
// read the registry" are different facts and only one of them means the operator should go look at the data.
package api

import (
	"context"
	"encoding/json"
	"net/http"

	"patronus/pkg/corpus"
	"patronus/pkg/rag"
	"patronus/pkg/storage"
)

// CorpusRegistryReader is the registry surface this endpoint needs (satisfied by the SQLite store).
type CorpusRegistryReader interface {
	Corpora(ctx context.Context) ([]storage.CorpusRow, error)
}

// AdminCorporaHandler serves the corpus registry with a live probe of each row.
type AdminCorporaHandler struct {
	store      CorpusRegistryReader
	root       string // the corpus root every path must resolve inside
	embedModel string // what the gateway queries with; a corpus built with another model cannot serve
}

// NewAdminCorporaHandler builds the handler. A nil store makes the route fail closed.
func NewAdminCorporaHandler(store CorpusRegistryReader, root, embedModel string) *AdminCorporaHandler {
	return &AdminCorporaHandler{store: store, root: root, embedModel: embedModel}
}

// CorpusView is one registered corpus as the operator plane renders it.
//
// Path and ResolvedPath are both present on purpose: the registered path is what an operator typed and what
// a role change would move, while the resolved one is the file actually opened. When a corpus is missing,
// the difference between those two is usually the answer.
type CorpusView struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Role         string `json:"role"`
	Kind         string `json:"kind"`
	Path         string `json:"path"`
	ResolvedPath string `json:"resolved_path"`

	Available bool   `json:"available"`
	Reason    string `json:"reason"` // closed vocabulary from pkg/corpus
	Detail    string `json:"detail"` // prose for the operator

	// Measured from the snapshot itself, not from the registry row. EmbeddingModel is the model the corpus
	// was BUILT with; compare it against the response's embed_model, which is what queries are built with.
	EmbeddingModel string `json:"embedding_model"`
	SchemaVersion  int    `json:"schema_version"`
	Dim            int    `json:"dim"`
	Chunks         int    `json:"chunks"`
	SizeBytes      int64  `json:"size_bytes"`
	// Sources is per-label CHUNKS and DOCS. It was chunks only, rendered under the bare source label, which
	// read as a document count — 315 under "salesforce.case" for a corpus holding 128 cases.
	Sources  map[string]SourceCountView `json:"sources"`
	Problems []string                   `json:"problems"`
}

// SourceCountView is one source label's contribution: chunks, and the documents they came from. Two numbers
// because they differ by 2–3x and a single one cannot be labelled well enough to say which it is.
type SourceCountView struct {
	Chunks int `json:"chunks"`
	Docs   int `json:"docs"`
}

// CorporaResponse is the registry plus the context needed to read it.
type CorporaResponse struct {
	OK      bool         `json:"ok"`
	Corpora []CorpusView `json:"corpora"`
	// Root and EmbedModel are the two deployment facts that decide whether a row can serve, so the panel can
	// explain an unavailable corpus without the operator going to read the environment.
	Root       string `json:"root"`
	EmbedModel string `json:"embed_model"`
	// IngestStore names where a re-ingest WRITES, which is a different store from the ones above and is only
	// readable when the Python worker runs. Named rather than measured: claiming counts for a store this
	// process cannot open is how the old panel came to report a database chat does not read.
	IngestStore string `json:"ingest_store"`
}

// The ingest-side store. A constant, not a measurement: the gateway does not open LanceDB, and the honest
// thing to show an operator is where re-ingest writes plus the fact that chat keeps serving the snapshot
// until a refresh publishes a new one.
const ingestStoreDescription = "LanceDB (ingest side, via the Python worker) — re-ingest writes here; " +
	"chat keeps serving the exported snapshot until `make snapshot-refresh` publishes a new one"

// HandleCorpora handles GET /api/v1/admin/corpora.
func (h *AdminCorporaHandler) HandleCorpora(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.corpora")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Corpus registry unavailable"})
		return
	}
	rows, err := h.store.Corpora(r.Context())
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Could not read the corpus registry"})
		return
	}

	// Sort BEFORE probing, so the response order is decided by pkg/corpus (which owns what the roles mean)
	// rather than by a second copy of that ranking here.
	refs := make([]corpus.Ref, 0, len(rows))
	for _, row := range rows {
		refs = append(refs, corpus.Ref{
			ID: row.ID, Label: row.Label, Path: row.Path,
			Role: corpus.Role(row.Role), Kind: corpus.Kind(row.Kind),
		})
	}
	views := make([]CorpusView, 0, len(refs))
	for _, ref := range corpus.Sorted(refs) {
		row := ref // the view's identity fields all come from the ref now
		status := corpus.Probe(h.root, ref, h.embedModel)
		views = append(views, CorpusView{
			ID: row.ID, Label: row.Label, Role: string(row.Role), Kind: string(row.Kind), Path: row.Path,
			ResolvedPath:   status.ResolvedPath,
			Available:      status.Available,
			Reason:         string(status.Reason),
			Detail:         status.Detail,
			EmbeddingModel: status.EmbeddingModel,
			SchemaVersion:  status.SchemaVersion,
			Dim:            status.Dim,
			Chunks:         status.Chunks,
			SizeBytes:      status.SizeBytes,
			Sources:        sourceCountViews(status.Sources),
			Problems:       problemsOrEmpty(status.Problems),
		})
	}
	_ = json.NewEncoder(w).Encode(CorporaResponse{
		OK: true, Corpora: views, Root: h.root, EmbedModel: h.embedModel,
		IngestStore: ingestStoreDescription,
	})
}

// sourceCountViews converts the probe's counts into the wire shape. A nil map becomes an empty object, so the
// client can iterate it without a guard.
func sourceCountViews(counts map[string]rag.SourceCount) map[string]SourceCountView {
	views := make(map[string]SourceCountView, len(counts))
	for label, count := range counts {
		views[label] = SourceCountView{Chunks: count.Chunks, Docs: count.Docs}
	}
	return views
}

// problemsOrEmpty keeps the JSON field an array rather than null, so the client can map over it unguarded.
func problemsOrEmpty(problems []string) []string {
	if problems == nil {
		return []string{}
	}
	return problems
}

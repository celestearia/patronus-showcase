// Package api — Admin database-health endpoint.
//
// BUSINESS PURPOSE: the "DB health" panel reported the LanceDB corpus from the worker and, for the one
// store the gateway itself owns, the words "SQLite · local" with a promise that gauges would land later.
// These are the measured counts behind that promise.
// CRITICALITY: MED - observability. A nil store fails closed with 503 rather than rendering zeroes, which
// would read as an empty database rather than an absent one.
package api

import (
	"context"
	"encoding/json"
	"net/http"

	"patronus/pkg/storage"
)

// SessionStoreReader is the statistics surface this endpoint needs (satisfied by the SQLite store).
type SessionStoreReader interface {
	SessionStoreStats(ctx context.Context, path string) (storage.SessionStoreStats, error)
}

// AdminDBHandler serves the gateway's own database statistics.
type AdminDBHandler struct {
	store SessionStoreReader
	path  string
}

// NewAdminDBHandler builds the handler. A nil store makes the route fail closed.
func NewAdminDBHandler(store SessionStoreReader, path string) *AdminDBHandler {
	return &AdminDBHandler{store: store, path: path}
}

// DBHealthResponse is the gateway store's measured state.
type DBHealthResponse struct {
	OK    bool                      `json:"ok"`
	Store storage.SessionStoreStats `json:"store"`
}

// HandleDB handles GET /api/v1/admin/db.
func (h *AdminDBHandler) HandleDB(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.db")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Session store unavailable"})
		return
	}
	stats, err := h.store.SessionStoreStats(r.Context(), h.path)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Could not read the session store"})
		return
	}
	_ = json.NewEncoder(w).Encode(DBHealthResponse{OK: true, Store: stats})
}

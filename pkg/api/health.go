// Package api contains browser-facing gateway route handlers.
//
// Business purpose: expose the HTTP contract used by the React Chat/Admin
// surfaces while keeping validation and errors consistent.
// Criticality: HIGH - every handler sits on the suspicious browser boundary.
// Interconnections: mounted by pkg/server; later handlers call worker, Ollama,
// auth, CSRF, storage, and audit packages.
package api

import (
	"net/http"

	"patronus/pkg/httpx"
	"patronus/pkg/llm"
)

// HealthResponse is the public gateway liveness response.
//
// IT NO LONGER CARRIES AN IDENTITY. This route is unauthenticated by design -- it is a liveness probe --
// and it used to call EnsureLocalUserSession, which meant a monitoring check CREATED an identity and set
// a cookie as a side effect, then published the id on an unauthenticated endpoint. Neither is acceptable
// once that id names a real account: the client learns who it is from GET /api/v1/auth/session.
type HealthResponse struct {
	RequestID string          `json:"request_id"`
	Service   string          `json:"service"`
	Status    string          `json:"status"`
	Model     llm.ModelHealth `json:"model"`
}

// Health handles GET /healthz.
func Health(statusChecker llm.ModelStatusChecker, chatModel string) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		modelHealth := llm.ModelHealth{
			Status:    "unavailable",
			ChatModel: chatModel,
			ErrorCode: "runtime_status_unconfigured",
		}
		if statusChecker != nil {
			modelHealth = statusChecker.CheckModel(request.Context(), chatModel)
		}
		status := "ok"
		if modelHealth.Status != "available" {
			status = "degraded"
		}
		_ = httpx.WriteJSON(response, http.StatusOK, HealthResponse{
			RequestID: httpx.RequestID(request),
			Service:   "patronus-go-gateway",
			Status:    status,
			Model:     modelHealth,
		})
	}
}

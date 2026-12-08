package api

import (
	"net/http"

	"patronus/pkg/httpx"
)

// IndexResponse is the local developer-facing gateway status response.
type IndexResponse struct {
	RequestID  string `json:"request_id"`
	Service    string `json:"service"`
	Status     string `json:"status"`
	HealthPath string `json:"health_path"`
	ChatPath   string `json:"chat_path"`
	AuthPath   string `json:"auth_path"`
}

// Index handles GET / for local testing and developer orientation.
func Index(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
		return
	}
	// No identity is minted or published here, for the same reason as /healthz: this route is reachable
	// unauthenticated, and creating an account-shaped id as a side effect of being browsed is not a
	// behaviour an unauthenticated endpoint should have.
	_ = httpx.WriteJSON(response, http.StatusOK, IndexResponse{
		RequestID:  httpx.RequestID(request),
		Service:    "patronus-go-gateway",
		Status:     "ok",
		HealthPath: "/healthz",
		ChatPath:   "/api/chat",
		AuthPath:   "/api/v1/auth/session",
	})
}

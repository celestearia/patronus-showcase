// Package api contains unit tests for browser-facing gateway endpoints.
//
// Business purpose: Verify health endpoint behavior, request ID handling, and session cookie generation.
// Criticality: HIGH - protects entrypoint health checks.
// Interconnections: Tests Health handler using httptest.
package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"patronus/pkg/api"
	"patronus/pkg/llm"
)

type mockStatusChecker struct {
	health llm.ModelHealth
}

func (m *mockStatusChecker) CheckModel(ctx context.Context, model string) llm.ModelHealth {
	return m.health
}

func TestHealthHandler_NilChecker(t *testing.T) {
	handler := api.Health(nil, "llama3")
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var res api.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}

	if res.Status != "degraded" {
		t.Errorf("expected status degraded with nil checker, got %s", res.Status)
	}
	if res.Service != "patronus-go-gateway" {
		t.Errorf("expected service patronus-go-gateway, got %s", res.Service)
	}
}

func TestHealthHandler_AvailableModel(t *testing.T) {
	checker := &mockStatusChecker{
		health: llm.ModelHealth{
			Status:    "available",
			ChatModel: "llama3",
		},
	}
	handler := api.Health(checker, "llama3")
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var res api.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}

	if res.Status != "ok" {
		t.Errorf("expected status ok with available model, got %s", res.Status)
	}
}

func TestHealthHandler_MethodNotAllowed(t *testing.T) {
	handler := api.Health(nil, "llama3")
	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404 for POST /healthz, got %d", rec.Code)
	}
}

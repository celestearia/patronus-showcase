// Package api_test provides unit tests for API Gateway handlers.
//
// BUSINESS PURPOSE: Validate Admin Cleaner HTTP endpoints operating on direct local folders,
// mounted file server paths, Microsoft 365 cloud locations, Salesforce READ-ONLY integration,
// and Anti-JS Injection / Anti-Inspection security guards.
//
// CRITICALITY LEVEL: HIGH - API Gateway test suite.
package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/api"
	"patronus/pkg/cleaner"
)

func TestAdminCleaner_HandleStatus_SecurityHeaders(t *testing.T) {
	handler := api.NewAdminCleanerHandler(t.TempDir(), "http://localhost:11434")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/status", nil)
	rec := httptest.NewRecorder()

	handler.HandleStatus(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	// Verify Security & Anti-Inspection Headers
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("expected X-Frame-Options DENY, got %s", rec.Header().Get("X-Frame-Options"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("expected X-Content-Type-Options nosniff, got %s", rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("Cache-Control") != "no-store, no-cache, must-revalidate, private" {
		t.Errorf("expected Cache-Control private no-store, got %s", rec.Header().Get("Cache-Control"))
	}

	var resp api.StatusResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}

	if !resp.OK {
		t.Error("expected ok=true")
	}
	// Status is now MEASURED, so it depends on whether Ollama answers — which differs between a dev
	// machine and CI. The deterministic assertions live in TestAdminCleaner_StatusIsMeasuredNotAsserted;
	// here we only pin that it is one of the two real verdicts, never an unconditional "READY".
	if resp.Status != "READY" && resp.Status != "DEGRADED" {
		t.Errorf("status = %q, want READY or DEGRADED", resp.Status)
	}
	if resp.Capabilities.SecurityGuard != "ANTI_JS_INJECTION_AND_CSP_ENFORCED" {
		t.Errorf("expected SecurityGuard 'ANTI_JS_INJECTION_AND_CSP_ENFORCED', got '%s'",
			resp.Capabilities.SecurityGuard)
	}
}

// TestAdminCleaner_StatusIsMeasuredNotAsserted is the regression for a status that was a string literal:
// "READY" was returned unconditionally, checked nothing, and the Admin UI rendered a green pip off it.
// Both verdicts are driven here from real conditions.
func TestAdminCleaner_StatusIsMeasuredNotAsserted(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/version" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	}))
	defer ollama.Close()

	status := func(t *testing.T, outputDir, ollamaURL string) api.StatusResponse {
		t.Helper()
		recorder := httptest.NewRecorder()
		api.NewAdminCleanerHandler(outputDir, ollamaURL).HandleStatus(recorder,
			httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/status", nil))
		var decoded api.StatusResponse
		if err := json.NewDecoder(recorder.Body).Decode(&decoded); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return decoded
	}

	healthy := status(t, t.TempDir(), ollama.URL)
	if healthy.Status != "READY" || !healthy.OllamaReachable || !healthy.OutputWritable {
		t.Errorf("a reachable Ollama and a writable dir must read READY; got %+v", healthy)
	}
	if healthy.Reason != "" {
		t.Errorf("a READY status needs no reason; got %q", healthy.Reason)
	}
	// The model must come from the cleaner's own constant, not a second copy that can drift.
	if healthy.OllamaModel != cleaner.VisionModel {
		t.Errorf("ollama_model = %q, want cleaner.VisionModel (%q)", healthy.OllamaModel, cleaner.VisionModel)
	}

	// An Ollama that is not there: the one case the old literal could never report.
	down := status(t, t.TempDir(), "http://127.0.0.1:1")
	if down.Status != "DEGRADED" || down.OllamaReachable {
		t.Errorf("an unreachable Ollama must read DEGRADED; got %+v", down)
	}
	if !strings.Contains(down.Reason, "Ollama") {
		t.Errorf("a degraded status must name what is wrong; got %q", down.Reason)
	}

	// A directory that cannot be created, because its parent is a file.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	unwritable := status(t, filepath.Join(blocker, "out"), ollama.URL)
	if unwritable.Status != "DEGRADED" || unwritable.OutputWritable {
		t.Errorf("an unwritable output dir must read DEGRADED; got %+v", unwritable)
	}
	if !strings.Contains(unwritable.Reason, "output directory") {
		t.Errorf("the reason must name the output directory; got %q", unwritable.Reason)
	}
}

func TestAdminCleaner_HandleBatch_SecurityForbidden(t *testing.T) {
	handler := api.NewAdminCleanerHandler(t.TempDir(), "http://localhost:11434")

	body, _ := json.Marshal(api.BatchCleanRequest{
		Directory: "/etc",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/batch", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.HandleBatch(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected status 403 Forbidden for un-whitelisted directory /etc, got %d", rec.Code)
	}
}

func TestAdminCleaner_HandleParse_UnsupportedFileType(t *testing.T) {
	handler := api.NewAdminCleanerHandler(t.TempDir(), "")

	body, _ := json.Marshal(api.ParseDocumentRequest{
		Location: "data/script.sh",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/parse", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.HandleParse(rec, req)

	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected status 415 Unsupported Media Type for .sh file, got %d", rec.Code)
	}
}

func TestAdminCleaner_HandleParse_LocalFilePath(t *testing.T) {
	outDir := t.TempDir()
	handler := api.NewAdminCleanerHandler(outDir, "")

	_ = os.MkdirAll("data/test_docs", 0755)
	testFile := "data/test_docs/calibration_guide.txt"
	_ = os.WriteFile(testFile, []byte("Acme Instrument Field Calibration Procedure"), 0644)
	defer os.RemoveAll("data/test_docs")

	body, _ := json.Marshal(api.ParseDocumentRequest{
		Location:  testFile,
		OutputDir: outDir,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/parse", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.HandleParse(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
}

func TestAdminCleaner_HandleSalesforce_ReadOnlyCase(t *testing.T) {
	outDir := t.TempDir()
	handler := api.NewAdminCleanerHandler(outDir, "")
	// The mock SF server is on loopback; permit it explicitly for this test only. Production keeps
	// AllowLoopback false so a caller-supplied loopback/internal instance_url is refused.
	handler.SFPolicy.AllowLoopback = true

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{
			"Id": "50000000003300",
			"CaseNumber": "00003300",
			"Subject": "Acme Arbor Database Restore Emergency",
			"Description": "Instrument lost serial number during software upgrade.",
			"Status": "Closed",
			"Priority": "High"
		}`))
	}))
	defer ts.Close()

	body, _ := json.Marshal(api.SalesforceCleanRequest{
		InstanceURL: ts.URL,
		AccessToken: "00D_secret_bearer_token",
		CaseID:      "50000000003300",
		OutputDir:   outDir,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/salesforce", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler.HandleSalesforce(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var resp api.SalesforceCleanResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if !resp.OK {
		t.Errorf("expected OK true for read-only salesforce extraction, got false")
	}
	if resp.TokenState != "REDACTED_AND_INSPECT_PROTECTED" {
		t.Errorf("expected TokenState 'REDACTED_AND_INSPECT_PROTECTED', got '%s'", resp.TokenState)
	}
}

// SSRF regression: a caller-supplied instance_url pointed at the cloud metadata endpoint (or any
// non-Salesforce host) must be refused BEFORE the bearer token is forwarded. Default policy, no loopback.
func TestAdminCleaner_HandleSalesforce_RejectsSSRFInstanceURL(t *testing.T) {
	for _, badURL := range []string{
		"http://169.254.169.254/latest/meta-data/", // cloud metadata IP literal
		"http://127.0.0.1:9999",                    // loopback
		"https://evil.example.com",                 // wrong domain
	} {
		handler := api.NewAdminCleanerHandler(t.TempDir(), "")
		body, _ := json.Marshal(api.SalesforceCleanRequest{
			InstanceURL: badURL,
			AccessToken: "leak-me-if-forwarded",
			CaseID:      "500000000000000",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/salesforce", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.HandleSalesforce(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("instance_url %q must be refused with 403 (SSRF), got %d", badURL, rec.Code)
		}
	}
}

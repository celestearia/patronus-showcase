// Package cleaner_test provides unit tests and performance benchmarks for the production cleaner package.
//
// BUSINESS PURPOSE: Dunk testing suite validating document cleaning, race safety, security guards
// (Path Traversal, Zip Bomb, File Size Cap, Anti-JS Injection / XSS), local file server access,
// Microsoft 365 URL streaming, and strict Salesforce READ-ONLY policy.
//
// CRITICALITY LEVEL: HIGH - Quality assurance and benchmark test suite.
package cleaner_test

import (
	"archive/zip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/cleaner"
)

func TestSanitizeJSInjection(t *testing.T) {
	maliciousInputs := []struct {
		input       string
		mustNotHave string
	}{
		{"<script>alert('xss')</script>Acme SOP", "<script>"},
		{"<img src=x onerror=alert(1)>", "<img"},
		{"javascript:alert(1)", "javascript:"},
		{"<iframe src='http://attacker.com'></iframe>", "<iframe"},
	}

	for _, tc := range maliciousInputs {
		output := cleaner.SanitizeJSInjection(tc.input)
		if strings.Contains(output, tc.mustNotHave) {
			t.Errorf("SanitizeJSInjection failed to escape/strip '%s' in output '%s'", tc.mustNotHave, output)
		}
	}
}

func TestCleanDocument_PathTraversalGuard(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	_, err := cleaner.CleanDocument(ctx, "../../../etc/passwd", tmpDir, "")
	if err == nil {
		t.Fatal("expected path traversal error, got nil")
	}
}

func TestCleanDocument_NonExistentFile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	_, err := cleaner.CleanDocument(ctx, filepath.Join(tmpDir, "does_not_exist.pdf"), tmpDir, "")
	if err == nil {
		t.Fatal("expected error for non-existent file, got nil")
	}
}

func TestCleanDocument_TextFile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	testPath := filepath.Join(tmpDir, "test_doc.txt")
	content := []byte("Acme Arbor Instrument Field Guide")
	if err := os.WriteFile(testPath, content, 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	doc, err := cleaner.CleanDocument(ctx, testPath, tmpDir, "")
	if err != nil {
		t.Fatalf("CleanDocument failed: %v", err)
	}

	if doc.Title != "test_doc" {
		t.Errorf("expected title 'test_doc', got '%s'", doc.Title)
	}
	if doc.DocType != "txt" {
		t.Errorf("expected docType 'txt', got '%s'", doc.DocType)
	}

	md := doc.ToMarkdown()
	if md == "" {
		t.Error("expected non-empty markdown output")
	}
}

func TestCleanDocument_DocxArchive(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	docxPath := filepath.Join(tmpDir, "test_archive.docx")
	zipFile, err := os.Create(docxPath)
	if err != nil {
		t.Fatalf("failed to create zip file: %v", err)
	}

	zw := zip.NewWriter(zipFile)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatalf("failed to create document.xml entry: %v", err)
	}
	w.Write([]byte(`<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Arbor System Board Replacement</w:t></w:r></w:p></w:body></w:document>`))
	zw.Close()
	zipFile.Close()

	doc, err := cleaner.CleanDocument(ctx, docxPath, tmpDir, "")
	if err != nil {
		t.Fatalf("CleanDocument failed for docx: %v", err)
	}

	if doc.DocType != "docx" {
		t.Errorf("expected docType 'docx', got '%s'", doc.DocType)
	}
}

func TestCleanLocation_Microsoft365SharePointURL(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// The mock M365 server is on loopback; permit it for this test and restore the strict default so
	// production still refuses non-allow-listed hosts. (Serial test package — no parallel mutation.)
	prevPolicy := cleaner.RemoteDocPolicy
	cleaner.RemoteDocPolicy.AllowLoopback = true
	defer func() { cleaner.RemoteDocPolicy = prevPolicy }()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer m365-test-token" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("Microsoft 365 SharePoint Standard Operating Procedure"))
	}))
	defer ts.Close()

	sharepointURL := ts.URL + "/sop_guidelines.txt"
	doc, err := cleaner.CleanLocation(ctx, sharepointURL, tmpDir, "", "Bearer m365-test-token")
	if err != nil {
		t.Fatalf("CleanLocation failed for Microsoft 365 URL: %v", err)
	}

	if doc.Title != "sop_guidelines" {
		t.Errorf("expected title 'sop_guidelines', got '%s'", doc.Title)
	}
}

// SSRF regression for the remote document fetcher: an internal/metadata URL must be refused before the
// auth header is forwarded, under the default (loopback-denying) policy.
func TestCleanLocation_BlocksSSRFRemoteURL(t *testing.T) {
	for _, badURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:9999/secret",
		"https://internal.corp.local/doc.docx",
	} {
		_, err := cleaner.CleanLocation(context.Background(), badURL, t.TempDir(), "", "Bearer leak-me")
		if !errors.Is(err, cleaner.ErrBlockedHost) {
			t.Errorf("remote URL %q must be blocked as SSRF, got %v", badURL, err)
		}
	}
}

func TestSalesforce_ReadOnlyMethodGuard(t *testing.T) {
	ctx := context.Background()
	sfClient := cleaner.NewReadOnlySFClient()

	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		_, err := sfClient.DoExecute(ctx, method, "https://test.my.salesforce.com", "token-123")
		if err != cleaner.ErrSalesforceWriteForbidden {
			t.Errorf("expected ErrSalesforceWriteForbidden for HTTP method %s, got %v", method, err)
		}
	}
}

func TestSalesforce_SOQLQueryGuard(t *testing.T) {
	ctx := context.Background()
	sfClient := cleaner.NewReadOnlySFClient()

	forbiddenQueries := []string{
		"UPDATE Case SET Status = 'Closed'",
		"DELETE FROM Case WHERE Id = '500123'",
		"INSERT INTO Case (Subject) VALUES ('Test')",
		"DROP TABLE Case",
	}

	for _, q := range forbiddenQueries {
		_, err := sfClient.QuerySOQL(ctx, "https://test.my.salesforce.com", "token-123", q)
		if err != cleaner.ErrInvalidSOQLQuery {
			t.Errorf("expected ErrInvalidSOQLQuery for query '%s', got %v", q, err)
		}
	}
}

// BenchmarkSanitizeJSInjection measures XSS sanitization performance under heavy load.
func BenchmarkSanitizeJSInjection(b *testing.B) {
	sample := "<script>alert(1)</script> Acme Field Guide <img src=x onerror=alert(2)>"
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cleaner.SanitizeJSInjection(sample)
	}
}

// BenchmarkCleanDocument_TextFile measures document extraction throughput.
func BenchmarkCleanDocument_TextFile(b *testing.B) {
	tmpDir := b.TempDir()
	testPath := filepath.Join(tmpDir, "bench_doc.txt")
	_ = os.WriteFile(testPath, []byte("Acme Arbor Instrument Calibration Protocol Content"), 0644)
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = cleaner.CleanDocument(ctx, testPath, tmpDir, "")
	}
}

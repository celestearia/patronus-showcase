// Salesforce fetch/convert coverage. FetchCase, CleanSalesforceCase and getStringVal were all at 0%
// while live behind /api/v1/admin/cleaner/salesforce — the READ-ONLY guarantee and the SSRF policy
// were asserted in isolation, but nothing exercised the path that actually fetches and converts a case.
package cleaner_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/cleaner"
)

// loopbackPolicy lets the tests point the client at an httptest server.
func loopbackPolicy() cleaner.HostPolicy {
	return cleaner.HostPolicy{AllowedSuffixes: []string{"salesforce.com"}, AllowLoopback: true}
}

// sfServer serves one Case record and records every request it sees.
func sfServer(t *testing.T, record map[string]any) (url string, seen *[]*http.Request) {
	t.Helper()
	var reqs []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Clone(r.Context()))
		_ = json.NewEncoder(w).Encode(record)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &reqs
}

func fullCase() map[string]any {
	return map[string]any{
		"Id": "500XX", "CaseNumber": "01234567", "Subject": "Aspen will not boot",
		"Description": "No display after CMOS reset.", "Status": "Closed", "Priority": "High",
		"Type": "Hardware", "CreatedDate": "2026-01-02T10:00:00Z", "ClosedDate": "2026-01-09T10:00:00Z",
		"Account_Name__c": "Acme Bio", "Contact_Name__c": "R. Patel",
	}
}

func TestCleanSalesforceCaseBuildsAGroundedDocument(t *testing.T) {
	url, reqs := sfServer(t, fullCase())
	out := t.TempDir()

	doc, err := cleaner.CleanSalesforceCase(context.Background(), url, "tok", "500XX", out, "", loopbackPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocType != "salesforce_case" {
		t.Errorf("doc type = %q", doc.DocType)
	}
	// The title is filename-sanitised (it becomes the .md name), so match on the sanitised form.
	if !strings.Contains(doc.Title, "01234567") || !strings.Contains(doc.Title, "Aspen_will_not_boot") {
		t.Errorf("title must carry the case number and subject, got %q", doc.Title)
	}
	for k, want := range map[string]string{
		"case_id": "500XX", "case_number": "01234567", "status": "Closed",
		"priority": "High", "type": "Hardware", "account_name": "Acme Bio", "contact_name": "R. Patel",
	} {
		if doc.Metadata[k] != want {
			t.Errorf("metadata[%q] = %q, want %q", k, doc.Metadata[k], want)
		}
	}
	body := strings.Join(doc.Sections, "\n")
	for _, want := range []string{"No display after CMOS reset.", "**Status:** Closed", "**Closed Date:**"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	// READ-ONLY is the headline guarantee of this client: prove it over the wire.
	for _, r := range *reqs {
		if r.Method != http.MethodGet {
			t.Errorf("a non-GET request reached Salesforce: %s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("auth header = %q", got)
		}
	}
}

func TestCleanSalesforceCaseWritesTheCleanedMarkdown(t *testing.T) {
	url, _ := sfServer(t, fullCase())
	out := t.TempDir()
	doc, err := cleaner.CleanSalesforceCase(context.Background(), url, "tok", "500XX", out, "", loopbackPolicy())
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(out, doc.Title+".md"))
	if err != nil {
		t.Fatalf("cleaned markdown not written: %v", err)
	}
	if !strings.Contains(string(blob), "No display after CMOS reset.") {
		t.Errorf("written file lost the case body:\n%s", blob)
	}
}

// A case record with missing/wrong-typed fields must degrade to empty strings, never panic and never
// invent a value — getStringVal is the only thing standing between a sparse API response and a crash.
func TestCleanSalesforceCaseToleratesSparseAndWrongTypedRecords(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  map[string]any
	}{
		{"empty record", map[string]any{}},
		{"nulls", map[string]any{"Id": nil, "CaseNumber": nil, "Subject": nil}},
		{"numbers where strings are expected", map[string]any{"CaseNumber": 1234, "Status": 7.5}},
		{"nested objects", map[string]any{"Subject": map[string]any{"x": 1}, "Status": []any{"a"}}},
		{"booleans", map[string]any{"Priority": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, _ := sfServer(t, tc.rec)
			doc, err := cleaner.CleanSalesforceCase(context.Background(), url, "tok", "500XX", t.TempDir(), "", loopbackPolicy())
			if err != nil {
				t.Fatalf("a sparse record must not fail the fetch: %v", err)
			}
			if doc.Metadata["case_number"] != "" && tc.name != "empty record" && tc.name != "nulls" {
				t.Errorf("a non-string field must become empty, got %q", doc.Metadata["case_number"])
			}
			// With no case number the title falls back to the raw id — never a dangling em dash.
			if strings.HasSuffix(strings.TrimSpace(doc.Title), "—") {
				t.Errorf("title has a dangling separator: %q", doc.Title)
			}
		})
	}
}

// The SSRF policy must refuse a non-allow-listed instance host BEFORE the bearer token is sent.
func TestCleanSalesforceCaseRefusesANonAllowlistedInstanceHost(t *testing.T) {
	var reached bool
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer srv.Close()

	// NOTE: AllowLoopback is an explicit test seam — it short-circuits the suffix check for loopback
	// (hostpolicy.go). A "wrong suffix" case must therefore leave it false, or it proves nothing.
	for _, policy := range []cleaner.HostPolicy{
		cleaner.DefaultSalesforceHostPolicy(),      // loopback refused outright
		{AllowedSuffixes: []string{"example.com"}}, // wrong suffix, no loopback seam
		{AllowedSuffixes: nil},                     // empty allow-list refuses everything
	} {
		_, err := cleaner.CleanSalesforceCase(context.Background(), srv.URL, "tok", "500XX", t.TempDir(), "", policy)
		if err == nil {
			t.Errorf("policy %+v allowed a blocked host", policy)
		}
	}
	if reached {
		t.Error("the bearer token was sent to a blocked host")
	}
}

func TestCleanSalesforceCasePropagatesAPIErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		handle http.HandlerFunc
	}{
		{"401", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }},
		{"404", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }},
		{"500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }},
		{"malformed json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{oops")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handle)
			defer srv.Close()
			if _, err := cleaner.CleanSalesforceCase(context.Background(), srv.URL, "tok", "500XX", t.TempDir(), "", loopbackPolicy()); err == nil {
				t.Error("an API failure must surface, not return a half-built document")
			}
		})
	}
}

// A caseID must not be able to traverse to another sObject or inject query parameters into the path.
func TestFetchCaseEscapesTheCaseIDInTheRESTPath(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.EscapedPath(), r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(fullCase())
	}))
	defer srv.Close()

	for _, id := range []string{"../Account/001", "500XX?fields=Secret", "500XX#frag", "a b", "500/../../limits"} {
		gotPath, gotQuery = "", ""
		if _, err := cleaner.CleanSalesforceCase(context.Background(), srv.URL, "tok", id, t.TempDir(), "", loopbackPolicy()); err != nil {
			continue // a rejected id is also an acceptable outcome
		}
		if !strings.HasPrefix(gotPath, "/services/data/v60.0/sobjects/Case/") {
			t.Errorf("caseID %q escaped the Case path: %q", id, gotPath)
		}
		if gotQuery != "" {
			t.Errorf("caseID %q injected query params: %q", id, gotQuery)
		}
	}
}

func TestQuerySOQLRejectsNonSelectStatements(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a write-shaped SOQL statement reached the network")
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c := cleaner.NewReadOnlySFClient()
	c.Policy = loopbackPolicy()

	for _, q := range []string{
		"DELETE FROM Case", "UPDATE Case SET Status='x'", "INSERT INTO Case", "",
		"   ", "select Id from Case; DELETE FROM Case",
	} {
		if _, err := c.QuerySOQL(context.Background(), srv.URL, "tok", q); err == nil {
			t.Errorf("QuerySOQL accepted %q", q)
		}
	}
}

func TestDoExecuteRefusesEveryNonGETMethod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("a %s request reached Salesforce", r.Method)
		}
	}))
	defer srv.Close()
	c := cleaner.NewReadOnlySFClient()
	c.Policy = loopbackPolicy()

	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "post", ""} {
		if _, err := c.DoExecute(context.Background(), m, srv.URL, "tok"); err == nil {
			t.Errorf("DoExecute allowed method %q", m)
		}
	}
	// ...and GET still works, so the guard is not vacuous.
	resp, err := c.DoExecute(context.Background(), "GET", srv.URL, "tok")
	if err != nil {
		t.Fatalf("GET must still be allowed: %v", err)
	}
	resp.Body.Close()
}

// Package cleaner provides the production document extraction and multimodal cleaning engine.
//
// BUSINESS PURPOSE: Secure, strictly read-only Salesforce REST & SOQL connector for extracting
// Case records, Chatter/Email conversation threads, knowledge articles, and attachment files into
// clean Markdown and training pairs for Patronus RAG ingestion.
//
// STRICT SECURITY POLICY: READ-ONLY ACCESS ONLY (GET / SELECT). Zero mutating write operations (POST/PATCH/DELETE) allowed.
//
// CRITICALITY LEVEL: HIGH - Core production Salesforce integration engine.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Admin Gateway API (pkg/api/admin_cleaner.go).
//   - Salesforce REST API: https://{instance}.my.salesforce.com/services/data/v60.0/.
//   - Downstream: Clean Markdown for LanceDB vector storage and training datasets.
package cleaner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrSalesforceWriteForbidden = errors.New("salesforce mutating write operations are strictly forbidden by policy (READ-ONLY ACCESS ENFORCED)")
	ErrInvalidSOQLQuery         = errors.New("soql query contains forbidden mutating keywords (ONLY SELECT IS ALLOWED)")
)

// SalesforceCase represents a structured Salesforce Case sObject.
type SalesforceCase struct {
	ID             string            `json:"Id"`
	CaseNumber     string            `json:"CaseNumber,omitempty"`
	Subject        string            `json:"Subject,omitempty"`
	Description    string            `json:"Description,omitempty"`
	Status         string            `json:"Status,omitempty"`
	Priority       string            `json:"Priority,omitempty"`
	Type           string            `json:"Type,omitempty"`
	CreatedDate    string            `json:"CreatedDate,omitempty"`
	ClosedDate     string            `json:"ClosedDate,omitempty"`
	AccountName    string            `json:"Account_Name__c,omitempty"`
	ContactName    string            `json:"Contact_Name__c,omitempty"`
	CustomFields   map[string]string `json:"custom_fields,omitempty"`
	Conversation   []CasePost        `json:"conversation,omitempty"`
	AttachmentKeys []string          `json:"attachment_keys,omitempty"`
}

// CasePost represents a Chatter or Email thread post on a Salesforce Case.
type CasePost struct {
	ID          string `json:"id"`
	Author      string `json:"author"`
	CreatedDate string `json:"created_date"`
	Body        string `json:"body"`
	Type        string `json:"type"` // "Chatter" | "Email"
}

// ReadOnlySFClient wraps an http.Client enforcing strict GET-only HTTP requests to Salesforce.
type ReadOnlySFClient struct {
	HTTPClient *http.Client
	// Policy allow-lists the instance host so a caller-supplied instance_url cannot redirect the
	// bearer token to an internal/attacker host (SSRF). Defaults to Salesforce-owned domains.
	Policy HostPolicy
}

// NewReadOnlySFClient returns a new ReadOnlySFClient instance bound to the default Salesforce host
// allow-list (only *.salesforce.com / *.force.com; no loopback).
func NewReadOnlySFClient() *ReadOnlySFClient {
	return &ReadOnlySFClient{
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
		Policy:     DefaultSalesforceHostPolicy(),
	}
}

// DoExecute executes a GET request to Salesforce REST API with Bearer token authentication. The host
// is validated against the client's SSRF policy BEFORE the token is attached, so a non-Salesforce
// target is refused without ever seeing the credential.
func (c *ReadOnlySFClient) DoExecute(ctx context.Context, method string, rawURL string, accessToken string) (*http.Response, error) {
	// STRICT SECURITY GUARD: Enforce GET HTTP Method Only!
	if strings.ToUpper(method) != http.MethodGet {
		return nil, ErrSalesforceWriteForbidden
	}

	// SSRF guard: refuse non-allow-listed hosts before the bearer token is set.
	if err := c.Policy.Validate(rawURL); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create salesforce request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("salesforce api request failed: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("salesforce api returned HTTP error status %d", resp.StatusCode)
	}

	return resp, nil
}

// maxSOQLLength bounds a single SOQL statement (NASA bounded-input rule).
const maxSOQLLength = 4000

// validateSOQL enforces a single read-only SELECT. It is NOT a substring blocklist (the prior guard
// rejected legitimate queries whose field names contained "UPDATE"/"ALTER", e.g. Update_Status__c,
// and blocked nothing real since SOQL has no DML verbs). Instead it requires a SELECT prefix, forbids
// statement chaining (";"), and bounds length. This function is exported-package internal only — no
// HTTP route accepts a raw SOQL string from a caller (see admin_cleaner.go).
func validateSOQL(query string) error {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len(trimmed) > maxSOQLLength {
		return ErrInvalidSOQLQuery
	}
	if !strings.HasPrefix(strings.ToUpper(trimmed), "SELECT ") {
		return ErrInvalidSOQLQuery
	}
	if strings.Contains(trimmed, ";") {
		return ErrInvalidSOQLQuery
	}
	return nil
}

// QuerySOQL executes a read-only SOQL SELECT query against Salesforce. Internal use only; the query
// is validated by validateSOQL and the host by the client's SSRF Policy (via DoExecute).
func (c *ReadOnlySFClient) QuerySOQL(ctx context.Context, instanceURL string, accessToken string, query string) (map[string]any, error) {
	if err := validateSOQL(query); err != nil {
		return nil, err
	}

	endpoint := fmt.Sprintf("%s/services/data/v60.0/query?q=%s", strings.TrimSuffix(instanceURL, "/"), url.QueryEscape(query))
	resp, err := c.DoExecute(ctx, http.MethodGet, endpoint, accessToken)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode SOQL query response: %w", err)
	}

	return result, nil
}

// FetchCase retrieves a single Case record by ID via Salesforce REST API. The caseID is path-escaped
// so it cannot traverse to other sObjects or inject query parameters into the REST path.
func (c *ReadOnlySFClient) FetchCase(ctx context.Context, instanceURL string, accessToken string, caseID string) (*SalesforceCase, error) {
	endpoint := fmt.Sprintf("%s/services/data/v60.0/sobjects/Case/%s", strings.TrimSuffix(instanceURL, "/"), url.PathEscape(caseID))
	resp, err := c.DoExecute(ctx, http.MethodGet, endpoint, accessToken)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var raw map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("failed to decode salesforce case record: %w", err)
	}

	sfCase := &SalesforceCase{
		ID:           getStringVal(raw, "Id"),
		CaseNumber:   getStringVal(raw, "CaseNumber"),
		Subject:      getStringVal(raw, "Subject"),
		Description:  getStringVal(raw, "Description"),
		Status:       getStringVal(raw, "Status"),
		Priority:     getStringVal(raw, "Priority"),
		Type:         getStringVal(raw, "Type"),
		CreatedDate:  getStringVal(raw, "CreatedDate"),
		ClosedDate:   getStringVal(raw, "ClosedDate"),
		AccountName:  getStringVal(raw, "Account_Name__c"),
		ContactName:  getStringVal(raw, "Contact_Name__c"),
		CustomFields: make(map[string]string),
	}

	return sfCase, nil
}

// CleanSalesforceCase fetches a Salesforce Case record and converts it to a structured Document for
// RAG. The policy constrains which instance host the bearer token may be sent to (SSRF guard).
func CleanSalesforceCase(ctx context.Context, instanceURL string, accessToken string, caseID string, outputDir string, ollamaURL string, policy HostPolicy) (*Document, error) {
	client := NewReadOnlySFClient()
	client.Policy = policy
	sfCase, err := client.FetchCase(ctx, instanceURL, accessToken, caseID)
	if err != nil {
		return nil, err
	}

	title := fmt.Sprintf("Salesforce Case %s — %s", sfCase.CaseNumber, sfCase.Subject)
	if sfCase.CaseNumber == "" {
		title = fmt.Sprintf("Salesforce Case %s", caseID)
	}

	doc := &Document{
		Title:      SanitizeFilename(title),
		DocType:    "salesforce_case",
		SourcePath: fmt.Sprintf("%s/lightning/r/Case/%s/view", strings.TrimSuffix(instanceURL, "/"), caseID),
		Metadata: map[string]string{
			"service_provider": "Salesforce Service Cloud (Read-Only)",
			"case_id":          sfCase.ID,
			"case_number":      sfCase.CaseNumber,
			"status":           sfCase.Status,
			"priority":         sfCase.Priority,
			"type":             sfCase.Type,
			"account_name":     sfCase.AccountName,
			"contact_name":     sfCase.ContactName,
		},
		ProcessedTime: time.Now().Format(time.RFC3339),
	}

	var body strings.Builder
	body.WriteString(fmt.Sprintf("### Case Problem Description\n\n%s\n\n", sfCase.Description))
	body.WriteString(fmt.Sprintf("- **Status:** %s\n", sfCase.Status))
	body.WriteString(fmt.Sprintf("- **Priority:** %s\n", sfCase.Priority))
	body.WriteString(fmt.Sprintf("- **Created Date:** %s\n", sfCase.CreatedDate))
	if sfCase.ClosedDate != "" {
		body.WriteString(fmt.Sprintf("- **Closed Date:** %s\n", sfCase.ClosedDate))
	}

	doc.Sections = append(doc.Sections, body.String())

	// Save cleaned Markdown. Log write failures instead of swallowing them (conventions: zero swallowed
	// errors); the document is still returned to the caller regardless.
	mdContent := doc.ToMarkdown()
	savedPath := filepath.Join(outputDir, doc.Title+".md")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		log.Printf("cleaner: salesforce case mkdir %q failed: %v", outputDir, err)
	} else if err := os.WriteFile(savedPath, []byte(mdContent), 0644); err != nil {
		log.Printf("cleaner: salesforce case write %q failed: %v", savedPath, err)
	}

	return doc, nil
}

func getStringVal(m map[string]any, key string) string {
	if val, ok := m[key]; ok && val != nil {
		if s, ok := val.(string); ok {
			return s
		}
	}
	return ""
}

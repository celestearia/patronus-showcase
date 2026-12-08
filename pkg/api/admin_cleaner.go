// Package api provides HTTP handlers for the Patronus API Gateway.
//
// BUSINESS PURPOSE: Expose secure, robust, and performant Admin Workspace HTTP API endpoints
// for document cleaning operating on local folders, mounted file servers (NFS/SMB),
// Microsoft 365 / SharePoint cloud documents, and Salesforce Service Cloud (STRICTLY READ-ONLY ACCESS).
//
// SECURITY & ANTI-INSPECTION HARDENING:
//   - Content-Security-Policy (CSP) and Anti-Frame Headers enforced on all Admin HTTP responses.
//   - Token Redaction: Credentials, access tokens, and bearer headers are redacted before returning JSON or audit logs.
//   - JS Injection (XSS) Guard: All strings sanitized via html.EscapeString to prevent DOM script injection.
//
// CRITICALITY LEVEL: HIGH - Admin Gateway API endpoint handlers.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Admin Workspace Frontend UI.
//   - Cleaner Package: pkg/cleaner/cleaner.go and pkg/cleaner/salesforce.go.
//   - Audit Package: pkg/audit for logging admin actions.
//   - Downstream: Cleaned Markdown, JSON, and Training Datasets for LanceDB ingestion.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"patronus/pkg/audit"
	"patronus/pkg/cleaner"
	"patronus/pkg/httpx"
	"patronus/pkg/obs"
)

// adminAudit records an admin event attributed to the elevated session and request id set by the
// RequirePermission middleware (authz.PermCleanerRun).
//
// `subject` names the artefact acted on — a case id, a document filename — and is HASHED by the sink. It
// used to be a free-form `detail` that callers filled with cleaner.SanitizeFilename(caseID), which guards
// against path traversal and not at all against disclosure: an 8-digit case number survives it unchanged.
// The audit trail was writing customer identifiers while its own comment claimed to be PII-free.
func adminAudit(r *http.Request, action, outcome, subject string) {
	audit.Record(audit.Event{
		Action:    action,
		Actor:     auditActor(r),
		Outcome:   outcome,
		RequestID: httpx.RequestID(r),
		Subject:   subject,
	})
}

// RootStatus is one allowed root as the operator plane renders it.
//
// BUSINESS PURPOSE: the File servers panel listed these paths with a green pip each, unconditionally. Three
// of the six shipped roots do not exist on a normal install (mnt, volumes, /mnt — they are there for
// deployments that mount a file server), so the panel asserted six healthy sources where there were three.
// A green pip that cannot go any other colour is decoration, not status.
//
// Resolved is included because every relative root ("data", "Mika/Documents") resolves against the gateway's
// working directory, and "missing" is not actionable until you can see which path was actually checked.
//
// WHAT IT DOES NOT CLAIM: whether a mount is MOUNTED. An unmounted mount point and a genuinely empty
// directory are indistinguishable without OS-specific mount-table parsing, so an empty readable directory is
// reported as having no entries — never as "not mounted", which would be a guess wearing a status's clothes.
type RootStatus struct {
	Path     string `json:"path"`     // as configured
	Resolved string `json:"resolved"` // absolute, as checked
	Readable bool   `json:"readable"`
	Entries  int    `json:"entries"` // -1 when unknown (unreadable or absent); 0 is a measured empty
	Reason   string `json:"reason"`  // missing | not_a_directory | unreadable | empty | readable
	Detail   string `json:"detail"`
}

// probeRoots stats every allowed root so the panel reports what is actually there. A handful of stats per
// request, which is why it is done per request rather than cached into staleness.
func probeRoots(roots []string) []RootStatus {
	out := make([]RootStatus, 0, len(roots))
	for _, root := range roots {
		out = append(out, probeRoot(root))
	}
	return out
}

func probeRoot(root string) RootStatus {
	status := RootStatus{Path: root, Entries: -1}
	resolved, err := filepath.Abs(root)
	if err != nil {
		status.Reason, status.Detail = "missing", fmt.Sprintf("cannot resolve %q: %v", root, err)
		return status
	}
	status.Resolved = resolved
	info, err := os.Stat(resolved)
	switch {
	case errors.Is(err, os.ErrNotExist):
		status.Reason = "missing"
		status.Detail = "nothing at this path — expected when no file server is mounted here"
		return status
	case err != nil:
		status.Reason, status.Detail = "unreadable", fmt.Sprintf("cannot stat: %v", err)
		return status
	case !info.IsDir():
		status.Reason = "not_a_directory"
		status.Detail = fmt.Sprintf("exists but is not a directory (mode %s)", info.Mode())
		return status
	}
	handle, err := os.Open(resolved)
	if err != nil {
		status.Reason, status.Detail = "unreadable", fmt.Sprintf("cannot be listed: %v", err)
		return status
	}
	defer handle.Close()
	// One entry is enough to prove it can be listed; reading the whole directory of a mounted file server
	// would make this endpoint as slow as the slowest mount.
	names, err := handle.Readdirnames(1)
	if err != nil && !errors.Is(err, io.EOF) {
		status.Reason, status.Detail = "unreadable", fmt.Sprintf("cannot be listed: %v", err)
		return status
	}
	status.Readable = true
	status.Entries = len(names)
	if len(names) == 0 {
		status.Reason = "empty"
		status.Detail = "readable, but no entries — a mount point with nothing mounted looks like this too"
		return status
	}
	status.Reason, status.Detail = "readable", "readable, has entries"
	return status
}

// AllowedPathRoots defines the whitelisted local directories and mounted file server paths.
var AllowedPathRoots = []string{
	"Mika/Documents",
	"data",
	"mnt",
	"volumes",
	"/Volumes",
	"/mnt",
}

// AllowedExtensions defines the safe document file extensions allowed for parsing.
var AllowedExtensions = map[string]bool{
	".pdf":  true,
	".docx": true,
	".xlsx": true,
	".xls":  true,
	".pptx": true,
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".txt":  true,
	".json": true,
	".md":   true,
}

// ParseDocumentRequest represents the HTTP request payload for single file processing from local disk, file server, or Microsoft 365 location.
type ParseDocumentRequest struct {
	Location   string `json:"location"`  // Local file path, file server path, or M365/SharePoint HTTP URL
	FilePath   string `json:"file_path"` // Alias for location for backwards compatibility
	OutputDir  string `json:"output_dir,omitempty"`
	AuthHeader string `json:"auth_header,omitempty"` // Optional Authorization Bearer token for M365/SharePoint Graph API
}

// ParseDocumentResponse represents the HTTP response payload for single document parsing.
type ParseDocumentResponse struct {
	OK            bool           `json:"ok"`
	Error         string         `json:"error,omitempty"`
	Document      map[string]any `json:"document,omitempty"`
	Markdown      string         `json:"markdown,omitempty"`
	SavedMarkdown string         `json:"saved_markdown,omitempty"`
}

// SalesforceCleanRequest represents the HTTP request payload for read-only Salesforce extraction.
//
// Raw SOQL is intentionally NOT accepted here: exposing an arbitrary client-supplied SOQL string over
// HTTP is the banned raw-query anti-pattern (it permits reading anything the token can see). Only a
// parameterized, path-escaped Case lookup by ID is offered; a future list view must add a structured,
// allow-listed query endpoint rather than a free-form SOQL passthrough.
type SalesforceCleanRequest struct {
	InstanceURL string `json:"instance_url"`
	AccessToken string `json:"access_token"`
	CaseID      string `json:"case_id,omitempty"`
	OutputDir   string `json:"output_dir,omitempty"`
}

// SalesforceCleanResponse represents the HTTP response payload for read-only Salesforce extraction.
type SalesforceCleanResponse struct {
	OK         bool           `json:"ok"`
	Error      string         `json:"error,omitempty"`
	Document   map[string]any `json:"document,omitempty"`
	Markdown   string         `json:"markdown,omitempty"`
	AccessMode string         `json:"access_mode"`
	TokenState string         `json:"token_state"`
}

// BatchCleanRequest represents the HTTP request payload for batch directory processing.
type BatchCleanRequest struct {
	Directory string `json:"directory"`
	OutputDir string `json:"output_dir,omitempty"`
}

// BatchCleanResponse represents the HTTP response payload for batch processing.
type BatchCleanResponse struct {
	OK           bool     `json:"ok"`
	Error        string   `json:"error,omitempty"`
	TotalFiles   int      `json:"total_files"`
	SuccessCount int      `json:"success_count"`
	OutputDir    string   `json:"output_dir"`
	CleanedFiles []string `json:"cleaned_files,omitempty"`
}

// StatusResponse is the cleaner's status.
//
// MEASURED FIELDS AND COMPILE-TIME FACTS ARE SEPARATED ON PURPOSE. This response used to report
// Status: "READY" as a string literal that checked nothing, alongside a hardcoded model name and three
// shouty constants — and the Admin UI rendered a green pip off them. A surface that reports health it
// never measured is worse than one that reports nothing: it answers the question wrongly and confidently.
// Everything above Capabilities is now probed per request; everything inside it is a property of the
// BUILD, labelled as such so no UI can render it as live state.
type StatusResponse struct {
	OK     bool   `json:"ok"`
	Status string `json:"status"` // READY | DEGRADED — measured, not asserted
	// Reason names what is degraded; empty when READY.
	Reason          string       `json:"reason,omitempty"`
	OllamaURL       string       `json:"ollama_url"`
	OllamaReachable bool         `json:"ollama_reachable"`
	OllamaModel     string       `json:"ollama_model"` // from cleaner.VisionModel, not a second copy
	OutputDir       string       `json:"output_dir"`
	OutputWritable  bool         `json:"output_writable"`
	AllowedRoots    []RootStatus `json:"allowed_roots"`
	MaxWorkers      int          `json:"max_workers"`
	// AllowedExtensions are the document types the cleaner reads, reported so the upload picker can filter on
	// exactly what the gateway will accept. The web surface had the list hardcoded in its accept attribute,
	// which is a second copy of AllowedExtensions and would drift the moment one of them gained a type.
	AllowedExtensions []string     `json:"allowed_extensions"`
	Capabilities      Capabilities `json:"capabilities"`
}

// Capabilities are properties of this BUILD, true whatever the runtime is doing. They are not health and
// must not be rendered as health.
type Capabilities struct {
	Processing     string `json:"processing"`
	SalesforceMode string `json:"salesforce_mode"`
	SecurityGuard  string `json:"security_guard"`
}

// AdminCleanerHandler provides HTTP endpoint handlers for admin document cleaning.
type AdminCleanerHandler struct {
	OutputDir string
	OllamaURL string
	Workers   int
	// SFPolicy constrains which Salesforce instance host the access token may be sent to (SSRF guard).
	// Defaults to Salesforce-owned domains; tests may permit loopback to reach a local mock.
	SFPolicy cleaner.HostPolicy
	// SourceRoots supplies the directories this gateway may read documents from, consulted per call so an
	// operator's change takes effect without a restart. Nil falls back to the compiled-in defaults.
	SourceRoots func() []string
	// RemotePolicy allow-lists the hosts this gateway may fetch documents from. Per handler, never a package
	// global: an operator widening it for one gateway must not widen it for every gateway in the process.
	RemotePolicy func() cleaner.HostPolicy
	// RemoteCredential resolves the auth header for a remote location, from the environment variable the
	// operator named. It returns the HEADER VALUE and whether one was found — the secret is read at the
	// moment of use and never stored, logged, or returned to the surface.
	RemoteCredential func(location string) (string, bool)
}

// remotePolicy is the outbound allow-list for this gateway, defaulting to Microsoft 365 / SharePoint.
func (h *AdminCleanerHandler) remotePolicy() cleaner.HostPolicy {
	if h == nil || h.RemotePolicy == nil {
		return cleaner.DefaultRemoteDocPolicy()
	}
	return h.RemotePolicy()
}

// remoteCredential returns the auth header to use for a location.
//
// A HEADER SUPPLIED ON THE REQUEST WINS, because that is the per-request pattern the Salesforce cleaner
// already uses and it keeps a one-off fetch possible without configuring anything. Otherwise the configured
// environment variable for that location is read, which is what makes an unattended clean work without a
// token ever being stored.
func (h *AdminCleanerHandler) remoteCredential(location, supplied string) string {
	if strings.TrimSpace(supplied) != "" {
		return supplied
	}
	if h == nil || h.RemoteCredential == nil {
		return ""
	}
	if value, ok := h.RemoteCredential(location); ok {
		return value
	}
	return ""
}

// NewAdminCleanerHandler initializes a new AdminCleanerHandler instance.
func NewAdminCleanerHandler(outputDir string, ollamaURL string) *AdminCleanerHandler {
	if outputDir == "" {
		outputDir = "data/cleaned"
	}
	if ollamaURL == "" {
		ollamaURL = "http://localhost:11434"
	}
	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > 8 {
		workers = 8
	}
	return &AdminCleanerHandler{
		OutputDir: outputDir,
		OllamaURL: ollamaURL,
		Workers:   workers,
		SFPolicy:  cleaner.DefaultSalesforceHostPolicy(),
	}
}

// ollamaReachable asks Ollama for its version with a short budget. Short because this runs on an admin
// page load: a hung Ollama must produce a verdict, not a hung page.
func (h *AdminCleanerHandler) ollamaReachable(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet,
		strings.TrimRight(h.OllamaURL, "/")+"/api/version", nil)
	if err != nil {
		return false
	}
	response, err := (&http.Client{Timeout: 2 * time.Second}).Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode >= 200 && response.StatusCode <= 299
}

// outputDirWritable proves the directory can be written to by writing, because a stat says only that
// something is there — not that this process may add to it.
func outputDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	probe, err := os.CreateTemp(dir, ".writable-probe-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

// setSecureHeaders enforces anti-injection and context isolation security headers on all Admin HTTP responses.
func setSecureHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-XSS-Protection", "1; mode=block")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
}

// HandleStatus handles GET /api/v1/admin/cleaner/status calls.
func (h *AdminCleanerHandler) HandleStatus(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.cleaner.status")
	setSecureHeaders(w)

	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	reachable := h.ollamaReachable(r.Context())
	writable := outputDirWritable(h.OutputDir)
	status, reason := "READY", ""
	switch {
	case !reachable && !writable:
		status, reason = "DEGRADED", "Ollama is unreachable and the output directory is not writable"
	case !reachable:
		status, reason = "DEGRADED", "Ollama is unreachable, so image analysis will fail"
	case !writable:
		status, reason = "DEGRADED", "the output directory is not writable, so cleaned documents cannot be saved"
	}

	json.NewEncoder(w).Encode(StatusResponse{
		OK:                true,
		Status:            status,
		Reason:            reason,
		OllamaURL:         h.OllamaURL,
		OllamaReachable:   reachable,
		OllamaModel:       cleaner.VisionModel,
		OutputDir:         h.OutputDir,
		OutputWritable:    writable,
		AllowedRoots:      probeRoots(h.sourceRoots()),
		MaxWorkers:        h.Workers,
		AllowedExtensions: allowedExtensionList(),
		Capabilities: Capabilities{
			Processing:     "LOCAL_FILE_SERVER_AND_MICROSOFT_365",
			SalesforceMode: "STRICTLY_READ_ONLY_NO_WRITES",
			SecurityGuard:  "ANTI_JS_INJECTION_AND_CSP_ENFORCED",
		},
	})
}

// HandleSalesforce handles POST /api/v1/admin/cleaner/salesforce calls enforcing strict read-only access and anti-inspection token protection.
func (h *AdminCleanerHandler) HandleSalesforce(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.cleaner.salesforce")
	setSecureHeaders(w)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req SalesforceCleanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(SalesforceCleanResponse{OK: false, Error: "Invalid JSON request body", AccessMode: "READ_ONLY", TokenState: "REDACTED"})
		return
	}

	if strings.TrimSpace(req.InstanceURL) == "" || strings.TrimSpace(req.AccessToken) == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(SalesforceCleanResponse{OK: false, Error: "Missing required 'instance_url' or 'access_token'", AccessMode: "READ_ONLY", TokenState: "REDACTED"})
		return
	}

	targetOut := req.OutputDir
	if targetOut == "" {
		targetOut = h.OutputDir
	}

	// Read-only Case record extraction. Host is SSRF-validated inside the cleaner before the token is
	// sent; the caseID is path-escaped so it cannot traverse to other sObjects.
	if strings.TrimSpace(req.CaseID) != "" {
		doc, err := cleaner.CleanSalesforceCase(r.Context(), req.InstanceURL, req.AccessToken, req.CaseID, targetOut, h.OllamaURL, h.SFPolicy)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, cleaner.ErrBlockedHost) {
				status = http.StatusForbidden
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(SalesforceCleanResponse{OK: false, Error: cleaner.SanitizeJSInjection(err.Error()), AccessMode: "READ_ONLY", TokenState: "REDACTED"})
			return
		}

		adminAudit(r, "admin.cleaner.salesforce.case_read", "ok", req.CaseID)

		json.NewEncoder(w).Encode(SalesforceCleanResponse{
			OK:         true,
			Document:   doc.ToDict(),
			Markdown:   doc.ToMarkdown(),
			AccessMode: "STRICTLY_READ_ONLY_NO_WRITES",
			TokenState: "REDACTED_AND_INSPECT_PROTECTED",
		})
		return
	}

	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(SalesforceCleanResponse{OK: false, Error: "Must specify 'case_id' (raw SOQL is not accepted)", AccessMode: "READ_ONLY", TokenState: "REDACTED"})
}

// HandleParse handles POST /api/v1/admin/cleaner/parse calls for local files, file server paths, or M365/SharePoint URLs.
func (h *AdminCleanerHandler) HandleParse(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.cleaner.parse")
	setSecureHeaders(w)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req ParseDocumentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(ParseDocumentResponse{OK: false, Error: "Invalid JSON request body"})
		return
	}

	targetLoc := strings.TrimSpace(req.Location)
	if targetLoc == "" {
		targetLoc = strings.TrimSpace(req.FilePath)
	}
	if targetLoc == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(ParseDocumentResponse{OK: false, Error: "Missing 'location' or 'file_path' in request body"})
		return
	}

	// Security Sandbox Check for local / file server paths
	isRemote := strings.HasPrefix(targetLoc, "http://") || strings.HasPrefix(targetLoc, "https://")
	if !isRemote {
		cleanPath := filepath.Clean(targetLoc)
		if !pathInRoots(cleanPath, h.sourceRoots()) {
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(ParseDocumentResponse{OK: false, Error: cleaner.ErrInvalidDirectory.Error()})
			return
		}
		ext := strings.ToLower(filepath.Ext(cleanPath))
		if !AllowedExtensions[ext] {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			json.NewEncoder(w).Encode(ParseDocumentResponse{
				OK:    false,
				Error: fmt.Sprintf("Unsupported file extension '%s'. Allowed types: pdf, docx, xlsx, pptx, png, jpg, txt", ext),
			})
			return
		}
	}

	targetOut := req.OutputDir
	if targetOut == "" {
		targetOut = h.OutputDir
	}

	doc, err := cleaner.CleanLocationWithPolicy(r.Context(), targetLoc, targetOut, h.OllamaURL,
		h.remoteCredential(targetLoc, req.AuthHeader), h.remotePolicy())
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(ParseDocumentResponse{OK: false, Error: cleaner.SanitizeJSInjection(err.Error())})
		return
	}

	// Audit Log Event (PII-free)
	adminAudit(r, "admin.cleaner.parse", "ok", doc.SourcePath)

	mdContent := doc.ToMarkdown()
	baseName := cleaner.SanitizeFilename(doc.Title)
	savedPath := filepath.Join(targetOut, baseName+".md")

	// Surface write failures instead of swallowing them: only report saved_markdown for a file we
	// actually wrote (the old code returned a path even when the write failed).
	savedMarkdown := ""
	if err := os.MkdirAll(targetOut, 0755); err != nil {
		obs.Warn(r.Context(), "admin.cleaner.mkdir_failed", obs.Path(targetOut), obs.Err(err))
	} else if err := os.WriteFile(savedPath, []byte(mdContent), 0644); err != nil {
		obs.Warn(r.Context(), "admin.cleaner.write_failed", obs.Path(savedPath), obs.Err(err))
	} else {
		savedMarkdown = savedPath
	}

	json.NewEncoder(w).Encode(ParseDocumentResponse{
		OK:            true,
		Document:      doc.ToDict(),
		Markdown:      mdContent,
		SavedMarkdown: savedMarkdown,
	})
}

// HandleBatch handles POST /api/v1/admin/cleaner/batch directory processing calls for local or mounted folders.
func (h *AdminCleanerHandler) HandleBatch(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.cleaner.batch")
	setSecureHeaders(w)

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req BatchCleanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Directory) == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(BatchCleanResponse{OK: false, Error: "Missing or invalid 'directory' in JSON body"})
		return
	}

	// Security Sandbox Check
	cleanDir := filepath.Clean(req.Directory)
	if !pathInRoots(cleanDir, h.sourceRoots()) {
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(BatchCleanResponse{OK: false, Error: cleaner.ErrInvalidDirectory.Error()})
		return
	}

	var files []string
	if walkErr := filepath.Walk(cleanDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// Don't silently drop unreadable entries: log and skip this one, keep walking.
			obs.Warn(r.Context(), "admin.cleaner.walk_failed", obs.Path(path), obs.Err(err))
			return nil
		}
		if !info.IsDir() && !strings.HasPrefix(info.Name(), ".") {
			ext := strings.ToLower(filepath.Ext(path))
			if AllowedExtensions[ext] {
				files = append(files, path)
			}
		}
		return nil
	}); walkErr != nil {
		obs.Warn(r.Context(), "admin.cleaner.walk_failed", obs.Path(cleanDir), obs.Err(walkErr))
	}

	targetOut := req.OutputDir
	if targetOut == "" {
		targetOut = h.OutputDir
	}

	// High-Performance Bounded Concurrency Worker Pool
	semaphore := make(chan struct{}, h.Workers)
	var wg sync.WaitGroup
	var mu sync.Mutex

	successCount := 0
	var cleanedFiles []string

	for _, path := range files {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(p string) {
			defer wg.Done()
			defer func() { <-semaphore }()

			doc, err := cleaner.CleanDocument(r.Context(), p, targetOut, h.OllamaURL)
			if err == nil {
				mu.Lock()
				successCount++
				cleanedFiles = append(cleanedFiles, doc.Title)
				mu.Unlock()
			}
		}(path)
	}

	wg.Wait()

	adminAudit(r, "admin.cleaner.batch", "ok", cleanDir)

	json.NewEncoder(w).Encode(BatchCleanResponse{
		OK:           true,
		TotalFiles:   len(files),
		SuccessCount: successCount,
		OutputDir:    targetOut,
		CleanedFiles: cleanedFiles,
	})
}

// recoverPanic recovers from unexpected runtime panics and returns structured JSON error responses.
func recoverPanic(w http.ResponseWriter, action string) {
	if r := recover(); r != nil {
		log.Printf("ERROR panic recovered in %s: %v", action, r)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("Internal server error during %s", action),
		})
	}
}

// sourceRoots returns the roots this handler may read from: the operator's configured sources when there
// are any, and the compiled-in defaults when there are none.
//
// A FUNCTION FIELD, NOT A PACKAGE VARIABLE. The first version of this assigned a package-level var from the
// server's constructor, which the race detector caught immediately: every handler construction wrote the
// same global, so two gateways built concurrently — which is just "the test suite" — raced on it. State
// that varies per gateway belongs to the gateway.
//
// It is a function rather than a slice because the answer changes while the gateway runs: a root added from
// the admin surface must be visible to the very next clean, not after a restart.
//
// CONFIGURED ROOTS REPLACE THE DEFAULTS RATHER THAN EXTENDING THEM. Merging would leave six shipped paths
// open for an operator who believed they had narrowed the sandbox, with no way to tell.
func (h *AdminCleanerHandler) sourceRoots() []string {
	if h == nil || h.SourceRoots == nil {
		return AllowedPathRoots
	}
	roots := h.SourceRoots()
	if len(roots) == 0 {
		return AllowedPathRoots
	}
	return roots
}

func pathInRoots(target string, roots []string) bool {
	cleanTarget := filepath.Clean(target)
	if strings.Contains(cleanTarget, "..") {
		return false
	}
	for _, root := range roots {
		cleanRoot := filepath.Clean(root)
		if cleanTarget == cleanRoot || strings.HasPrefix(cleanTarget, cleanRoot+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

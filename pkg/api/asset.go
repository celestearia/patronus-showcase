// Asset proxy: streams a figure image from the RAG worker to the browser.
//
// BUSINESS PURPOSE: figure-grounded answers render retrieved images inline (Docs/design/architecture/
// figure-grounded-answers.md). The browser must never reach the worker directly, so the gateway proxies
// GET /api/asset?name=<file> to the worker's asset endpoint and streams the bytes back.
// CRITICALITY: MED. INTERCONNECTIONS: cfg.WorkerEndpoint + WorkerAuthToken; worker's /api/asset.
package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"patronus/pkg/llm"
)

// assetImageTypes is the raster allowlist — the only extensions the proxy will fetch. Defense in depth
// (the worker validates too); a request for anything else is a 404, never proxied.
var assetImageTypes = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

// assetContentTypes maps the allowlisted extensions to their MIME type for on-disk serving (http.ServeContent
// would otherwise sniff, which can misfire on some raster headers).
var assetContentTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
}

// documentContentTypes maps the servable source-document extensions to their MIME type for on-disk serving on
// the Go-native path. The ORIGINAL is preferred (pdf/doc/docx/rtf, recorded in the .json sidecar's source_path);
// the cleaned markdown is the fallback. The per-doc JSON sidecars themselves are deliberately excluded — never
// served as a "document", so a crafted ref can't coax the endpoint into leaking the internal chunk structure.
var documentContentTypes = map[string]string{
	".md":   "text/markdown; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
	".pdf":  "application/pdf",
	".csv":  "text/csv; charset=utf-8",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".rtf":  "application/rtf",
}

const maxAssetBytes = 32 << 20      // 32 MiB: a figure image, never a stream — bound the copy
const maxDocumentBytes = 64 << 20   // 64 MiB: a source document (PDF/office) — bound the copy
const maxCorpusBytes = 1 << 20      // 1 MiB: a small JSON counts payload
const maxReingestBytes = 1 << 16    // 64 KiB: a small JSON trigger/status payload
const maxReingestLogBytes = 1 << 20 // 1 MiB: the streamed progress-log batch (bounded line buffer)

// CorpusStats proxies the worker's /api/corpus (document/chunk/figure/case counts + describe progress) for
// the admin Document-Cleaner panel. GET only, read-only JSON; admin permission is enforced at the route.
func CorpusStats(workerEndpoint, authToken string) http.HandlerFunc {
	client := &http.Client{Timeout: 15 * time.Second}
	upstream := strings.TrimRight(workerEndpoint, "/") + "/api/corpus"
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		proxied, err := http.NewRequestWithContext(request.Context(), http.MethodGet, upstream, nil)
		if err != nil {
			http.Error(response, "corpus unavailable", http.StatusBadGateway)
			return
		}
		if authToken != "" {
			proxied.Header.Set(llm.WorkerAuthHeader, authToken)
		}
		upstreamResponse, err := client.Do(proxied)
		if err != nil {
			http.Error(response, "corpus unavailable", http.StatusBadGateway)
			return
		}
		defer upstreamResponse.Body.Close()
		if upstreamResponse.StatusCode != http.StatusOK {
			http.Error(response, "corpus unavailable", http.StatusBadGateway)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(response, io.LimitReader(upstreamResponse.Body, maxCorpusBytes))
	}
}

// Reingest proxies POST /api/v1/admin/cleaner/reingest to the worker, triggering a corpus re-ingest so
// newly-described figures (and any re-cleaned documents) surface. The worker runs it as an isolated,
// single-slot job: the upstream status is forwarded verbatim — 202 means a job started, 409 means one is
// already running. Mutating: admin-gated at the route, and every trigger is audited (PII-free). POST only.
func Reingest(workerEndpoint, authToken string) http.HandlerFunc {
	client := &http.Client{Timeout: 15 * time.Second}
	upstream := strings.TrimRight(workerEndpoint, "/") + "/api/reingest"
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		proxied, err := http.NewRequestWithContext(request.Context(), http.MethodPost, upstream, nil)
		if err != nil {
			adminAudit(request, "admin.cleaner.reingest", "error", "")
			http.Error(response, "reingest unavailable", http.StatusBadGateway)
			return
		}
		if authToken != "" {
			proxied.Header.Set(llm.WorkerAuthHeader, authToken)
		}
		upstreamResponse, err := client.Do(proxied)
		if err != nil {
			adminAudit(request, "admin.cleaner.reingest", "error", "")
			http.Error(response, "reingest unavailable", http.StatusBadGateway)
			return
		}
		defer upstreamResponse.Body.Close()
		outcome := "rejected" // a 409 (already running) is a legitimate, audited rejection
		if upstreamResponse.StatusCode == http.StatusAccepted {
			outcome = "ok"
		}
		adminAudit(request, "admin.cleaner.reingest", outcome, "")
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(upstreamResponse.StatusCode)
		_, _ = io.Copy(response, io.LimitReader(upstreamResponse.Body, maxReingestBytes))
	}
}

// ReingestStatus proxies GET /api/v1/admin/cleaner/reingest/status to the worker — the live state of the
// current/last re-ingest job (state + docs/chunks/skipped counts, never the corpus text or DB path).
// Read-only; admin permission is enforced at the route. GET only.
func ReingestStatus(workerEndpoint, authToken string) http.HandlerFunc {
	client := &http.Client{Timeout: 15 * time.Second}
	upstream := strings.TrimRight(workerEndpoint, "/") + "/api/reingest/status"
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		proxied, err := http.NewRequestWithContext(request.Context(), http.MethodGet, upstream, nil)
		if err != nil {
			http.Error(response, "reingest status unavailable", http.StatusBadGateway)
			return
		}
		if authToken != "" {
			proxied.Header.Set(llm.WorkerAuthHeader, authToken)
		}
		upstreamResponse, err := client.Do(proxied)
		if err != nil {
			http.Error(response, "reingest status unavailable", http.StatusBadGateway)
			return
		}
		defer upstreamResponse.Body.Close()
		if upstreamResponse.StatusCode != http.StatusOK {
			http.Error(response, "reingest status unavailable", http.StatusBadGateway)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(response, io.LimitReader(upstreamResponse.Body, maxReingestBytes))
	}
}

// ReingestLogs proxies GET /api/v1/admin/cleaner/reingest/logs?after=<n> to the worker — the streamed
// progress lines of the current/last re-ingest, so the operator can monitor the job live in the console.
// The `after` cursor is validated as a non-negative integer before it's forwarded. Read-only; admin
// permission enforced at the route. GET only.
func ReingestLogs(workerEndpoint, authToken string) http.HandlerFunc {
	client := &http.Client{Timeout: 15 * time.Second}
	base := strings.TrimRight(workerEndpoint, "/")
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		upstream := base + "/api/reingest/logs"
		if after := request.URL.Query().Get("after"); after != "" {
			if _, err := strconv.Atoi(after); err != nil { // only a plain cursor may be forwarded
				http.Error(response, "bad request", http.StatusBadRequest)
				return
			}
			upstream += "?after=" + url.QueryEscape(after)
		}
		proxied, err := http.NewRequestWithContext(request.Context(), http.MethodGet, upstream, nil)
		if err != nil {
			http.Error(response, "reingest logs unavailable", http.StatusBadGateway)
			return
		}
		if authToken != "" {
			proxied.Header.Set(llm.WorkerAuthHeader, authToken)
		}
		upstreamResponse, err := client.Do(proxied)
		if err != nil {
			http.Error(response, "reingest logs unavailable", http.StatusBadGateway)
			return
		}
		defer upstreamResponse.Body.Close()
		if upstreamResponse.StatusCode != http.StatusOK {
			http.Error(response, "reingest logs unavailable", http.StatusBadGateway)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(response, io.LimitReader(upstreamResponse.Body, maxReingestLogBytes))
	}
}

// Asset proxies a figure image by filename from the worker. Path-safe: `name` is reduced to a basename
// (no traversal) and must match the raster allowlist, so a crafted name can neither escape the worker's
// assets dir nor coerce the proxy into fetching an arbitrary URL. GET only.
func Asset(workerEndpoint, authToken, assetDir string) http.HandlerFunc {
	client := &http.Client{Timeout: 15 * time.Second}
	base := strings.TrimRight(workerEndpoint, "/")
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := path.Base(request.URL.Query().Get("name")) // strip any directory components
		ext := strings.ToLower(path.Ext(name))
		if name == "" || name == "." || name == "/" || !assetImageTypes[ext] {
			http.NotFound(response, request)
			return
		}
		// Go-native path: serve the image straight from disk (the worker is not running). `name` is already
		// reduced to a basename, so it cannot traverse out of assetDir. A miss falls through to the worker
		// proxy below, so a worker-backed deploy is unchanged.
		if assetDir != "" && serveLocalAsset(response, request, assetDir, name, ext) {
			return
		}
		upstream := base + "/api/asset?name=" + url.QueryEscape(name)
		proxied, err := http.NewRequestWithContext(request.Context(), http.MethodGet, upstream, nil)
		if err != nil {
			http.NotFound(response, request)
			return
		}
		if authToken != "" {
			proxied.Header.Set(llm.WorkerAuthHeader, authToken)
		}
		upstreamResponse, err := client.Do(proxied)
		if err != nil {
			http.Error(response, "asset unavailable", http.StatusBadGateway)
			return
		}
		defer upstreamResponse.Body.Close()
		if upstreamResponse.StatusCode != http.StatusOK {
			http.NotFound(response, request)
			return
		}
		if contentType := upstreamResponse.Header.Get("Content-Type"); contentType != "" {
			response.Header().Set("Content-Type", contentType)
		}
		response.Header().Set("Cache-Control", "private, max-age=300")
		_, _ = io.Copy(response, io.LimitReader(upstreamResponse.Body, maxAssetBytes))
	}
}

// serveLocalAsset streams an on-disk figure image and reports true; it returns false WITHOUT writing anything
// when the file is absent (or is a directory), so Asset can fall back to the worker proxy. `name` is a
// validated basename joined under assetDir, so the path cannot escape the assets directory. http.ServeContent
// handles range requests + caching validators; the Content-Type is set explicitly from the allowlist.
func serveLocalAsset(response http.ResponseWriter, request *http.Request, assetDir, name, ext string) bool {
	full := filepath.Join(assetDir, name)
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return false
	}
	file, err := os.Open(full)
	if err != nil {
		return false
	}
	defer file.Close()
	if contentType := assetContentTypes[ext]; contentType != "" {
		response.Header().Set("Content-Type", contentType)
	}
	response.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(response, request, name, info.ModTime(), file)
	return true
}

// serveLocalDocument streams an on-disk source document and reports true; it returns false WITHOUT writing
// anything when ref does not resolve to a servable local file (unknown ref, unsupported type, or the file is
// absent), so Document can fall back to the worker proxy. The resolved uri is reduced to a basename joined
// under docDir, so the path cannot escape the docs directory even though the uri comes from the snapshot.
func serveLocalDocument(response http.ResponseWriter, request *http.Request, docDir string, resolve func(string) (string, bool), ref string) bool {
	if docDir == "" || resolve == nil {
		return false
	}
	uri, ok := resolve(ref)
	if !ok {
		return false
	}
	// Prefer the ORIGINAL source document (the .json sidecar beside the cleaned .md records its source_path);
	// fall back to the cleaned .md only when no usable original is present.
	if original, ok := originalDocPath(docDir, uri); ok {
		if serveDocFile(response, request, original) {
			return true
		}
	}
	return serveDocFile(response, request, filepath.Join(docDir, filepath.Base(uri)))
}

// originalDocPath reads the .json sidecar beside the cleaned .md (same basename) and returns its recorded
// source_path — the ORIGINAL document the cleaner ingested (PDF / Word / RTF). Validated: a relative,
// non-escaping path to a servable type. ok=false when there is no usable original (the caller serves the .md).
func originalDocPath(docDir, uri string) (string, bool) {
	base := filepath.Base(uri)
	sidecar := filepath.Join(docDir, strings.TrimSuffix(base, filepath.Ext(base))+".json")
	data, err := os.ReadFile(sidecar)
	if err != nil {
		return "", false
	}
	var meta struct {
		SourcePath string `json:"source_path"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return "", false
	}
	source := filepath.Clean(strings.TrimSpace(meta.SourcePath))
	// Path-safe: a relative path that cannot escape the working dir, of a known original type (never the .json
	// sidecar or a stray .md — the source is always an ingested original). The source is ingest-recorded, not
	// caller-supplied, so this is defense in depth.
	if source == "" || source == "." || filepath.IsAbs(source) || strings.HasPrefix(source, "..") {
		return "", false
	}
	if documentContentTypes[strings.ToLower(filepath.Ext(source))] == "" {
		return "", false
	}
	return source, true
}

// serveDocFile streams an on-disk document with its extension's MIME type; it returns false WITHOUT writing
// anything when the file is absent, a directory, or an unsupported type — so the caller can fall back.
func serveDocFile(response http.ResponseWriter, request *http.Request, full string) bool {
	contentType := documentContentTypes[strings.ToLower(filepath.Ext(full))]
	if contentType == "" {
		return false
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return false
	}
	file, err := os.Open(full)
	if err != nil {
		return false
	}
	defer file.Close()
	name := filepath.Base(full)
	response.Header().Set("Content-Type", contentType)
	response.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
	// Revalidate (not a 5-minute blind cache): the file behind a doc_id can CHANGE (a re-ingest, or the
	// cleaned→original switch), and a stale download must never mask that. http.ServeContent's Last-Modified
	// makes revalidation a cheap 304 when it truly hasn't changed.
	response.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(response, request, name, info.ModTime(), file)
	return true
}

// Document serves GET /api/document?ref=<doc_id>, streaming the source file so the FSE can view/download a
// cited document. Path-safe: `ref` is a validated doc_id (validDocumentRef, same as the disclosure endpoint).
// On the Go-native path `resolve` maps it to the snapshot's source uri, served straight from disk (reduced to
// a basename under docDir — the browser never sees or supplies a filesystem path); a miss falls through to
// the worker proxy, which resolves it under its own docs root. GET only.
func Document(workerEndpoint, authToken, docDir string, resolve func(ref string) (string, bool)) http.HandlerFunc {
	client := &http.Client{Timeout: 30 * time.Second}
	base := strings.TrimRight(workerEndpoint, "/")
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ref := request.URL.Query().Get("ref")
		if !validDocumentRef(ref) {
			http.NotFound(response, request)
			return
		}
		// Go-native path: serve the source document straight from disk (the worker is not running). A miss
		// (unknown ref, unsupported type, or file absent) falls through to the worker proxy, so a worker-backed
		// deploy is unchanged.
		if serveLocalDocument(response, request, docDir, resolve, ref) {
			return
		}
		upstream := base + "/api/document?ref=" + url.QueryEscape(ref)
		proxied, err := http.NewRequestWithContext(request.Context(), http.MethodGet, upstream, nil)
		if err != nil {
			http.NotFound(response, request)
			return
		}
		if authToken != "" {
			proxied.Header.Set(llm.WorkerAuthHeader, authToken)
		}
		upstreamResponse, err := client.Do(proxied)
		if err != nil {
			http.Error(response, "document unavailable", http.StatusBadGateway)
			return
		}
		defer upstreamResponse.Body.Close()
		if upstreamResponse.StatusCode != http.StatusOK {
			http.NotFound(response, request)
			return
		}
		for _, header := range []string{"Content-Type", "Content-Disposition"} {
			if value := upstreamResponse.Header.Get(header); value != "" {
				response.Header().Set(header, value)
			}
		}
		response.Header().Set("Cache-Control", "private, no-cache") // a document can change; revalidate, don't blind-cache
		_, _ = io.Copy(response, io.LimitReader(upstreamResponse.Body, maxDocumentBytes))
	}
}

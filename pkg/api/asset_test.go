package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeWorker serves an image for a whitelisted name and 404s otherwise, recording the last upstream path.
func fakeWorker(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var lastPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.String()
		if r.URL.Query().Get("name") == "diagram.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNGBYTES"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &lastPath
}

func TestAssetProxiesValidImage(t *testing.T) {
	worker, _ := fakeWorker(t)
	rec := httptest.NewRecorder()
	Asset(worker.URL, "", "")(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=diagram.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); string(body) != "PNGBYTES" {
		t.Fatalf("body = %q", body)
	}
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("content-type = %q", rec.Header().Get("Content-Type"))
	}
}

func TestAssetRejectsTraversalAndBadTypes(t *testing.T) {
	worker, lastPath := fakeWorker(t)
	for _, name := range []string{"../../../../etc/passwd", "secrets.txt", "..%2f..%2fetc%2fpasswd", "", "sub/dir/x.png"} {
		rec := httptest.NewRecorder()
		Asset(worker.URL, "", "")(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name="+name, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("name=%q status = %d, want 404", name, rec.Code)
		}
	}
	// "sub/dir/x.png" must be reduced to basename before any upstream call — never proxy a path.
	if strings.Contains(*lastPath, "dir") {
		t.Fatalf("proxy leaked a path to upstream: %q", *lastPath)
	}
}

// With an asset dir, an on-disk image is served straight from disk — the worker is never touched (Go-native).
func TestAssetServesFromDiskWhenPresent(t *testing.T) {
	worker, lastPath := fakeWorker(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "diagram.png"), []byte("DISKBYTES"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	Asset(worker.URL, "", dir)(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=diagram.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); string(body) != "DISKBYTES" {
		t.Fatalf("body = %q, want the on-disk bytes (not the worker's)", body)
	}
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("content-type = %q, want image/png", rec.Header().Get("Content-Type"))
	}
	if *lastPath != "" {
		t.Fatalf("worker was contacted (%q) though the file was on disk", *lastPath)
	}
}

// A name absent from the asset dir falls through to the worker proxy — a worker-backed deploy is unchanged.
func TestAssetFallsBackToWorkerWhenNotOnDisk(t *testing.T) {
	worker, lastPath := fakeWorker(t)
	dir := t.TempDir() // empty
	rec := httptest.NewRecorder()
	Asset(worker.URL, "", dir)(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=diagram.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (worker fallback)", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); string(body) != "PNGBYTES" {
		t.Fatalf("body = %q, want the worker bytes", body)
	}
	if *lastPath == "" {
		t.Fatal("worker was NOT contacted on a disk miss")
	}
}

// Traversal is defeated before disk access: path.Base reduces the name, so a crafted name cannot read a file
// outside the asset dir even when it exists on the filesystem.
func TestAssetDiskRejectsTraversal(t *testing.T) {
	worker, _ := fakeWorker(t)
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "secret.png"), []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "assets")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	// "../secret.png" -> path.Base -> "secret.png", which is NOT in dir -> disk miss -> worker 404.
	Asset(worker.URL, "", dir)(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=../secret.png", nil))
	if body, _ := io.ReadAll(rec.Body); strings.Contains(string(body), "SECRET") {
		t.Fatal("traversal escaped the asset dir and leaked a parent-dir file")
	}
}

// A directory whose name matches must not be served as a file — serveLocalAsset returns false and falls back.
func TestAssetDiskIgnoresDirectory(t *testing.T) {
	worker, lastPath := fakeWorker(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "diagram.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	Asset(worker.URL, "", dir)(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=diagram.png", nil))
	if *lastPath == "" {
		t.Fatal("a directory matching the name was treated as a servable file (no worker fallback)")
	}
}

func TestAssetRejectsNonGet(t *testing.T) {
	worker, _ := fakeWorker(t)
	rec := httptest.NewRecorder()
	Asset(worker.URL, "", "")(rec, httptest.NewRequest(http.MethodPost, "/api/asset?name=diagram.png", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestAssetWorkerMissIs404(t *testing.T) {
	worker, _ := fakeWorker(t)
	rec := httptest.NewRecorder()
	Asset(worker.URL, "", "")(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=nope.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestDocumentProxiesAndForwardsDisposition(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") != "doc:sw3-upgrade" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="sw3.pdf"`)
		_, _ = w.Write([]byte("%PDF-1.4"))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	Document(worker.URL, "", "", nil)(rec, httptest.NewRequest(http.MethodGet, "/api/document?ref=doc:sw3-upgrade", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("content-type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `inline; filename="sw3.pdf"` {
		t.Fatalf("content-disposition not forwarded: %q", cd)
	}
}

func TestDocumentRejectsBadRefAndMethod(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("x"))
	}))
	defer worker.Close()
	for _, ref := range []string{"../../etc/passwd", "doc:x' OR '1'='1", "doc:x\\y", ""} {
		rec := httptest.NewRecorder()
		target := "/api/document?ref=" + url.QueryEscape(ref)
		Document(worker.URL, "", "", nil)(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("ref=%q status = %d, want 404", ref, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	Document(worker.URL, "", "", nil)(rec, httptest.NewRequest(http.MethodPost, "/api/document?ref=doc:ok", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestCorpusStatsProxiesJSON(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/corpus" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"docs":293,"chunks":2936,"figures":87,"cases":0,"described":1470}`))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	CorpusStats(worker.URL, "")(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/corpus", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); !strings.Contains(string(body), `"figures":87`) {
		t.Fatalf("body = %q", body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestCorpusStatsRejectsNonGet(t *testing.T) {
	rec := httptest.NewRecorder()
	CorpusStats("http://127.0.0.1:1", "")(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/corpus", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestReingestForwardsStartedStatus(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/reingest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"started":true,"reason":"started"}`))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	Reingest(worker.URL, "")(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/reingest", nil))
	if rec.Code != http.StatusAccepted { // 202 forwarded verbatim, not flattened to 200
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); !strings.Contains(string(body), `"started":true`) {
		t.Fatalf("body = %q", body)
	}
}

func TestReingestForwards409AlreadyRunning(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"started":false,"reason":"a re-ingest is already running"}`))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	Reingest(worker.URL, "")(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/reingest", nil))
	if rec.Code != http.StatusConflict { // single-slot rejection must reach the client as 409
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestReingestRejectsNonPost(t *testing.T) {
	rec := httptest.NewRecorder()
	Reingest("http://127.0.0.1:1", "")(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/reingest", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", rec.Code)
	}
}

func TestReingestStatusProxiesJSON(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/reingest/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"running","result":{"docs":3,"chunks":12,"skipped":1}}`))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	ReingestStatus(worker.URL, "")(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/reingest/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); !strings.Contains(string(body), `"state":"running"`) {
		t.Fatalf("body = %q", body)
	}
}

func TestReingestStatusRejectsNonGet(t *testing.T) {
	rec := httptest.NewRecorder()
	ReingestStatus("http://127.0.0.1:1", "")(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/reingest/status", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestReingestLogsForwardsCursorAndProxies(t *testing.T) {
	var gotQuery string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/reingest/logs" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"lines":["[1/3] doc a","[2/3] doc b"],"cursor":2}`))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	ReingestLogs(worker.URL, "")(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/reingest/logs?after=5", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if gotQuery != "after=5" {
		t.Fatalf("cursor not forwarded: %q", gotQuery)
	}
	if body, _ := io.ReadAll(rec.Body); !strings.Contains(string(body), `"cursor":2`) {
		t.Fatalf("body = %q", body)
	}
}

func TestReingestLogsRejectsBadCursorAndMethod(t *testing.T) {
	rec := httptest.NewRecorder()
	ReingestLogs("http://127.0.0.1:1", "")(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/reingest/logs?after=nope", nil))
	if rec.Code != http.StatusBadRequest { // only a plain integer cursor may be forwarded
		t.Fatalf("bad cursor status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	ReingestLogs("http://127.0.0.1:1", "")(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/reingest/logs", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestAssetForwardsAuthToken(t *testing.T) {
	var gotToken string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Patronus-Worker-Token")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("x"))
	}))
	defer worker.Close()
	rec := httptest.NewRecorder()
	Asset(worker.URL, "sekret", "")(rec, httptest.NewRequest(http.MethodGet, "/api/asset?name=diagram.png", nil))
	if gotToken != "sekret" {
		t.Fatalf("worker auth token not forwarded, got %q", gotToken)
	}
}

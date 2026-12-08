package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// fakeDocWorker streams a document for ref "doc:known" and 404s otherwise, recording the last upstream path so
// a test can prove whether the worker was contacted (i.e. whether the local disk path was taken).
func fakeDocWorker(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var lastPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.String()
		if r.URL.Query().Get("ref") == "doc:known" {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("WORKERBYTES"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &lastPath
}

func resolveTo(uri string, ok bool) func(string) (string, bool) {
	return func(string) (string, bool) { return uri, ok }
}

// A resolvable, on-disk source document is served straight from disk with the extension's MIME type — the
// worker is never touched (Go-native path).
func TestDocumentServesFromDiskWhenPresent(t *testing.T) {
	worker, lastPath := fakeDocWorker(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Vine.md"), []byte("# Vine\nPower on the system"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	// The uri carries a directory that must be stripped to the basename before joining under docDir.
	Document(worker.URL, "", dir, resolveTo("services/mika_cleaner/artifacts/Vine.md", true))(
		rec, httptest.NewRequest(http.MethodGet, "/api/document?ref=doc:known", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); string(body) != "# Vine\nPower on the system" {
		t.Fatalf("body = %q, want the on-disk bytes", body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Fatalf("content-type = %q", ct)
	}
	if *lastPath != "" {
		t.Fatalf("worker was contacted (%q) though the file was on disk", *lastPath)
	}
}

// A resolver miss, an absent file, an unsupported extension, and an empty docDir all fall through to the
// worker proxy — a worker-backed deploy is unchanged, and only recognized source types are ever served.
func TestDocumentFallsBackToWorker(t *testing.T) {
	present := t.TempDir()
	if err := os.WriteFile(filepath.Join(present, "sidecar.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		docDir  string
		resolve func(string) (string, bool)
	}{
		{"resolver miss", present, resolveTo("", false)},
		{"file absent", present, resolveTo("artifacts/ghost.md", true)},
		{"unsupported ext (json sidecar, on disk)", present, resolveTo("artifacts/sidecar.json", true)},
		{"empty docDir", "", resolveTo("artifacts/Vine.md", true)},
		{"nil resolver", present, nil},
	}
	for _, tc := range cases {
		worker, lastPath := fakeDocWorker(t)
		rec := httptest.NewRecorder()
		Document(worker.URL, "", tc.docDir, tc.resolve)(
			rec, httptest.NewRequest(http.MethodGet, "/api/document?ref=doc:known", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200 (worker fallback)", tc.name, rec.Code)
		}
		if body, _ := io.ReadAll(rec.Body); string(body) != "WORKERBYTES" {
			t.Errorf("%s: body = %q, want the worker bytes", tc.name, body)
		}
		if *lastPath == "" {
			t.Errorf("%s: worker was NOT contacted on a local miss", tc.name)
		}
	}
}

// Traversal is defeated before disk access: filepath.Base reduces the resolved uri, so a crafted uri cannot
// read a file outside docDir even when that file exists on the filesystem.
func TestDocumentDiskRejectsTraversal(t *testing.T) {
	worker, _ := fakeDocWorker(t)
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "secret.md"), []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "artifacts")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	// "../secret.md" -> filepath.Base -> "secret.md", which is NOT in dir -> disk miss -> worker 404.
	Document(worker.URL, "", dir, resolveTo("../secret.md", true))(
		rec, httptest.NewRequest(http.MethodGet, "/api/document?ref=doc:known", nil))
	if body, _ := io.ReadAll(rec.Body); string(body) == "SECRET" {
		t.Fatal("traversal served a file outside docDir")
	}
}

// The document endpoint serves the ORIGINAL (the .json sidecar's source_path), not the cleaned .md.
func TestDocumentServesOriginalFromSidecar(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // source_path is resolved relative to the gateway's working dir
	artifacts := filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(filepath.Join(dir, "originals"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		t.Fatal(err)
	}
	// The cleaned .md + its sidecar pointing at the original; and the original PDF itself.
	must := func(p string, b string) {
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	must(filepath.Join(artifacts, "Vine.md"), "# cleaned markdown (should NOT be served)")
	must(filepath.Join(artifacts, "Vine.json"), `{"source_path":"originals/Vine Manual.pdf"}`)
	must(filepath.Join(dir, "originals", "Vine Manual.pdf"), "%PDF-1.4 ORIGINAL")

	worker, _ := fakeDocWorker(t)
	rec := httptest.NewRecorder()
	Document(worker.URL, "", artifacts, resolveTo("services/mika_cleaner/artifacts/Vine.md", true))(
		rec, httptest.NewRequest(http.MethodGet, "/api/document?ref=doc:known", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body, _ := io.ReadAll(rec.Body); string(body) != "%PDF-1.4 ORIGINAL" {
		t.Fatalf("body = %q, want the ORIGINAL pdf (not the cleaned .md)", body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("content-type = %q, want application/pdf", ct)
	}
}

// originalDocPath only accepts a relative, non-escaping path of a known original type; a missing sidecar,
// traversal, absolute path, or the .json/.md itself is rejected (the caller then serves the cleaned .md).
func TestOriginalDocPathRejectsEscapeAndBadTypes(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("esc.json", `{"source_path":"../../etc/passwd"}`)
	write("abs.json", `{"source_path":"/etc/passwd"}`)
	write("side.json", `{"source_path":"originals/sneaky.json"}`) // .json is not a servable document type
	write("empty.json", `{"source_path":""}`)
	write("ok.json", `{"source_path":"originals/real.pdf"}`)
	cases := map[string]bool{
		"esc.md": false, "abs.md": false, "side.md": false, "empty.md": false, "missing.md": false, "ok.md": true,
	}
	for uri, want := range cases {
		if _, ok := originalDocPath(dir, uri); ok != want {
			t.Errorf("originalDocPath(sidecar for %q) ok=%v, want %v", uri, ok, want)
		}
	}
}

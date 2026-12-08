// Brutal tests for the one admin route that writes operator-supplied BYTES to the filesystem.
//
// CRITICALITY LEVEL: CRITICAL - a filename is caller input, and the destination is a directory the corpus is
// built from. The happy path here is one test; the rest are the ways a careless upload could escape the
// destination, truncate a document, or replace one silently.
package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/api"
)

// uploadRequest builds a multipart POST. Names are written RAW into the part header so a test can send a
// filename a browser never would — which is the entire point of the sanitising this exercises.
func uploadRequest(t *testing.T, destination string, files map[string]string) *http.Request {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if destination != "" {
		if err := writer.WriteField("destination", destination); err != nil {
			t.Fatalf("write destination: %v", err)
		}
	}
	for name, content := range files {
		part, err := writer.CreatePart(textproto(name))
		if err != nil {
			t.Fatalf("create part %q: %v", name, err)
		}
		if _, err := io.WriteString(part, content); err != nil {
			t.Fatalf("write part %q: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func textproto(filename string) map[string][]string {
	return map[string][]string{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename)},
		"Content-Type":        {"application/octet-stream"},
	}
}

// uploadHandler wires a handler whose only registered source root is `root`.
func uploadHandler(root string) *api.AdminCleanerHandler {
	handler := api.NewAdminCleanerHandler(filepath.Join(root, "out"), "http://127.0.0.1:11434")
	handler.SourceRoots = func() []string { return []string{root} }
	return handler
}

func postUpload(t *testing.T, handler *api.AdminCleanerHandler, req *http.Request) (int, api.UploadResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.HandleUpload(rec, req)
	var payload api.UploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("response is not JSON: %v (%q)", err, rec.Body.String())
	}
	return rec.Code, payload
}

func TestUpload_WritesIntoARegisteredSourceDirectory(t *testing.T) {
	root := t.TempDir()
	status, payload := postUpload(t, uploadHandler(root), uploadRequest(t, root, map[string]string{
		"manual.pdf": "%PDF-1.4 fake",
	}))
	if status != http.StatusOK || !payload.OK {
		t.Fatalf("status %d ok=%v error=%q", status, payload.OK, payload.Error)
	}
	if payload.Saved != 1 || payload.Refused != 0 {
		t.Fatalf("saved=%d refused=%d, want 1/0", payload.Saved, payload.Refused)
	}
	written, err := os.ReadFile(filepath.Join(root, "manual.pdf"))
	if err != nil {
		t.Fatalf("the file is not on disk: %v", err)
	}
	if string(written) != "%PDF-1.4 fake" {
		t.Errorf("content round-tripped wrong: %q", written)
	}
	// The absolute path must come back: the operator's next step is to clean it, and they need to name it.
	if payload.Files[0].Path == "" || !filepath.IsAbs(payload.Files[0].Path) {
		t.Errorf("no absolute path reported: %+v", payload.Files[0])
	}
}

// THE ONE THAT MATTERS. A filename is caller input; only its base name may be trusted.
func TestUpload_CannotEscapeTheDestination(t *testing.T) {
	outside := t.TempDir() // stands in for anywhere that is not a source root
	for _, name := range []string{
		"../escaped.pdf",
		"../../escaped.pdf",
		"..%2F..%2Fescaped.pdf",
		"/etc/cron.d/escaped.pdf",
		"sub/dir/escaped.pdf",
		filepath.Join(outside, "escaped.pdf"),
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			_, payload := postUpload(t, uploadHandler(root), uploadRequest(t, root, map[string]string{
				name: "payload",
			}))
			// Whatever happened, nothing may exist outside the destination.
			for _, stray := range []string{
				filepath.Join(root, "..", "escaped.pdf"),
				filepath.Join(outside, "escaped.pdf"),
				"/etc/cron.d/escaped.pdf",
			} {
				if _, err := os.Stat(stray); err == nil {
					t.Fatalf("a file escaped to %s", stray)
				}
			}
			// And anything that DID land is directly inside the destination, one level deep. Compared on the
			// REAL path: the route writes to the symlink-resolved destination (macOS: /var -> /private/var).
			realRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range payload.Files {
				if !file.Saved {
					continue
				}
				if filepath.Dir(file.Path) != realRoot {
					t.Errorf("saved outside the destination: %s", file.Path)
				}
				if strings.ContainsAny(file.Name, `/\`) {
					t.Errorf("a separator survived sanitising: %q", file.Name)
				}
			}
		})
	}
}

func TestUpload_RefusesADestinationThatIsNotARegisteredSource(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	status, payload := postUpload(t, uploadHandler(root), uploadRequest(t, elsewhere, map[string]string{
		"manual.pdf": "x",
	}))
	if status != http.StatusForbidden || payload.OK {
		t.Fatalf("status %d ok=%v — an unregistered destination must be refused", status, payload.OK)
	}
	if !strings.Contains(payload.Error, "registered source location") {
		t.Errorf("the refusal must say what is wrong and how to fix it; got %q", payload.Error)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "manual.pdf")); err == nil {
		t.Error("the file was written to an unregistered destination")
	}
}

// Regression: the destination was proved inside a root LEXICALLY, so a symlink inside a registered root
// that pointed outside it passed the check and the upload landed wherever the link led. The browse route
// already resolved symlinks (resolveInsideRoots); the upload route did not.
func TestUpload_SymlinkInsideARootCannotLeadOutOfIt(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	status, payload := postUpload(t, uploadHandler(root), uploadRequest(t, link, map[string]string{
		"manual.pdf": "x",
	}))
	if status != http.StatusForbidden || payload.OK {
		t.Fatalf("status %d ok=%v — a symlink out of the root must be refused", status, payload.OK)
	}
	if _, err := os.Stat(filepath.Join(outside, "manual.pdf")); err == nil {
		t.Fatal("the file was written outside every registered root through a symlink")
	}
}

// The resolution must not over-refuse: a symlink that stays INSIDE the root is an ordinary destination.
func TestUpload_SymlinkThatStaysInsideTheRootIsAccepted(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "inner")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "alias")
	if err := os.Symlink(inner, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	status, payload := postUpload(t, uploadHandler(root), uploadRequest(t, link, map[string]string{
		"manual.pdf": "x",
	}))
	if status != http.StatusOK || payload.Saved != 1 {
		t.Fatalf("status %d saved=%d — an in-root symlink must be accepted", status, payload.Saved)
	}
	if _, err := os.Stat(filepath.Join(inner, "manual.pdf")); err != nil {
		t.Errorf("the file did not land at the link's real target: %v", err)
	}
}

func TestUpload_RefusesWhatTheCleanerCannotRead(t *testing.T) {
	root := t.TempDir()
	_, payload := postUpload(t, uploadHandler(root), uploadRequest(t, root, map[string]string{
		"payload.sh": "#!/bin/sh\nrm -rf /",
	}))
	if payload.Saved != 0 || payload.Refused != 1 {
		t.Fatalf("saved=%d refused=%d — an unsupported type must not land", payload.Saved, payload.Refused)
	}
	if payload.Files[0].Reason != "unsupported_type" {
		t.Errorf("reason = %q, want unsupported_type", payload.Files[0].Reason)
	}
	// The message must list what IS allowed, from the shared map rather than a hand-written sentence.
	if !strings.Contains(payload.Files[0].Detail, "pdf") || !strings.Contains(payload.Files[0].Detail, "docx") {
		t.Errorf("the refusal must name the allowed types; got %q", payload.Files[0].Detail)
	}
	if _, err := os.Stat(filepath.Join(root, "payload.sh")); err == nil {
		t.Error("the script was written anyway")
	}
}

// A source directory feeds the corpus. Replacing a document an operator cleaned last week, silently, is
// destructive in a way no response field undoes.
func TestUpload_NeverOverwrites(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "manual.pdf")
	if err := os.WriteFile(existing, []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, payload := postUpload(t, uploadHandler(root), uploadRequest(t, root, map[string]string{
		"manual.pdf": "REPLACEMENT",
	}))
	if payload.Refused != 1 || payload.Files[0].Reason != "exists" {
		t.Fatalf("want one 'exists' refusal, got %+v", payload.Files)
	}
	content, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "ORIGINAL" {
		t.Errorf("the existing document was overwritten: %q", content)
	}
}

// One bad file must not discard the good ones: an operator dragging twenty documents in should not lose
// nineteen because the twentieth was a .zip.
func TestUpload_APartialBatchReportsPerFile(t *testing.T) {
	root := t.TempDir()
	_, payload := postUpload(t, uploadHandler(root), uploadRequest(t, root, map[string]string{
		"good-one.pdf": "a",
		"good-two.md":  "b",
		"bad.zip":      "c",
		".hidden.pdf":  "d",
	}))
	if payload.Saved != 2 || payload.Refused != 2 {
		t.Fatalf("saved=%d refused=%d, want 2/2: %+v", payload.Saved, payload.Refused, payload.Files)
	}
	reasons := map[string]string{}
	for _, file := range payload.Files {
		reasons[file.Name] = file.Reason
	}
	if reasons["bad.zip"] != "unsupported_type" {
		t.Errorf("bad.zip reason = %q", reasons["bad.zip"])
	}
	if reasons[".hidden.pdf"] != "hidden_name" {
		t.Errorf(".hidden.pdf reason = %q", reasons[".hidden.pdf"])
	}
	for _, name := range []string{"good-one.pdf", "good-two.md"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("%s should have landed: %v", name, err)
		}
	}
}

// A refusal must leave NOTHING behind — not the file, and not the temp file the atomic write uses. A source
// directory littered with .patronus-upload-* is a directory the next ingest reads.
func TestUpload_LeavesNoTemporaryFilesBehind(t *testing.T) {
	root := t.TempDir()
	postUpload(t, uploadHandler(root), uploadRequest(t, root, map[string]string{
		"ok.pdf": "a",
		"no.zip": "b",
	}))
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".patronus-upload-") {
			t.Errorf("a temp file survived: %s", entry.Name())
		}
	}
	if len(entries) != 1 {
		t.Errorf("want exactly the one saved file, got %d: %v", len(entries), entries)
	}
}

func TestUpload_RefusesAnEmptyRequestAndTheWrongMethod(t *testing.T) {
	root := t.TempDir()
	status, payload := postUpload(t, uploadHandler(root), uploadRequest(t, root, nil))
	if status != http.StatusBadRequest || payload.OK {
		t.Errorf("an upload with no files must be refused; got %d ok=%v", status, payload.OK)
	}

	rec := httptest.NewRecorder()
	uploadHandler(root).HandleUpload(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/cleaner/upload", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET must be 405, got %d", rec.Code)
	}
}

// FOUND BY THIS TEST: sourceRoots() never returns empty — an unconfigured gateway falls back to six compiled
// roots, three of which exist only where a file server is mounted. So defaulting to "the first root" lands on
// a missing path on a normal install, and the operator reads "cannot be read" instead of being told the
// default was a directory they do not have. The default now picks the first root that IS a directory.
func TestUpload_DefaultsToARootThatActuallyExists(t *testing.T) {
	root := t.TempDir()
	handler := api.NewAdminCleanerHandler(filepath.Join(root, "out"), "http://127.0.0.1:11434")
	// A realistic shape: two roots that do not exist, then one that does.
	handler.SourceRoots = func() []string {
		return []string{filepath.Join(root, "missing-mount"), filepath.Join(root, "also-missing"), root}
	}
	status, payload := postUpload(t, handler, uploadRequest(t, "", map[string]string{"manual.pdf": "x"}))
	if status != http.StatusOK || payload.Saved != 1 {
		t.Fatalf("want the upload to land in the usable root; got %d %+v", status, payload)
	}
	// The destination is reported as its REAL path (symlinks resolved — on macOS the temp dir itself sits
	// behind /var -> /private/var), because that is the path containment was proved on and written to.
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if payload.Destination != want {
		t.Errorf("destination = %q, want the root that exists (%q)", payload.Destination, want)
	}
}

// And when NONE of them exists, say so — naming what was tried, because "no usable destination" without the
// list is not actionable.
func TestUpload_WithNoUsableRootRefusesRatherThanGuessing(t *testing.T) {
	root := t.TempDir()
	handler := api.NewAdminCleanerHandler(filepath.Join(root, "out"), "http://127.0.0.1:11434")
	handler.SourceRoots = func() []string { return []string{filepath.Join(root, "nope-a"), filepath.Join(root, "nope-b")} }
	status, payload := postUpload(t, handler, uploadRequest(t, "", map[string]string{"manual.pdf": "x"}))
	if status != http.StatusForbidden || payload.OK {
		t.Fatalf("want 403, got %d ok=%v", status, payload.OK)
	}
	if !strings.Contains(payload.Error, "none of the registered source locations exists") {
		t.Errorf("the refusal must say why there is no default; got %q", payload.Error)
	}
	if !strings.Contains(payload.Error, "nope-a") {
		t.Errorf("the refusal must name what it tried; got %q", payload.Error)
	}
}

func TestUpload_DestinationMustBeADirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "not-a-dir.pdf")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, payload := postUpload(t, uploadHandler(root), uploadRequest(t, file, map[string]string{"m.pdf": "x"}))
	if status != http.StatusForbidden || !strings.Contains(payload.Error, "not a directory") {
		t.Errorf("want a 403 naming the problem; got %d %q", status, payload.Error)
	}
}

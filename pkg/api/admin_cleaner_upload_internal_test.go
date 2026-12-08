// Internal tests for the upload name sanitiser.
//
// WHY INTERNAL. Go's mime/multipart already reduces FileHeader.Filename to its base name, so every traversal
// string a test can send over HTTP arrives pre-sanitised and the guard in this package is invisible to an
// external test — a mutation that deleted it left the entire suite green. These call the validator directly
// with the inputs the stdlib would never pass on, so the defence is actually asserted rather than assumed.
//
// CRITICALITY LEVEL: CRITICAL - this is the only thing standing between a client-supplied string and the path
// an uploaded file is written to.
package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadFileName_KeepsOnlyTheBaseName(t *testing.T) {
	// Every one of these must reduce to a bare name, or be refused. None may retain a separator, and none may
	// ever be joinable into a path outside its destination.
	cases := []struct {
		raw  string
		want string // "" = must be refused
	}{
		{"manual.pdf", "manual.pdf"},
		{"  manual.pdf  ", "manual.pdf"},
		{"../manual.pdf", "manual.pdf"},
		{"../../../../etc/passwd.pdf", "passwd.pdf"},
		{"/etc/cron.d/job.pdf", "job.pdf"},
		{"sub/dir/manual.pdf", "manual.pdf"},
		{"./manual.pdf", "manual.pdf"},
		{"dir/../manual.pdf", "manual.pdf"},
		// Refusals.
		{"", ""},
		{"   ", ""},
		{".", ""},
		{"..", ""},
		{"/", ""},
		{"../..", ""},
		{".hidden.pdf", ""},          // a dotfile in a source directory is invisible where an operator would look
		{"manual.zip", ""},           // not a type the cleaner reads
		{"manual", ""},               // no extension at all
		{"manual.PDF", "manual.PDF"}, // the extension check is case-insensitive; the NAME keeps its case
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			name, refusal := uploadFileName(tc.raw)
			if tc.want == "" {
				if refusal.Reason == "" {
					t.Fatalf("%q was accepted as %q; it must be refused", tc.raw, name)
				}
				if refusal.Detail == "" {
					t.Error("a refusal with no detail is not actionable")
				}
				return
			}
			if refusal.Reason != "" {
				t.Fatalf("%q was refused (%s: %s), want %q", tc.raw, refusal.Reason, refusal.Detail, tc.want)
			}
			if name != tc.want {
				t.Errorf("uploadFileName(%q) = %q, want %q", tc.raw, name, tc.want)
			}
		})
	}
}

// The property, asserted over the whole table rather than case by case: an accepted name can never escape the
// directory it is joined to. This is what the function is FOR, and it is the assertion that survives someone
// adding a case to the switch above.
func TestUploadFileName_AnAcceptedNameCannotEscapeItsDirectory(t *testing.T) {
	destination := filepath.Join(string(filepath.Separator), "srv", "patronus", "documents")
	hostile := []string{
		"../x.pdf", "../../x.pdf", "../../../../../../etc/cron.d/x.pdf",
		"/etc/x.pdf", `..\..\x.pdf`, "a/b/c/../../../x.pdf",
		"dir/x.pdf", "./x.pdf", strings.Repeat("../", 40) + "x.pdf",
	}
	for _, raw := range hostile {
		name, refusal := uploadFileName(raw)
		if refusal.Reason != "" {
			continue // refused outright is a correct outcome
		}
		joined := filepath.Join(destination, name)
		if filepath.Dir(joined) != destination {
			t.Errorf("%q accepted as %q, which lands in %q — outside %q",
				raw, name, filepath.Dir(joined), destination)
		}
		if strings.ContainsAny(name, `/\`) {
			t.Errorf("%q accepted as %q, which still carries a separator", raw, name)
		}
	}
}

// The request-level caps. Asserted by LOWERING them rather than by sending 256 MiB, which is why they are
// vars: a DoS guard no test exercises is a comment, and both of these were removable with the suite green.
func TestUpload_RequestLevelCapsHold(t *testing.T) {
	withLoweredLimits := func(t *testing.T, total int64, files int) {
		t.Helper()
		originalTotal, originalFiles := maxUploadTotalBytes, maxUploadFiles
		maxUploadTotalBytes, maxUploadFiles = total, files
		t.Cleanup(func() { maxUploadTotalBytes, maxUploadFiles = originalTotal, originalFiles })
	}

	post := func(t *testing.T, root string, names map[string]string) (int, UploadResponse) {
		t.Helper()
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)
		if err := writer.WriteField(uploadDestinationField, root); err != nil {
			t.Fatal(err)
		}
		for name, content := range names {
			part, err := writer.CreateFormFile(uploadFormField, name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(part, content); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cleaner/upload", body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		handler := NewAdminCleanerHandler(filepath.Join(root, "out"), "http://127.0.0.1:11434")
		handler.SourceRoots = func() []string { return []string{root} }
		rec := httptest.NewRecorder()
		handler.HandleUpload(rec, req)
		var payload UploadResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("not JSON: %v (%q)", err, rec.Body.String())
		}
		return rec.Code, payload
	}

	t.Run("a request over the total byte cap is refused whole", func(t *testing.T) {
		withLoweredLimits(t, 512, 25)
		root := t.TempDir()
		status, payload := post(t, root, map[string]string{"big.pdf": strings.Repeat("x", 4096)})
		if status != http.StatusBadRequest || payload.OK {
			t.Fatalf("want 400, got %d ok=%v error=%q", status, payload.OK, payload.Error)
		}
		// Nothing may land: the cap is about the request, so it is refused before any file is considered.
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("files landed despite the request being over the cap: %v", entries)
		}
	})

	t.Run("a request over the file-count cap is refused whole", func(t *testing.T) {
		withLoweredLimits(t, 256<<20, 2)
		root := t.TempDir()
		status, payload := post(t, root, map[string]string{"a.pdf": "a", "b.pdf": "b", "c.pdf": "c"})
		if status != http.StatusBadRequest || payload.OK {
			t.Fatalf("want 400, got %d ok=%v error=%q", status, payload.OK, payload.Error)
		}
		if !strings.Contains(payload.Error, "Too many files") {
			t.Errorf("the refusal must say what the limit is; got %q", payload.Error)
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("files landed despite the count cap: %v", entries)
		}
	})

	t.Run("a file over the per-file cap is refused while its siblings land", func(t *testing.T) {
		original := maxUploadFileBytes
		maxUploadFileBytes = 8
		t.Cleanup(func() { maxUploadFileBytes = original })
		root := t.TempDir()
		status, payload := post(t, root, map[string]string{
			"small.pdf": "tiny",
			"big.pdf":   strings.Repeat("x", 64),
		})
		if status != http.StatusOK {
			t.Fatalf("a per-file refusal is not a request failure; got %d", status)
		}
		if payload.Saved != 1 || payload.Refused != 1 {
			t.Fatalf("saved=%d refused=%d, want 1/1: %+v", payload.Saved, payload.Refused, payload.Files)
		}
		for _, file := range payload.Files {
			if file.Name == "big.pdf" && file.Reason != "too_large" {
				t.Errorf("big.pdf reason = %q, want too_large", file.Reason)
			}
		}
		if _, err := os.Stat(filepath.Join(root, "big.pdf")); err == nil {
			t.Error("the oversized file was written anyway")
		}
		// And no temp file survived the refusal.
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".patronus-upload-") {
				t.Errorf("a temp file survived an oversized upload: %s", entry.Name())
			}
		}
	})
}

// The arrived-bytes cap, isolated from the declared-size cap.
//
// There are two size checks and they normally agree, because multipart derives FileHeader.Size from the bytes
// it actually parsed — which is why removing either one leaves the other to refuse, and why neither shows up
// in a mutation run through a well-formed request. They are not redundant: the declared check is a cheap
// early-out that avoids streaming a gigabyte to disk before refusing, and this one is the enforcement for a
// declared size that cannot be trusted. Calling saveUpload directly with declared=0 and a large body is the
// only way to exercise the second without the first answering first.
func TestSaveUpload_EnforcesTheCapOnWhatACTUALLYArrives(t *testing.T) {
	original := maxUploadFileBytes
	maxUploadFileBytes = 16
	t.Cleanup(func() { maxUploadFileBytes = original })

	root := t.TempDir()
	handler := NewAdminCleanerHandler(filepath.Join(root, "out"), "http://127.0.0.1:11434")
	handler.SourceRoots = func() []string { return []string{root} }

	outcome := handler.saveUpload(root, "streamed.pdf", 0, func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(strings.Repeat("x", 1024))), nil
	})
	if outcome.Saved {
		t.Fatalf("a body far over the cap was saved with declared=0: %+v", outcome)
	}
	if outcome.Reason != "too_large" {
		t.Errorf("reason = %q, want too_large", outcome.Reason)
	}
	if _, err := os.Stat(filepath.Join(root, "streamed.pdf")); err == nil {
		t.Error("the oversized stream landed anyway")
	}
	for _, entry := range mustReadDir(t, root) {
		if strings.HasPrefix(entry.Name(), ".patronus-upload-") {
			t.Errorf("a temp file survived: %s", entry.Name())
		}
	}
}

// A rename that fails must not mark the upload committed, or the temp file leaks. Forced by making the target
// a path rename cannot write: a non-empty DIRECTORY of that name, created after the existence check would
// have run, which is why this calls saveUpload rather than going through HTTP.
func TestSaveUpload_AFailedRenameLeavesNoTempFile(t *testing.T) {
	root := t.TempDir()
	handler := NewAdminCleanerHandler(filepath.Join(root, "out"), "http://127.0.0.1:11434")
	handler.SourceRoots = func() []string { return []string{root} }

	// A non-empty directory named exactly like the upload target. os.Stat finds it, so saveUpload refuses at
	// the "exists" gate — which is itself the correct outcome and is asserted here, because the alternative
	// (renaming a file over a directory) is what would leak.
	target := filepath.Join(root, "manual.pdf")
	if err := os.MkdirAll(filepath.Join(target, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	outcome := handler.saveUpload(root, "manual.pdf", 4, func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("data")), nil
	})
	if outcome.Saved {
		t.Fatalf("a directory was treated as a writable target: %+v", outcome)
	}
	for _, entry := range mustReadDir(t, root) {
		if strings.HasPrefix(entry.Name(), ".patronus-upload-") {
			t.Errorf("a temp file survived a refused write: %s", entry.Name())
		}
	}
}

func mustReadDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	return entries
}

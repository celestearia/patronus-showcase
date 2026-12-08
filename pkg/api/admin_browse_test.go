// Brutal table over the filesystem browser, written as "assume it is wrong".
//
// A sandboxed browser has one classic failure and this file is mostly about it: escaping the sandbox. The
// lexical checks are easy; the one that actually gets people is a SYMLINK inside a root pointing out of it,
// which passes every string comparison. A second, quieter failure is distinguishing "outside the sandbox"
// from "does not exist", which turns the endpoint into a probe for what is on the host.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func browseHandler(t *testing.T, roots ...string) *AdminCleanerHandler {
	t.Helper()
	handler := NewAdminCleanerHandler(t.TempDir(), "")
	handler.SourceRoots = func() []string { return roots }
	return handler
}

func browse(t *testing.T, h *AdminCleanerHandler, path string) (*httptest.ResponseRecorder, BrowseResponse) {
	t.Helper()
	url := "/api/v1/admin/browse"
	if path != "" {
		url += "?path=" + path
	}
	recorder := httptest.NewRecorder()
	h.HandleBrowse(recorder, httptest.NewRequest(http.MethodGet, url, nil))
	var page BrowseResponse
	_ = json.Unmarshal(recorder.Body.Bytes(), &page)
	return recorder, page
}

// tree builds: root/{docs/{a.pdf,b.md,notes.txt},images/,report.docx,.hidden,unsupported.bin}
//
// The root is RESOLVED before it is returned. Browse answers with resolved paths — it has to, because the
// containment check resolves symlinks — and on macOS t.TempDir() hands back /var/... for a directory that
// is really /private/var/.... A fixture that skipped this would compare two spellings of the same place.
func tree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	for _, dir := range []string{"docs", "images"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"docs/a.pdf", "docs/b.md", "docs/notes.txt", "report.docx", ".hidden", "unsupported.bin"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestBrowse_OpensOnTheRoots(t *testing.T) {
	root := tree(t)
	_, page := browse(t, browseHandler(t, root), "")
	if !page.OK || len(page.Entries) != 1 {
		t.Fatalf("browsing with no path = %+v, want the roots listed", page)
	}
	if !page.Entries[0].IsDir || page.Entries[0].Path != root {
		t.Errorf("the root entry is wrong: %+v", page.Entries[0])
	}
	// The roots travel with every response so the surface can always offer a way back.
	if len(page.Roots) != 1 {
		t.Errorf("roots = %v", page.Roots)
	}
	// At a root there is no "up" to offer.
	if page.Parent != "" {
		t.Errorf("Parent = %q at the root listing, want empty", page.Parent)
	}
}

func TestBrowse_ListsADirectoryUsefully(t *testing.T) {
	root := tree(t)
	_, page := browse(t, browseHandler(t, root), root)
	if !page.OK {
		t.Fatalf("listing a root failed: %s", page.Error)
	}
	names := make([]string, 0, len(page.Entries))
	supported := map[string]bool{}
	for _, entry := range page.Entries {
		names = append(names, entry.Name)
		supported[entry.Name] = entry.Supported
	}
	// Directories first, then files, each alphabetical — the order someone navigating expects.
	want := []string{"docs", "images", "report.docx", "unsupported.bin"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("entries = %v, want %v", names, want)
	}
	// Dotfiles are noise in a document picker.
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			t.Errorf("a dotfile was listed: %q", name)
		}
	}
	// A file the cleaner cannot read is SHOWN but marked unsupported — hiding it makes a directory look
	// empty for reasons the operator cannot see.
	if !supported["report.docx"] {
		t.Error("a .docx is not marked supported")
	}
	if supported["unsupported.bin"] {
		t.Error("a .bin is marked supported")
	}
	// A directory is never "supported" — it is not a document.
	for _, entry := range page.Entries {
		if entry.IsDir && entry.Supported {
			t.Errorf("directory %q marked supported", entry.Name)
		}
	}

	// A ROOT must offer no "up": the directory above it is outside the sandbox, and offering it would hand
	// the operator a link that is refused — or, with the check removed, one that escapes.
	if page.Parent != "" {
		t.Errorf("listing a root offered Parent = %q, which is outside the sandbox", page.Parent)
	}

	// Descending works, and offers a way back up.
	_, sub := browse(t, browseHandler(t, root), filepath.Join(root, "docs"))
	if !sub.OK || len(sub.Entries) != 3 {
		t.Fatalf("listing docs/ = %+v", sub)
	}
	if sub.Parent != root {
		t.Errorf("Parent = %q, want %q", sub.Parent, root)
	}
}

// TestBrowse_CannotEscapeTheSandbox. The lexical cases are the easy half; the symlink is the one that
// actually escapes a browser that only compares strings.
func TestBrowse_CannotEscapeTheSandbox(t *testing.T) {
	root := tree(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	handler := browseHandler(t, root)

	for _, attempt := range []string{
		outside,
		filepath.Join(root, ".."),
		root + "/../" + filepath.Base(outside),
		"/etc",
		"/",
	} {
		recorder, page := browse(t, handler, attempt)
		if page.OK || recorder.Code != http.StatusForbidden {
			t.Errorf("browsing %q = HTTP %d ok=%v, want it refused", attempt, recorder.Code, page.OK)
		}
	}

	// A sibling whose name has the root as a PREFIX. It must EXIST, or the containment check never runs —
	// the path is refused earlier for being unresolvable, and a prefix bug slips through untested. (It did:
	// the first version of this case used a non-existent sibling and the mutation went uncaught.)
	sibling := root + "-sibling"
	if err := os.Mkdir(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })
	if recorder, page := browse(t, handler, sibling); page.OK || recorder.Code != http.StatusForbidden {
		t.Errorf("a sibling sharing the root's prefix was listed: HTTP %d ok=%v", recorder.Code, page.OK)
	}

	// THE ONE THAT MATTERS: a symlink INSIDE the root pointing out of it. Every lexical check passes.
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	recorder, page := browse(t, handler, link)
	if page.OK {
		names := make([]string, 0, len(page.Entries))
		for _, entry := range page.Entries {
			names = append(names, entry.Name)
		}
		t.Fatalf("a symlink out of the root was followed, listing %v", names)
	}
	if recorder.Code != http.StatusForbidden {
		t.Errorf("the symlink escape = HTTP %d, want 403", recorder.Code)
	}
}

// TestBrowse_RefusalIsNotAnExistenceOracle: "outside the sandbox" and "does not exist" must be the same
// answer, or the endpoint reports what is on the host to someone browsing a documents share.
func TestBrowse_RefusalIsNotAnExistenceOracle(t *testing.T) {
	handler := browseHandler(t, tree(t))
	existsOutside := t.TempDir()
	absentOutside := filepath.Join(t.TempDir(), "definitely-not-here")

	recorderA, pageA := browse(t, handler, existsOutside)
	recorderB, pageB := browse(t, handler, absentOutside)
	if recorderA.Code != recorderB.Code {
		t.Errorf("existing-but-outside gave HTTP %d, absent gave %d — the difference reveals what exists",
			recorderA.Code, recorderB.Code)
	}
	if pageA.Error != pageB.Error {
		t.Errorf("the refusals differ:\n  exists:  %q\n  absent:  %q", pageA.Error, pageB.Error)
	}
	// A refusal must still say where browsing IS allowed, or the operator is stuck.
	if len(pageA.Roots) == 0 {
		t.Error("a refusal does not say where browsing may start")
	}
}

// TestBrowse_FollowsASymlinkedROOT. The root itself may be reached through a symlink (/Volumes on macOS,
// a convenience link to a share); resolving the target but not the root would refuse every listing inside it.
func TestBrowse_FollowsASymlinkedRoot(t *testing.T) {
	real := tree(t)
	link := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	handler := browseHandler(t, link)
	_, page := browse(t, handler, filepath.Join(link, "docs"))
	if !page.OK {
		t.Fatalf("listing inside a symlinked root was refused: %s", page.Error)
	}
	if len(page.Entries) != 3 {
		t.Errorf("entries = %d, want 3", len(page.Entries))
	}
}

// TestBrowse_CapsALargeDirectoryAndSaysSo: a share with tens of thousands of files must not stall the panel,
// and a capped listing must not look like a complete one.
func TestBrowse_CapsALargeDirectoryAndSaysSo(t *testing.T) {
	root := t.TempDir()
	for i := range maxBrowseEntries + 50 {
		if err := os.WriteFile(filepath.Join(root, "file"+itoaBrowse(i)+".md"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, page := browse(t, browseHandler(t, root), root)
	if !page.OK {
		t.Fatalf("listing failed: %s", page.Error)
	}
	if len(page.Entries) > maxBrowseEntries {
		t.Errorf("returned %d entries, over the cap of %d", len(page.Entries), maxBrowseEntries)
	}
	if !page.Truncated {
		t.Error("a capped listing did not say it was capped — it looks like a complete directory")
	}
}

func TestBrowse_RejectsNonGet(t *testing.T) {
	handler := browseHandler(t, t.TempDir())
	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPut} {
		recorder := httptest.NewRecorder()
		handler.HandleBrowse(recorder, httptest.NewRequest(method, "/browse", nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = HTTP %d, want 405", method, recorder.Code)
		}
	}
}

// TestBrowse_AFileIsNotADirectory: picking a file and then trying to list it must fail clearly.
func TestBrowse_AFileIsNotADirectory(t *testing.T) {
	root := tree(t)
	recorder, page := browse(t, browseHandler(t, root), filepath.Join(root, "report.docx"))
	if page.OK {
		t.Fatal("a file was listed as a directory")
	}
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("HTTP %d, want 400 — it is inside the sandbox, just not a directory", recorder.Code)
	}
	if !strings.Contains(page.Error, "not a directory") {
		t.Errorf("error = %q, want it to say why", page.Error)
	}
}

func itoaBrowse(n int) string {
	if n == 0 {
		return "0"
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	return out
}

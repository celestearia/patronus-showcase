// Package api — Admin filesystem browser.
//
// BUSINESS PURPOSE: the cleaner's Document and Batch forms took a typed path. Typing a path into a web form
// is how you discover, three attempts later, that the directory is called "Documents" and not "documents" —
// and a browser's own file picker cannot help, because it hands back a file from the OPERATOR's machine
// while the cleaner reads the GATEWAY's filesystem. On a loopback deployment those are the same disk, but
// the browser still refuses to disclose a path. So the gateway browses its own filesystem and the surface
// navigates that.
//
// IT IS CONFINED TO THE CONFIGURED SOURCE ROOTS. The admin already holds a PTY on this host, so this is not
// a privilege boundary and does not pretend to be one — it is there so a mistyped parameter cannot turn the
// panel into a filesystem walker, and so what an operator can pick matches what the cleaner will accept.
// A path outside the roots and a path that does not exist return the SAME refusal, so the endpoint is not a
// probe for what exists elsewhere on the host.
//
// CRITICALITY: MED — it reads directory listings, never file contents.
package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// maxBrowseEntries caps one listing. A documents share can hold tens of thousands of files, and sending
// them all would stall the panel and the gateway for a listing nobody can read anyway.
const maxBrowseEntries = 500

// BrowseEntry is one file or directory.
type BrowseEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
	// Supported marks a file the cleaner can actually read, so the surface can show the rest greyed rather
	// than hiding them — a directory that looks empty because everything was filtered is confusing.
	Supported bool `json:"supported"`
}

// BrowseResponse is one directory listing.
type BrowseResponse struct {
	OK bool `json:"ok"`
	// Path is the directory listed; Parent is "" when it is a root, so the surface knows not to offer "up".
	Path    string        `json:"path"`
	Parent  string        `json:"parent"`
	Entries []BrowseEntry `json:"entries"`
	// Roots is where browsing may start. Returned with every listing so the surface can offer them without
	// a second request, and so a refused path can still show the operator where they may go.
	Roots []string `json:"roots"`
	// Truncated says the listing was capped, so the surface says so rather than implying the directory is
	// smaller than it is.
	Truncated bool   `json:"truncated"`
	Error     string `json:"error,omitempty"`
}

// HandleBrowse handles GET /api/v1/admin/browse?path=…
//
// With no path it returns the roots themselves, so the surface opens on something useful rather than
// requiring the operator to already know where to start.
func (h *AdminCleanerHandler) HandleBrowse(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.browse")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	roots := h.sourceRoots()
	requested := strings.TrimSpace(r.URL.Query().Get("path"))

	if requested == "" {
		// The roots themselves, as a listing: each one is an entry you can descend into.
		entries := make([]BrowseEntry, 0, len(roots))
		for _, root := range roots {
			resolved, err := filepath.Abs(root)
			if err != nil {
				continue
			}
			info, statErr := os.Stat(resolved)
			entries = append(entries, BrowseEntry{
				Name: root, Path: resolved, IsDir: statErr == nil && info.IsDir(),
			})
		}
		_ = json.NewEncoder(w).Encode(BrowseResponse{OK: true, Path: "", Entries: entries, Roots: roots})
		return
	}

	resolved, ok := resolveInsideRoots(requested, roots)
	if !ok {
		// The SAME answer for "outside the sandbox" and "does not exist": distinguishing them would make
		// this a probe for what exists elsewhere on the host.
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(BrowseResponse{
			OK: false, Roots: roots,
			Error: "That location is not inside a configured source root.",
		})
		return
	}

	handle, err := os.Open(resolved)
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(BrowseResponse{
			OK: false, Roots: roots,
			Error: "That location is not inside a configured source root.",
		})
		return
	}
	defer handle.Close()

	// One extra is read so "truncated" is a fact rather than a guess at exactly the cap.
	//
	// NOTE, because it is worth knowing: the read limit is a RESOURCE guard, not a behavioural one. Reading
	// the whole directory and slicing afterwards produces byte-identical output — mutation-verified — so no
	// test can distinguish them. What it buys is not walking 100,000 entries of a documents share to return
	// 500, which matters to the gateway and not to the response.
	raw, err := handle.Readdirnames(maxBrowseEntries + 1)
	if err != nil && len(raw) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(BrowseResponse{
			OK: false, Roots: roots, Path: resolved,
			Error: "That is not a directory, or it could not be read.",
		})
		return
	}
	truncated := len(raw) > maxBrowseEntries
	if truncated {
		raw = raw[:maxBrowseEntries]
	}

	entries := make([]BrowseEntry, 0, len(raw))
	for _, name := range raw {
		if strings.HasPrefix(name, ".") {
			continue // dotfiles are noise in a document picker
		}
		full := filepath.Join(resolved, name)
		info, statErr := os.Stat(full)
		if statErr != nil {
			continue // a broken symlink or a file removed mid-listing costs one entry, not the listing
		}
		entries = append(entries, BrowseEntry{
			Name: name, Path: full, IsDir: info.IsDir(), Size: info.Size(),
			Supported: !info.IsDir() && AllowedExtensions[strings.ToLower(filepath.Ext(name))],
		})
	}
	// Directories first, then by name: the order someone navigating expects.
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	_ = json.NewEncoder(w).Encode(BrowseResponse{
		OK: true, Path: resolved, Parent: parentInsideRoots(resolved, roots),
		Entries: entries, Roots: roots, Truncated: truncated,
	})
}

// resolveInsideRoots turns a requested path into an absolute one, and reports whether it is inside a root.
//
// SYMLINKS ARE RESOLVED BEFORE THE CHECK. Without that, a symlink inside a root pointing at /etc would list
// /etc while passing a purely lexical containment test — the classic way a sandboxed browser is escaped.
func resolveInsideRoots(requested string, roots []string) (string, bool) {
	absolute, err := filepath.Abs(strings.TrimSpace(requested))
	if err != nil {
		return "", false
	}
	// EvalSymlinks needs the path to exist; a path that does not is refused anyway, so a failure here is
	// simply "no".
	real, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", false
	}
	for _, root := range roots {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		// The ROOT is resolved too: a root reached through a symlink would otherwise never match the
		// resolved target, and every listing inside it would be refused.
		if rootReal, err := filepath.EvalSymlinks(rootAbs); err == nil {
			rootAbs = rootReal
		}
		if real == rootAbs || strings.HasPrefix(real, rootAbs+string(filepath.Separator)) {
			return real, true
		}
	}
	return "", false
}

// parentInsideRoots returns the directory above, or "" when the current directory IS a root — so the
// surface does not offer an "up" that would be refused.
func parentInsideRoots(current string, roots []string) string {
	parent := filepath.Dir(current)
	if parent == current {
		return ""
	}
	if _, ok := resolveInsideRoots(parent, roots); !ok {
		return ""
	}
	return parent
}

// Uploading documents from the operator's machine into a registered source directory.
//
// BUSINESS PURPOSE: every cleaner operation until now took a PATH ON THE GATEWAY HOST — parse a file, clean a
// directory, fetch a case. That works when the operator is sitting at the gateway, and not at all otherwise:
// a document on their laptop had to reach a source root by some means outside Patronus (scp, a mounted share,
// the PTY shell) before the cleaner could see it. This closes that gap: the browser hands the bytes to the
// gateway, which writes them into a directory the operator has already registered as a source.
//
// CRITICALITY: HIGH - it is the only route that writes operator-supplied BYTES to the filesystem. Every other
// cleaner route names a file the gateway already had.
//
// WHY IT IS SAFE TO ADD, stated plainly: this surface already hosts a PTY shell, so an elevated operator can
// write anywhere the gateway process can. Upload grants no new authority. The guards below are therefore not
// about privilege — they are about keeping an ACCIDENT (a filename with a separator, a 4 GB video, a file
// that silently replaces a corpus source) from being indistinguishable from an intention.
//
// DEPENDENCIES: AllowedExtensions and pathInRoots — the SAME allowlist and containment the parse route uses,
// deliberately shared rather than copied, because two allowlists for "what may enter the corpus" is how one
// of them ends up wider than the other.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"patronus/pkg/fsprobe"

	"patronus/pkg/audit"
	"patronus/pkg/httpx"
)

// Upload bounds. A browser will happily stream until something stops it, so something has to.
const (
	// uploadFormField is the multipart field name for the files themselves.
	uploadFormField = "file"
	// uploadDestinationField names the registered source directory to write into.
	uploadDestinationField = "destination"
)

// Upload bounds. VARS, not consts, only so the tests can lower them: proving the request-level caps hold by
// actually sending 256 MiB is not a unit test, and a limit no test exercises is a comment. Nothing in
// production writes to these.
var (
	// maxUploadFileBytes caps one file. The largest thing a real corpus source has been is a scanned manual;
	// 64 MiB is several times that and still small enough that a mistake is cheap to undo.
	maxUploadFileBytes int64 = 64 << 20
	// maxUploadTotalBytes caps the whole request, so twenty files cannot each be legal while the batch is not.
	maxUploadTotalBytes int64 = 256 << 20
	// maxUploadFiles caps the count, so a thousand tiny files cannot hold a request handler open.
	maxUploadFiles = 25
)

// ErrUploadNoDestination is returned when no destination was supplied and no registered source location
// exists on this machine to default to.
var ErrUploadNoDestination = errors.New("no usable destination: none supplied, and none of the registered " +
	"source locations exists on this machine")

// UploadedFile is one file's outcome. A partial success is the normal case for a multi-file upload — one
// unsupported extension must not discard the nineteen good files — so every file reports for itself.
type UploadedFile struct {
	Name string `json:"name"` // the sanitised name, as written
	// Saved is false when Reason explains why. The two are never both empty: a file either landed or did not.
	Saved  bool   `json:"saved"`
	Bytes  int64  `json:"bytes"`
	Path   string `json:"path,omitempty"` // absolute, as written — the operator's next step needs it
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// UploadResponse reports where the files went and how each one fared.
type UploadResponse struct {
	OK          bool           `json:"ok"`
	Destination string         `json:"destination"` // absolute, as resolved
	Files       []UploadedFile `json:"files"`
	Saved       int            `json:"saved"`
	Refused     int            `json:"refused"`
	Error       string         `json:"error,omitempty"`
}

// HandleUpload handles POST /api/v1/admin/cleaner/upload (multipart/form-data).
//
// The destination must be a directory already registered as a source location. An operator cannot name an
// arbitrary path here: this route's whole job is to put bytes where the cleaner will later read them, and a
// free-text destination would make it a general-purpose file-writing endpoint instead.
func (h *AdminCleanerHandler) HandleUpload(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.cleaner.upload")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Bound the request BEFORE parsing it. ParseMultipartForm spools to disk past its memory budget, so an
	// unbounded body is a disk-filling request, not merely a large one.
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadTotalBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		h.refuseUpload(w, http.StatusBadRequest, "",
			fmt.Sprintf("Could not read the upload (limit %s per request): %v", fsprobe.HumanBytes(maxUploadTotalBytes), err))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll() // the spooled temp files are ours to clean up
		}
	}()

	destination, err := h.resolveUploadDestination(r.FormValue(uploadDestinationField))
	if err != nil {
		h.refuseUpload(w, http.StatusForbidden, "", err.Error())
		return
	}

	parts := r.MultipartForm.File[uploadFormField]
	if len(parts) == 0 {
		h.refuseUpload(w, http.StatusBadRequest, destination,
			"No files in the request: attach them as the '"+uploadFormField+"' field.")
		return
	}
	if len(parts) > maxUploadFiles {
		h.refuseUpload(w, http.StatusBadRequest, destination,
			fmt.Sprintf("Too many files: %d, limit %d per request.", len(parts), maxUploadFiles))
		return
	}

	response := UploadResponse{OK: true, Destination: destination, Files: make([]UploadedFile, 0, len(parts))}
	for _, part := range parts {
		outcome := h.saveUpload(destination, part.Filename, part.Size, func() (io.ReadCloser, error) {
			return part.Open()
		})
		if outcome.Saved {
			response.Saved++
		} else {
			response.Refused++
		}
		response.Files = append(response.Files, outcome)
		audit.Record(audit.Event{
			Action:    "admin.cleaner.upload",
			Actor:     auditActor(r),
			Outcome:   auditOutcome(outcome.Saved),
			Reason:    outcome.Reason,
			RequestID: httpx.RequestID(r),
		})
	}
	_ = json.NewEncoder(w).Encode(response)
}

// auditOutcome keeps the audit vocabulary closed — the event stream admits enum tokens, not prose.
func auditOutcome(saved bool) string {
	if saved {
		return "ok"
	}
	return "denied"
}

// resolveUploadDestination picks the directory to write into and proves it is one the operator registered.
func (h *AdminCleanerHandler) resolveUploadDestination(requested string) (string, error) {
	roots := h.sourceRoots()
	requested = strings.TrimSpace(requested)
	if requested == "" {
		// Default to the first root that is actually a DIRECTORY ON THIS MACHINE, not simply the first in the
		// list. sourceRoots() never returns empty — an unconfigured gateway falls back to six compiled roots,
		// and three of those ("mnt", "volumes", "/mnt") exist only on deployments that mount a file server. So
		// "the first root" is a coin flip that lands on a missing path on a normal install, and the operator
		// would read "cannot be read" where the truth is "I defaulted to a directory you do not have".
		//
		// Writing to the working directory instead is never the answer: it would put documents somewhere the
		// cleaner does not read, so the upload would report success and feed nothing.
		usable := ""
		for _, root := range roots {
			absolute, err := filepath.Abs(root)
			if err != nil {
				continue
			}
			if info, err := os.Stat(absolute); err == nil && info.IsDir() {
				usable = root
				break
			}
		}
		if usable == "" {
			return "", fmt.Errorf("%w (tried: %s)", ErrUploadNoDestination, strings.Join(roots, ", "))
		}
		requested = usable
	}
	if !pathInRoots(filepath.Clean(requested), roots) {
		return "", fmt.Errorf("%q is not a registered source location. Register it under Storage first, "+
			"so the cleaner will actually read what is uploaded", requested)
	}
	absolute, err := filepath.Abs(requested)
	if err != nil {
		return "", fmt.Errorf("could not resolve %q", requested)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("the destination %s cannot be read: %v", absolute, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("the destination %s is a file, not a directory", absolute)
	}
	// The check above is LEXICAL, so a symlink inside a root that points outside it passes it. Resolve the
	// link and prove containment on the real path — the same rule the browse route applies — and write to
	// that real path, so what was checked is what is written.
	real, ok := resolveInsideRoots(absolute, roots)
	if !ok {
		return "", fmt.Errorf("%q resolves outside every registered source location", requested)
	}
	return real, nil
}

// uploadFileName reduces a client-supplied filename to the only part of it this route trusts — its base name
// — and refuses what must not become a file. It returns the accepted name, or a refusal whose Reason is set.
//
// WHY THIS IS A SEPARATE FUNCTION. Go's mime/multipart already applies filepath.Base to FileHeader.Filename
// (hardened years ago against exactly this), so removing the sanitising here changes NOTHING observable
// through an HTTP request — a mutation that deleted it left the whole suite green. Defence in depth that no
// test can see is indistinguishable from defence that is not there, so the guard lives where it can be called
// directly with the inputs the stdlib would never hand it.
func uploadFileName(rawName string) (string, UploadedFile) {
	// filepath.Base IS the guarantee: it returns the last element after stripping trailing separators, so no
	// separator and no parent reference can survive it. Measured over the hostile set, wrapping it in
	// filepath.Clean first changed the outcome only for inputs both forms refuse anyway, so the extra call
	// bought nothing and is gone.
	name := filepath.Base(strings.TrimSpace(rawName))
	switch {
	case name == "" || name == "." || name == string(filepath.Separator):
		return "", UploadedFile{Name: rawName, Reason: "unnamed", Detail: "the file arrived with no usable name"}
	case name == "..":
		return "", UploadedFile{Name: rawName, Reason: "unnamed", Detail: "the file name resolved to a directory"}
	case strings.ContainsAny(name, `/\`):
		// Unreachable after Base on either separator convention, and asserted anyway: this is the property the
		// whole function exists to guarantee, and it should fail loudly rather than silently stop holding.
		return "", UploadedFile{Name: rawName, Reason: "unnamed",
			Detail: "the file name still contains a path separator after sanitising"}
	case strings.HasPrefix(name, "."):
		return "", UploadedFile{Name: name, Reason: "hidden_name",
			Detail: "names beginning with a dot are refused: a dotfile in a source directory is invisible " +
				"in the place an operator would look for it"}
	}
	if extension := strings.ToLower(filepath.Ext(name)); !AllowedExtensions[extension] {
		return "", UploadedFile{Name: name, Reason: "unsupported_type",
			Detail: fmt.Sprintf("%q is not a document type the cleaner reads (allowed: %s)",
				extension, strings.Join(allowedExtensionList(), ", "))}
	}
	return name, UploadedFile{}
}

// saveUpload validates one file and writes it, returning its outcome rather than an error: one refusal must
// not abandon the rest of the batch.
func (h *AdminCleanerHandler) saveUpload(destination, rawName string, declared int64,
	open func() (io.ReadCloser, error)) UploadedFile {

	name, refusal := uploadFileName(rawName)
	if refusal.Reason != "" {
		return refusal
	}
	if declared > maxUploadFileBytes {
		return UploadedFile{Name: name, Bytes: declared, Reason: "too_large",
			Detail: fmt.Sprintf("%s exceeds the %s per-file limit", fsprobe.HumanBytes(declared), fsprobe.HumanBytes(maxUploadFileBytes))}
	}

	target := filepath.Join(destination, name)
	// NEVER overwrite. A source directory feeds the corpus, and silently replacing a document an operator
	// cleaned last week is destructive in a way no response field can undo.
	if _, err := os.Stat(target); err == nil {
		return UploadedFile{Name: name, Reason: "exists",
			Detail: "a file of that name is already there; rename it or remove the existing one first"}
	} else if !errors.Is(err, os.ErrNotExist) {
		return UploadedFile{Name: name, Reason: "unreadable_destination", Detail: err.Error()}
	}

	source, err := open()
	if err != nil {
		return UploadedFile{Name: name, Reason: "unreadable_upload", Detail: err.Error()}
	}
	defer source.Close()

	// Write to a temp file in the SAME directory and rename. A half-written document in a source directory is
	// worse than no document: the next ingest reads it and the corpus gains a truncated page nobody notices.
	temp, err := os.CreateTemp(destination, ".patronus-upload-*")
	if err != nil {
		return UploadedFile{Name: name, Reason: "not_writable", Detail: err.Error()}
	}
	tempName := temp.Name()
	// ONE cleanup path. Four `return`s each remembering to os.Remove is four chances to forget, and a source
	// directory littered with .patronus-upload-* is a directory the next ingest reads. The temp file is removed
	// unless the rename claimed it, so a new failure branch cannot leak one by omission.
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tempName)
		}
	}()

	written, copyErr := io.Copy(temp, io.LimitReader(source, maxUploadFileBytes+1))
	closeErr := temp.Close()
	switch {
	case copyErr != nil:
		return UploadedFile{Name: name, Reason: "write_failed", Detail: copyErr.Error()}
	case closeErr != nil:
		return UploadedFile{Name: name, Reason: "write_failed", Detail: closeErr.Error()}
	case written > maxUploadFileBytes:
		// The declared size can lie, so the limit is enforced on what actually arrived too.
		return UploadedFile{Name: name, Bytes: written, Reason: "too_large",
			Detail: fmt.Sprintf("the stream exceeded the %s per-file limit", fsprobe.HumanBytes(maxUploadFileBytes))}
	}
	// committed is derived FROM the rename, not set near it: a `committed = true` placed one line early leaks
	// the temp file on every failed rename, and reads like correct code.
	renameErr := os.Rename(tempName, target)
	committed = renameErr == nil
	if renameErr != nil {
		return UploadedFile{Name: name, Reason: "not_writable", Detail: renameErr.Error()}
	}
	return UploadedFile{Name: name, Saved: true, Bytes: written, Path: target}
}

// refuseUpload answers a whole-request failure. Per-file refusals ride in the response body instead.
func (h *AdminCleanerHandler) refuseUpload(w http.ResponseWriter, status int, destination, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(UploadResponse{OK: false, Destination: destination, Error: message})
}

// allowedExtensionList renders the shared allowlist for an operator-facing message, so the sentence cannot
// drift from the map the way the parse route's hardcoded "pdf, docx, xlsx, pptx, png, jpg, txt" did.
func allowedExtensionList() []string {
	extensions := make([]string, 0, len(AllowedExtensions))
	for extension := range AllowedExtensions {
		extensions = append(extensions, strings.TrimPrefix(extension, "."))
	}
	sort.Strings(extensions)
	return extensions
}

// Package api — Admin storage endpoint: where documents come from, and where files are kept.
//
// BUSINESS PURPOSE: the source roots were a compiled-in list of six, and the output directory came from the
// environment. This makes both administered, allows several sources, and — because a path may be a mounted
// network share — says what each location ACTUALLY is.
//
// THE WARNING IS MEASURED AND PER-LOCATION, WHICH MATTERS BECAUSE THE OBVIOUS WARNING IS WRONG HERE.
// "Remote storage slows retrieval" is the natural thing to say, and for this gateway it is false: the corpus
// is read ONCE at boot (rag.LoadSnapshotWithModel closes the file and keeps the rows in memory) and nothing
// reads it again while answering. Verified by grep: the only other opener is the admin verifier. So a corpus
// on a share slows STARTUP, not answers. Where latency really lands is the gateway's own database, which is
// read and written continuously, and the document roots during a clean or an ingest. Each location therefore
// carries its own consequence rather than one borrowed sentence.
//
// CRITICALITY: MED — it directs where the cleaner reads and writes. The admin already holds a PTY on this
// host, so this widens no boundary that was not already open; it makes the choice visible and measured.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"patronus/pkg/fsprobe"
	"patronus/pkg/storage"
)

// StoragePathStore is the persistence this endpoint needs.
type StoragePathStore interface {
	StoragePaths(ctx context.Context) ([]storage.StoragePath, error)
	AddStoragePath(ctx context.Context, entry storage.StoragePath) error
	RemoveStoragePath(ctx context.Context, id string) (bool, error)
}

// AdminStorageHandler serves the configured locations with a live measurement of each.
type AdminStorageHandler struct {
	store StoragePathStore
	// defaultSources are the compiled-in roots, used while an operator has configured none. They are shown
	// as defaults rather than silently merged, so the surface never implies someone chose them.
	defaultSources []string
	defaultOutput  string
	corpusRoot     string
	gatewayDB      string
}

// NewAdminStorageHandler builds the handler. A nil store makes the mutating routes fail closed.
func NewAdminStorageHandler(store StoragePathStore, defaultSources []string, defaultOutput, corpusRoot, gatewayDB string) *AdminStorageHandler {
	return &AdminStorageHandler{
		store: store, defaultSources: defaultSources, defaultOutput: defaultOutput,
		corpusRoot: corpusRoot, gatewayDB: gatewayDB,
	}
}

// LocationView is one storage location with what was measured about it.
type LocationView struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // source | output | corpus | gateway_db
	Path  string `json:"path"`
	Label string `json:"label"`
	// Configured is false for a compiled-in default nobody chose. The surface must not present a default as
	// a decision, or an operator cannot tell what they are responsible for.
	Configured bool `json:"configured"`
	// Removable is false for the locations that are not rows — the defaults, the corpus root and the
	// gateway's own database — so the surface does not offer an action that would do nothing.
	Removable bool `json:"removable"`

	Resolved      string `json:"resolved"`
	Exists        bool   `json:"exists"`
	Writable      bool   `json:"writable"`
	FSType        string `json:"fs_type"`
	Remote        bool   `json:"remote"`
	RemoteKnown   bool   `json:"remote_known"`
	LatencyMicros int64  `json:"latency_micros"`
	Reason        string `json:"reason"`
	Detail        string `json:"detail"`

	// Consequence is what being on a network filesystem means FOR THIS LOCATION — empty when it is local or
	// when the platform could not tell.
	Consequence string `json:"consequence"`
}

// StorageResponse is every location the gateway reads or writes.
type StorageResponse struct {
	OK        bool           `json:"ok"`
	Locations []LocationView `json:"locations"`
	// Note states what "somewhere else" can mean here, because the surface offers a free-text path and an
	// operator could reasonably expect to type an S3 URL into it.
	Note string `json:"note"`
}

const storageNote = "A location may be any path this machine can reach, including a mounted network share " +
	"(NFS, SMB, AFP, sshfs). Patronus reads and writes through the filesystem — there is no object-storage " +
	"client, and the corpus could not use one anyway because it is a SQLite file and needs real file locking."

// consequenceOf says what a network filesystem costs FOR THIS KIND of location. Separate sentences because
// the costs genuinely differ, and one borrowed warning would be wrong for three of the four.
func consequenceOf(kind string) string {
	switch kind {
	case "corpus":
		return "On a network share this slows STARTUP, not answers: the corpus is read once at boot and held " +
			"in memory, so retrieval never touches the file again. Expect a slower restart after a refresh."
	case "gateway_db":
		return "This database is read and written continuously — chats, settings, the registries. On a network " +
			"share expect latency on every request, and SQLite's file locking is not reliable over NFS or SMB. " +
			"Keeping it on local disk is strongly advised."
	case "source":
		return "Documents are read from here during a clean or an ingest, so a slow share makes those slower " +
			"roughly in proportion to how many files are read. Answering is unaffected."
	case "output":
		return "Cleaned files are written here during a clean. A slow share makes cleaning slower; answering is " +
			"unaffected, because what the gateway answers from is the corpus."
	case "remote":
		return "Documents are fetched over the network during a clean, so a slow or unreachable host makes " +
			"cleaning slower or fails it. Answering is unaffected. The credential is read from the environment " +
			"at the moment of the fetch and is never stored by Patronus."
	}
	return ""
}

// HandleStorage handles GET /api/v1/admin/storage.
func (h *AdminStorageHandler) HandleStorage(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.storage")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	configured := []storage.StoragePath{}
	if h.store != nil {
		rows, err := h.store.StoragePaths(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Could not read the storage locations"})
			return
		}
		configured = rows
	}

	locations := []LocationView{}
	sources, output := 0, 0
	for _, entry := range configured {
		switch entry.Kind {
		case storage.StorageKindSource:
			sources++
			locations = append(locations, h.measure(entry.ID, "source", entry.Path, entry.Label, true, true))
		case storage.StorageKindOutput:
			output++
			locations = append(locations, h.measure(entry.ID, "output", entry.Path, entry.Label, true, true))
		case storage.StorageKindRemote:
			locations = append(locations, h.remoteView(entry))
		}
	}
	// Compiled-in defaults fill in only while nothing is configured, and are marked as defaults.
	if sources == 0 {
		for _, path := range h.defaultSources {
			locations = append(locations, h.measure("default:"+path, "source", path, "shipped default", false, false))
		}
	}
	if output == 0 && strings.TrimSpace(h.defaultOutput) != "" {
		locations = append(locations, h.measure("default:output", "output", h.defaultOutput, "shipped default", false, false))
	}
	// The two locations that are settings rather than rows.
	locations = append(locations,
		h.measure("corpus-root", "corpus", h.corpusRoot, "where corpora live", true, false),
		h.measure("gateway-db", "gateway_db", h.gatewayDB, "the gateway's own database", true, false),
	)
	_ = json.NewEncoder(w).Encode(StorageResponse{OK: true, Locations: locations, Note: storageNote})
}

// measure probes one location and attaches the consequence of it being remote.
//
// A SOURCE is measured read-only: Patronus only reads documents from it, and failing an operator's
// read-only document share — or writing a probe file into it — would both be wrong.
func (h *AdminStorageHandler) measure(id, kind, path, label string, configured, removable bool) LocationView {
	// Three shapes, three probes. A SOURCE is read-only (Patronus only reads documents from it, and write-
	// probing someone's share would both litter it and fail a read-only mount). The GATEWAY DATABASE is a
	// FILE, not a directory — measuring it as one reported "not_a_directory", which is true and useless.
	var probe fsprobe.Result
	switch kind {
	case "source":
		probe = fsprobe.MeasureReadOnly(path)
	case "gateway_db":
		probe = fsprobe.MeasureFile(path)
	default:
		probe = fsprobe.Measure(path)
	}
	view := LocationView{
		ID: id, Kind: kind, Path: path, Label: label,
		Configured: configured, Removable: removable,
		Resolved: probe.Resolved, Exists: probe.Exists, Writable: probe.Writable,
		FSType: probe.FSType, Remote: probe.Remote, RemoteKnown: probe.RemoteKnown,
		LatencyMicros: probe.Latency.Microseconds(),
		Reason:        probe.Reason, Detail: probe.Detail,
	}
	if warnAbout(probe.Remote, probe.RemoteKnown) {
		view.Consequence = consequenceOf(kind)
	}
	return view
}

// warnAbout decides whether a location gets the network-storage consequence.
//
// Extracted so it can be tested: on the platforms we ship, the filesystem is ALWAYS identified, which makes
// the not-known branch unreachable from a real measurement and therefore unverifiable in place. Found by
// mutation — a version that warned on an unidentified filesystem passed every test.
//
// It warns only on a MEASURED remote. A guess is worse than silence here: warning about a filesystem nobody
// could identify teaches an operator to ignore the warning, and it is the same mistake as a green pip that
// cannot go red, pointed the other way.
func warnAbout(remote, known bool) bool { return known && remote }

// remoteView renders a remote location. It is NOT filesystem-probed: there is nothing to stat, and a
// reachability check would send a request — with a credential attached — every time the page is opened.
// What the operator needs here is whether the credential they referenced is present, which is answered
// without reading its value.
func (h *AdminStorageHandler) remoteView(entry storage.StoragePath) LocationView {
	state := credentialState(entry.CredentialEnv)
	detail := "fetched over https · no credential"
	reason := "ok"
	switch state {
	case "configured":
		detail = "fetched over https · credential from $" + entry.CredentialEnv
	case "not configured":
		// A referenced variable that is unset is a real problem and must not read as healthy: the fetch
		// will go out unauthenticated and fail at the far end, where the reason is much less clear.
		detail = "credential $" + entry.CredentialEnv + " is referenced but not set in the gateway's environment"
		reason = "credential_missing"
	}
	return LocationView{
		ID: entry.ID, Kind: "remote", Path: entry.Path, Label: entry.Label,
		Configured: true, Removable: true,
		Resolved: entry.Path, Exists: true,
		// Remote is true by definition here, and known: it is a URL, not a filesystem.
		Remote: true, RemoteKnown: true,
		Reason: reason, Detail: detail,
		Consequence: consequenceOf("remote"),
	}
}

// StorageAddRequest adds or replaces a location.
type StorageAddRequest struct {
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Label string `json:"label,omitempty"`
	// CredentialEnv names an environment variable holding the token for a remote location. THE NAME, not
	// the token: a secret posted here would be written to the database and echoed back by every later read.
	CredentialEnv string `json:"credential_env,omitempty"`
}

// validateStorageLocation refuses path shapes that cannot work, BEFORE they are stored.
//
// WHY THIS EXISTS: every URL an operator might reasonably type was accepted and quietly mangled into a
// local path — "smb://fileserver/docs" became "<working dir>/smb:/fileserver/docs" and reported "missing".
// Missing is exactly what an unmounted share reports, so the operator would wait for a reconnection that
// could never help. Measured by typing all eight shapes at the real endpoint.
//
// Patronus reaches storage through the filesystem, so a network location has to be MOUNTED and named by its
// mount point. The refusals therefore say how to mount it rather than just saying no.
func validateStorageLocation(kind, path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errStorage("A path is required.")
	}
	// A URL scheme. The advice differs by FAMILY: a share can be mounted, an object store cannot be mounted
	// the same way, and telling someone to run mount_smbfs against an S3 bucket is advice that cannot work.
	// (It did: the first version of this refusal suggested exactly that.)
	if scheme, rest, found := strings.Cut(trimmed, "://"); found && scheme != "" && !strings.ContainsAny(scheme, `/\`) {
		host := firstSegment(rest)
		switch strings.ToLower(scheme) {
		case "s3", "gs", "gcs", "azure", "az", "b2", "r2", "swift":
			return errStorage(fmt.Sprintf(
				"%q is object storage, which Patronus cannot address directly — it reads and writes through the "+
					"filesystem. A FUSE mount (rclone mount, goofys) can expose a bucket as a directory, and a "+
					"document SOURCE would work that way. The corpus and the gateway database would NOT: they are "+
					"SQLite files and need real file locking, which object storage does not provide.", trimmed))
		case "https":
			// Legal for a REMOTE location, which is fetched rather than opened. Illegal as a path, because
			// the filesystem cannot open it.
			if kind == storage.StorageKindRemote {
				return nil
			}
			return errStorage(fmt.Sprintf(
				"%q is a web address, not a filesystem path. Add it as a REMOTE location to fetch documents "+
					"from it, or mount a WebDAV share and give the mount point instead.", trimmed))
		case "http":
			// Plain http carries the credential in clear text to a host we cannot authenticate.
			return errStorage(fmt.Sprintf(
				"%q is not encrypted. A remote location must be https, because an auth token would otherwise "+
					"cross the network in clear text.", trimmed))
		default:
			return errStorage(fmt.Sprintf(
				"%q is a URL, and Patronus reaches storage through the filesystem. Mount the share first and give "+
					"its mount point instead — for example `mount_smbfs //user@%s /Volumes/share` on macOS, or "+
					"`mount -t cifs //%s /mnt/share` on Linux, then enter /Volumes/share or /mnt/share.",
				trimmed, host, host))
		}
	}
	// A Windows UNC path. POSIX has no notion of it, and filepath would treat the backslashes as part of a
	// filename — producing a directory literally called `\server\share`.
	if strings.HasPrefix(trimmed, `\`) {
		return errStorage(fmt.Sprintf(
			"%q is a Windows UNC path, which this host cannot open directly. Mount it and give the mount point "+
				"instead — for example /Volumes/share on macOS or /mnt/share on Linux.", trimmed))
	}
	// A relative path resolves against wherever the gateway was started, which is not something an operator
	// can see from here — and it silently changes meaning if the gateway is ever launched from elsewhere.
	if kind == storage.StorageKindRemote {
		return errStorage(fmt.Sprintf(
			"%q is not a URL. A remote location is fetched over https — give the full address, for example "+
				"https://acme.sharepoint.com/sites/support/Documents.", trimmed))
	}
	if !filepath.IsAbs(trimmed) {
		return errStorage(fmt.Sprintf(
			"%q is a relative path, so where it points depends on where the gateway was started. Give the full "+
				"path, beginning with /.", trimmed))
	}
	return nil
}

// firstSegment is the host part of a URL remainder, for the example mount command.
func firstSegment(rest string) string {
	if host, _, found := strings.Cut(rest, "/"); found {
		return host
	}
	if rest == "" {
		return "server/share"
	}
	return rest
}

type storageError struct{ msg string }

func (e *storageError) Error() string { return e.msg }

func errStorage(msg string) error { return &storageError{msg: msg} }

// HandleAdd handles POST /api/v1/admin/storage/add.
func (h *AdminStorageHandler) HandleAdd(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.storage.add")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.store == nil {
		writeStorageError(w, http.StatusServiceUnavailable, "Storage configuration unavailable")
		return
	}
	var request StorageAddRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeStorageError(w, http.StatusBadRequest, "Invalid JSON request body")
		return
	}
	request.Kind = strings.TrimSpace(request.Kind)
	request.Path = strings.TrimSpace(request.Path)
	switch request.Kind {
	case storage.StorageKindSource, storage.StorageKindOutput, storage.StorageKindRemote:
	default:
		writeStorageError(w, http.StatusBadRequest, "A location is a source, a remote source, or the output.")
		return
	}
	// Shape first: a URL or a UNC path cannot work at all, and accepting one would store a location that
	// reports "missing" forever while looking exactly like an unmounted share.
	if err := validateStorageLocation(request.Kind, request.Path); err != nil {
		writeStorageError(w, http.StatusBadRequest, err.Error())
		return
	}

	// A path that cannot be used is REFUSED HERE, where the reason can be explained, rather than at the
	// moment a clean fails. An UNREACHABLE path is the one exception: a share that is not mounted right now
	// is still the place the operator meant, and making them re-add it after every reboot would be worse.
	// Measured the SAME WAY the listing will measure it, or the message an operator reads when adding
	// describes a different check from the one shown a second later. A source is read-only.
	if request.Kind == storage.StorageKindRemote {
		if err := validateCredentialEnv(request.CredentialEnv); err != nil {
			writeStorageError(w, http.StatusBadRequest, err.Error())
			return
		}
		entry := storage.StoragePath{
			ID: storageID(request.Kind, request.Path), Kind: request.Kind,
			Path: request.Path, Label: request.Label, CredentialEnv: strings.TrimSpace(request.CredentialEnv),
		}
		if err := h.store.AddStoragePath(r.Context(), entry); err != nil {
			if strings.Contains(err.Error(), storage.ErrDuplicateStoragePath.Error()) {
				writeStorageError(w, http.StatusBadRequest, "That location is already registered.")
				return
			}
			writeStorageError(w, http.StatusBadGateway, "Could not record the location")
			return
		}
		adminAudit(r, "admin.storage.added", "ok", entry.ID)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "id": entry.ID,
			// Presence, never the value — the same contract the locked settings use for secrets.
			"credential": credentialState(entry.CredentialEnv),
		})
		return
	}

	probe := fsprobe.Measure(request.Path)
	if request.Kind == storage.StorageKindSource {
		probe = fsprobe.MeasureReadOnly(request.Path)
	}
	if probe.Reason == "not_a_directory" {
		writeStorageError(w, http.StatusBadRequest, "That path is a file, not a directory.")
		return
	}
	if request.Kind == storage.StorageKindOutput && probe.Exists && !probe.Writable {
		writeStorageError(w, http.StatusBadRequest, "Cleaned files are written here, and that location is not writable.")
		return
	}

	entry := storage.StoragePath{
		ID: storageID(request.Kind, request.Path), Kind: request.Kind,
		Path: request.Path, Label: request.Label,
	}
	if err := h.store.AddStoragePath(r.Context(), entry); err != nil {
		if strings.Contains(err.Error(), storage.ErrDuplicateStoragePath.Error()) {
			writeStorageError(w, http.StatusBadRequest, "That path is already registered.")
			return
		}
		writeStorageError(w, http.StatusBadGateway, "Could not record the location")
		return
	}
	adminAudit(r, "admin.storage.added", "ok", entry.ID)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true, "id": entry.ID,
		// The measurement travels back with the write, so a surface can warn immediately rather than after
		// a refresh the operator may not do.
		"remote": probe.RemoteKnown && probe.Remote, "detail": probe.Detail,
		"consequence": consequenceWhenRemote(probe, request.Kind),
	})
}

func consequenceWhenRemote(probe fsprobe.Result, kind string) string {
	if probe.RemoteKnown && probe.Remote {
		return consequenceOf(kind)
	}
	return ""
}

// HandleRemove handles POST /api/v1/admin/storage/remove.
func (h *AdminStorageHandler) HandleRemove(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.storage.remove")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.store == nil {
		writeStorageError(w, http.StatusServiceUnavailable, "Storage configuration unavailable")
		return
	}
	var request struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeStorageError(w, http.StatusBadRequest, "Invalid JSON request body")
		return
	}
	existed, err := h.store.RemoveStoragePath(r.Context(), strings.TrimSpace(request.ID))
	if err != nil {
		writeStorageError(w, http.StatusBadRequest, err.Error())
		return
	}
	if existed {
		adminAudit(r, "admin.storage.removed", "ok", request.ID)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "removed": existed})
}

// storageID is derived from the kind and path so the same location always has the same handle, and an
// operator re-adding something they removed does not accumulate rows.
func storageID(kind, path string) string {
	return fmt.Sprintf("%s-%x", kind, shortStorageHash(path))
}

func shortStorageHash(value string) uint32 {
	var hash uint32 = 2166136261
	for i := 0; i < len(value); i++ {
		hash ^= uint32(value[i])
		hash *= 16777619
	}
	return hash
}

func writeStorageError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": message})
}

// validateCredentialEnv checks an environment variable NAME, refusing anything that looks like a secret.
//
// THE SHAPE IS THE GUARD. An operator who pastes a token into this field would have it written to the
// database and echoed back by every later read — the exact disclosure this design exists to avoid. A real
// variable name is short, upper-case, and has no spaces or punctuation; a token is not. Refusing the shape
// catches the paste before it is stored.
func validateCredentialEnv(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil // a public document needs no credential
	}
	if len(trimmed) > 128 {
		return errStorage("That does not look like an environment variable name. Give the NAME of the " +
			"variable holding the token (for example PATRONUS_SHAREPOINT_TOKEN), never the token itself.")
	}
	for _, r := range trimmed {
		if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_' {
			return errStorage(fmt.Sprintf(
				"%q is not an environment variable name. Give the NAME of the variable holding the token "+
					"(for example PATRONUS_SHAREPOINT_TOKEN), never the token itself — a token stored here "+
					"would be readable by anyone who can open this page.", trimmed))
		}
	}
	return nil
}

// credentialState reports whether a referenced variable is set, WITHOUT reading its value into anything the
// surface can render. Presence is the useful fact; the value never is.
func credentialState(name string) string {
	if strings.TrimSpace(name) == "" {
		return "none"
	}
	if strings.TrimSpace(os.Getenv(name)) == "" {
		return "not configured"
	}
	return "configured"
}

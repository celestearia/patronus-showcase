// Brutal table over the storage endpoint, written as "assume it is wrong".
//
// The case that matters most is not plumbing: it is that the warning about network storage must be TRUE for
// the location it is attached to. The natural sentence — "remote storage slows retrieval" — is false for the
// corpus here, because the corpus is read once at boot and held in memory. A surface that repeats it would
// send an operator optimising the wrong thing.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"patronus/pkg/storage"
)

type stubStorageStore struct {
	rows    []storage.StoragePath
	addErr  error
	added   []storage.StoragePath
	removed []string
	readErr error
}

func (s *stubStorageStore) StoragePaths(context.Context) ([]storage.StoragePath, error) {
	return s.rows, s.readErr
}

func (s *stubStorageStore) AddStoragePath(_ context.Context, entry storage.StoragePath) error {
	if s.addErr != nil {
		return s.addErr
	}
	s.added = append(s.added, entry)
	s.rows = append(s.rows, entry)
	return nil
}

func (s *stubStorageStore) RemoveStoragePath(_ context.Context, id string) (bool, error) {
	s.removed = append(s.removed, id)
	return true, nil
}

func storageHandler(t *testing.T, store StoragePathStore) (*AdminStorageHandler, string) {
	t.Helper()
	dir := t.TempDir()
	db := filepath.Join(dir, "gw.sqlite3")
	if err := os.WriteFile(db, []byte("not really sqlite, but a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	return NewAdminStorageHandler(store, []string{dir}, dir, dir, db), dir
}

func getStorage(t *testing.T, h *AdminStorageHandler) StorageResponse {
	t.Helper()
	recorder := httptest.NewRecorder()
	h.HandleStorage(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/storage", nil))
	var page StorageResponse
	_ = json.Unmarshal(recorder.Body.Bytes(), &page)
	if recorder.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", recorder.Code, recorder.Body.String())
	}
	return page
}

func locationOfKind(page StorageResponse, kind string) (LocationView, bool) {
	for _, loc := range page.Locations {
		if loc.Kind == kind {
			return loc, true
		}
	}
	return LocationView{}, false
}

// TestStorage_TheWarningIsTrueForEachLocation. Four locations, four different costs — the corpus one in
// particular must NOT say retrieval slows down, because it does not.
func TestStorage_TheConsequenceIsTrueForEachLocation(t *testing.T) {
	corpus := consequenceOf("corpus")
	if !strings.Contains(corpus, "STARTUP") {
		t.Errorf("the corpus consequence does not say startup is what slows:\n%s", corpus)
	}
	// This is the anti-regression for the obvious-but-wrong warning.
	if strings.Contains(strings.ToLower(corpus), "slows retrieval") || strings.Contains(strings.ToLower(corpus), "slower answers") {
		t.Errorf("the corpus consequence claims retrieval slows down; the corpus is read once at boot:\n%s", corpus)
	}
	if !strings.Contains(strings.ToLower(corpus), "memory") {
		t.Errorf("the corpus consequence does not say why retrieval is unaffected:\n%s", corpus)
	}

	// The gateway's own database is the one where latency really lands, and where SQLite locking is unsafe.
	db := consequenceOf("gateway_db")
	for _, want := range []string{"continuously", "locking", "local disk"} {
		if !strings.Contains(strings.ToLower(db), want) {
			t.Errorf("the gateway-db consequence is missing %q:\n%s", want, db)
		}
	}

	// Sources and output cost CLEANING time, and must say answering is unaffected rather than leave an
	// operator to assume the worst.
	for _, kind := range []string{"source", "output"} {
		text := strings.ToLower(consequenceOf(kind))
		if !strings.Contains(text, "unaffected") {
			t.Errorf("the %s consequence does not say answering is unaffected:\n%s", kind, text)
		}
	}
	// An unknown kind must say nothing rather than invent a caution.
	if consequenceOf("something-else") != "" {
		t.Error("an unknown location kind produced a consequence")
	}
}

// TestStorage_ConsequenceOnlyAppearsWhenMEASUREDRemote: a caution on a local disk is noise, and a caution on
// a filesystem nobody could identify is a guess.
func TestStorage_ConsequenceOnlyAppearsWhenMeasuredRemote(t *testing.T) {
	handler, _ := storageHandler(t, &stubStorageStore{})
	page := getStorage(t, handler)
	for _, loc := range page.Locations {
		if loc.Consequence != "" {
			t.Errorf("%s is on local disk but carries a warning: %q", loc.Kind, loc.Consequence)
		}
	}
	// Every location must still be measured and described.
	for _, loc := range page.Locations {
		if loc.Resolved == "" || loc.Reason == "" || loc.Detail == "" {
			t.Errorf("%s was not measured: %+v", loc.Kind, loc)
		}
		if !loc.RemoteKnown {
			t.Errorf("%s did not identify its filesystem on this platform", loc.Kind)
		}
	}
}

// TestStorage_SourcesAreReadProbedNotWriteProbed. Patronus only READS documents from a source, so write-
// probing one would both litter an operator's document share and fail a perfectly good read-only mount.
// Found by mutation: nothing checked which probe a source got.
func TestStorage_SourcesAreReadProbedNotWriteProbed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root, which can write a mode-0500 directory")
	}
	readOnly := filepath.Join(t.TempDir(), "share")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	store := &stubStorageStore{rows: []storage.StoragePath{
		{ID: "s1", Kind: storage.StorageKindSource, Path: readOnly, Label: "a read-only share"},
	}}
	handler := NewAdminStorageHandler(store, nil, t.TempDir(), t.TempDir(), t.TempDir())
	source, ok := locationOfKind(getStorage(t, handler), "source")
	if !ok {
		t.Fatal("the configured source was not listed")
	}
	if source.Reason != "ok" {
		t.Fatalf("a read-only document share was failed: %q %s", source.Reason, source.Detail)
	}
	if !strings.Contains(source.Detail, "read-only") {
		t.Errorf("the surface does not say the share is read-only: %q", source.Detail)
	}
	// And nothing may be left behind in it.
	entries, err := os.ReadDir(readOnly)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("measuring a source left files in it: %v", entries)
	}

	// The OUTPUT, by contrast, must be write-probed — files are written there.
	outDir := t.TempDir()
	outHandler := NewAdminStorageHandler(&stubStorageStore{rows: []storage.StoragePath{
		{ID: "o1", Kind: storage.StorageKindOutput, Path: outDir},
	}}, nil, outDir, outDir, outDir)
	out, _ := locationOfKind(getStorage(t, outHandler), "output")
	if !out.Writable {
		t.Errorf("the output location was not write-probed: %+v", out)
	}
}

// TestWarnAbout_OnlyOnAMeasuredRemote. The not-known branch is unreachable from a real measurement on the
// platforms we ship, so it is tested here directly rather than left unverified — a warning on a filesystem
// nobody could identify is a guess, and teaches an operator to ignore the warning.
func TestWarnAbout_OnlyOnAMeasuredRemote(t *testing.T) {
	cases := []struct {
		name          string
		remote, known bool
		want          bool
	}{
		{"measured remote", true, true, true},
		{"measured local", false, true, false},
		{"could not identify the filesystem", false, false, false},
		{"could not identify, and the zero value happened to say remote", true, false, false},
	}
	for _, tc := range cases {
		if got := warnAbout(tc.remote, tc.known); got != tc.want {
			t.Errorf("%s: warnAbout(remote=%v, known=%v) = %v, want %v", tc.name, tc.remote, tc.known, got, tc.want)
		}
	}
}

// TestStorage_ADefaultIsNotPresentedAsAChoice. An operator must be able to tell what they are responsible
// for; a shipped default rendered as configured is a decision nobody made.
func TestStorage_ADefaultIsNotPresentedAsAChoice(t *testing.T) {
	handler, dir := storageHandler(t, &stubStorageStore{})
	page := getStorage(t, handler)
	source, ok := locationOfKind(page, "source")
	if !ok {
		t.Fatal("no source location listed")
	}
	if source.Configured || source.Removable {
		t.Errorf("a shipped default is presented as a configured, removable choice: %+v", source)
	}
	if !strings.Contains(source.Label, "default") {
		t.Errorf("a default is not labelled as one: %q", source.Label)
	}

	// Once a source IS configured, the defaults must stop showing — merging them would leave shipped paths
	// open that the operator believes they replaced.
	configured := &stubStorageStore{rows: []storage.StoragePath{
		{ID: "s1", Kind: storage.StorageKindSource, Path: dir, Label: "my share"},
	}}
	handler2 := NewAdminStorageHandler(configured, []string{"/shipped/default"}, dir, dir, dir)
	page2 := getStorage(t, handler2)
	for _, loc := range page2.Locations {
		if loc.Kind == "source" && strings.Contains(loc.Path, "/shipped/default") {
			t.Error("a shipped default is still listed alongside a configured source")
		}
	}
	source2, _ := locationOfKind(page2, "source")
	if !source2.Configured || !source2.Removable {
		t.Errorf("a configured source is not marked configured/removable: %+v", source2)
	}
}

// TestStorage_TheCorpusAndGatewayDBAreNotRemovable: they are settings, not rows, so offering a remove would
// offer an action that does nothing.
func TestStorage_SettingsLocationsAreNotRemovable(t *testing.T) {
	handler, _ := storageHandler(t, &stubStorageStore{})
	page := getStorage(t, handler)
	for _, kind := range []string{"corpus", "gateway_db"} {
		loc, ok := locationOfKind(page, kind)
		if !ok {
			t.Fatalf("%s is not listed — an operator cannot see where it is", kind)
		}
		if loc.Removable {
			t.Errorf("%s offers a remove that would do nothing", kind)
		}
		// Each must be measured with the probe that fits its SHAPE. The gateway database is a file, and
		// measuring it as a directory reported "not_a_directory" — true and useless. Found by running it.
		if loc.Reason != "ok" {
			t.Errorf("%s measured as %q: %s", kind, loc.Reason, loc.Detail)
		}
		if !loc.Configured {
			t.Errorf("%s should read as configured; it comes from the deployment", kind)
		}
	}
}

// TestStorage_TheNoteSaysWhatSomewhereElseCanMean. The field is free text and an operator could reasonably
// type an S3 URL into it.
func TestStorage_TheNoteSaysWhatIsAndIsNotPossible(t *testing.T) {
	handler, _ := storageHandler(t, &stubStorageStore{})
	page := getStorage(t, handler)
	lower := strings.ToLower(page.Note)
	for _, want := range []string{"mounted network share", "no object-storage client", "sqlite"} {
		if !strings.Contains(lower, want) {
			t.Errorf("the note does not mention %q:\n%s", want, page.Note)
		}
	}
}

func TestStorageAdd_RefusesWhatCannotWork(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, body string
		wantStatus int
		wantIn     string
	}{
		{"a source directory", `{"kind":"source","path":"` + dir + `"}`, http.StatusOK, ""},
		{"the output directory", `{"kind":"output","path":"` + dir + `"}`, http.StatusOK, ""},
		// A path that does not exist is ACCEPTED: an unmounted share is still the place the operator meant.
		{"a share that is not mounted right now", `{"kind":"source","path":"/not/mounted/yet"}`, http.StatusOK, ""},
		{"a file, not a directory", `{"kind":"source","path":"` + file + `"}`, http.StatusBadRequest, "not a directory"},
		{"an unknown kind", `{"kind":"archive","path":"` + dir + `"}`, http.StatusBadRequest, "source, a remote source, or the output"},
		{"no path", `{"kind":"source","path":"  "}`, http.StatusBadRequest, "path is required"},
		{"malformed json", `{`, http.StatusBadRequest, "Invalid JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubStorageStore{}
			handler, _ := storageHandler(t, store)
			recorder := httptest.NewRecorder()
			handler.HandleAdd(recorder, httptest.NewRequest(http.MethodPost, "/add", strings.NewReader(tc.body)))
			if recorder.Code != tc.wantStatus {
				t.Fatalf("HTTP %d, want %d: %s", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
			if tc.wantIn != "" && !strings.Contains(recorder.Body.String(), tc.wantIn) {
				t.Errorf("body = %s, want it to mention %q", recorder.Body.String(), tc.wantIn)
			}
			if tc.wantStatus != http.StatusOK && len(store.added) != 0 {
				t.Errorf("a refused location was stored: %+v", store.added)
			}
		})
	}
}

// TestStorageAdd_AnUnwritableOutputIsRefused — cleaned files are WRITTEN there, so accepting it would defer
// the failure to the moment a clean runs.
func TestStorageAdd_AnUnwritableOutputIsRefused(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root")
	}
	readOnly := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	store := &stubStorageStore{}
	handler, _ := storageHandler(t, store)
	recorder := httptest.NewRecorder()
	handler.HandleAdd(recorder, httptest.NewRequest(http.MethodPost, "/add",
		strings.NewReader(`{"kind":"output","path":"`+readOnly+`"}`)))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d, want 400", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "not writable") {
		t.Errorf("body = %s, want it to say why", recorder.Body.String())
	}
	// A read-only SOURCE is fine — Patronus only reads documents.
	recorder2 := httptest.NewRecorder()
	handler.HandleAdd(recorder2, httptest.NewRequest(http.MethodPost, "/add",
		strings.NewReader(`{"kind":"source","path":"`+readOnly+`"}`)))
	if recorder2.Code != http.StatusOK {
		t.Errorf("a read-only source was refused: HTTP %d %s", recorder2.Code, recorder2.Body.String())
	}
}

// TestStorageAdd_SameLocationSameID so re-adding something does not accumulate rows.
func TestStorageAdd_SameLocationSameID(t *testing.T) {
	if storageID("source", "/a/b") != storageID("source", "/a/b") {
		t.Error("the same location produced two ids")
	}
	if storageID("source", "/a/b") == storageID("source", "/a/c") {
		t.Error("two locations share an id")
	}
	if storageID("source", "/a/b") == storageID("output", "/a/b") {
		t.Error("the same path in two roles shares an id")
	}
}

func TestStorage_FailsClosedAndRejectsWrongMethods(t *testing.T) {
	handler := NewAdminStorageHandler(nil, nil, "", "", "")
	for name, fn := range map[string]http.HandlerFunc{"add": handler.HandleAdd, "remove": handler.HandleRemove} {
		recorder := httptest.NewRecorder()
		fn(recorder, httptest.NewRequest(http.MethodPost, "/"+name, strings.NewReader(`{}`)))
		if recorder.Code != http.StatusServiceUnavailable {
			t.Errorf("%s with a nil store = HTTP %d, want 503", name, recorder.Code)
		}
	}
	// A read with no store still answers: the corpus and gateway-db locations come from config, not rows,
	// and an operator should still be able to see them.
	recorder := httptest.NewRecorder()
	handler.HandleStorage(recorder, httptest.NewRequest(http.MethodGet, "/storage", nil))
	if recorder.Code != http.StatusOK {
		t.Errorf("a read with a nil store = HTTP %d, want 200", recorder.Code)
	}

	// The opposite method must be refused on each route: a mutation reachable by a GET is a CSRF-shaped
	// problem, and a read reachable by a DELETE is just confusing.
	withStore, _ := storageHandler(t, &stubStorageStore{})
	for _, tc := range []struct {
		name   string
		fn     http.HandlerFunc
		method string
	}{
		{"storage", withStore.HandleStorage, http.MethodDelete},
		{"add", withStore.HandleAdd, http.MethodGet},
		{"remove", withStore.HandleRemove, http.MethodGet},
	} {
		recorder := httptest.NewRecorder()
		tc.fn(recorder, httptest.NewRequest(tc.method, "/"+tc.name, nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s via %s = HTTP %d, want 405", tc.name, tc.method, recorder.Code)
		}
	}
}

// TestStorage_AnUnreadableStoreIsNotAnEmptyOne.
func TestStorage_AnUnreadableStoreIsNotAnEmptyOne(t *testing.T) {
	handler, _ := storageHandler(t, &stubStorageStore{readErr: context.DeadlineExceeded})
	recorder := httptest.NewRecorder()
	handler.HandleStorage(recorder, httptest.NewRequest(http.MethodGet, "/storage", nil))
	if recorder.Code != http.StatusBadGateway {
		t.Errorf("an unreadable store = HTTP %d, want 502", recorder.Code)
	}
}

// TestSourceRootsArePerHandlerNotGlobal is the regression for a data race I introduced.
//
// The first version made the configured roots a package-level `var ActiveSourceRoots` that the server's
// constructor assigned. Every handler construction wrote that global, so two gateways built in one process
// — which is simply what a test suite is — raced on it, and `go test -race ./pkg/server` failed fourteen
// unrelated tests. State that varies per gateway belongs to the gateway.
func TestSourceRootsArePerHandlerNotGlobal(t *testing.T) {
	first := NewAdminCleanerHandler(t.TempDir(), "")
	first.SourceRoots = func() []string { return []string{"/first/only"} }
	second := NewAdminCleanerHandler(t.TempDir(), "")
	second.SourceRoots = func() []string { return []string{"/second/only"} }

	// Each handler sees ITS OWN roots. With a shared global, whichever was constructed last would win.
	if got := first.sourceRoots(); len(got) != 1 || got[0] != "/first/only" {
		t.Errorf("the first handler sees %v", got)
	}
	if got := second.sourceRoots(); len(got) != 1 || got[0] != "/second/only" {
		t.Errorf("the second handler sees %v", got)
	}

	// A handler with no roots configured falls back to the compiled defaults rather than to nothing —
	// failing open on the sandbox would be the wrong direction, so it falls back to a NARROWER known list.
	bare := NewAdminCleanerHandler(t.TempDir(), "")
	if got := bare.sourceRoots(); len(got) != len(AllowedPathRoots) {
		t.Errorf("a handler with no roots sees %v, want the compiled defaults", got)
	}
	// An empty result from the configured function means "nothing is configured", not "allow nothing".
	empty := NewAdminCleanerHandler(t.TempDir(), "")
	empty.SourceRoots = func() []string { return nil }
	if got := empty.sourceRoots(); len(got) != len(AllowedPathRoots) {
		t.Errorf("an empty configured list gave %v, want the defaults", got)
	}

	// Hammered concurrently, as the server does when several gateways are constructed at once. Under -race
	// this is what the original defect failed.
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			handler := NewAdminCleanerHandler(t.TempDir(), "")
			handler.SourceRoots = func() []string { return []string{fmt.Sprintf("/root/%d", i)} }
			for range 20 {
				if got := handler.sourceRoots(); got[0] != fmt.Sprintf("/root/%d", i) {
					t.Errorf("handler %d saw %v — state leaked between handlers", i, got)
					return
				}
				_ = pathInRoots("/root/"+fmt.Sprint(i)+"/doc.md", handler.sourceRoots())
			}
		}(i)
	}
	wg.Wait()
}

// TestPathInRoots_ContainsTheSandbox: the roots are now per handler, but the containment rule is unchanged
// and must stay strict.
func TestPathInRoots_ContainsTheSandbox(t *testing.T) {
	roots := []string{"/srv/docs", "/mnt/share"}
	for _, allowed := range []string{"/srv/docs", "/srv/docs/a.pdf", "/srv/docs/deep/b.md", "/mnt/share/x"} {
		if !pathInRoots(allowed, roots) {
			t.Errorf("pathInRoots(%q) = false, want it allowed", allowed)
		}
	}
	for _, refused := range []string{
		"/srv", "/srv/docsother/x", "/etc/passwd", "/srv/docs/../../etc/passwd",
		"/mnt/sharealike/x", "", "..",
	} {
		if pathInRoots(refused, roots) {
			t.Errorf("pathInRoots(%q) = true, want it refused", refused)
		}
	}
	// No roots means nothing is allowed — never everything.
	if pathInRoots("/anything", nil) {
		t.Error("an empty root list allowed a path")
	}
}

// TestValidateStorageLocation_RefusesWhatCannotWork is the regression for silently-accepted URLs.
//
// Every shape below was ACCEPTED before, and mangled into a local path: "smb://fileserver/docs" was stored
// as "<working dir>/smb:/fileserver/docs" and reported "missing" — which is exactly what an unmounted share
// reports, so an operator would wait for a reconnection that could never help. Found by typing all eight
// shapes at the live endpoint and reading what came back.
func TestValidateStorageLocation_RefusesWhatCannotWork(t *testing.T) {
	refused := []struct {
		path   string
		wantIn string
	}{
		{"smb://fileserver/docs", "mount"},
		{"nfs://nas.local/export", "mount"},
		{"cifs://server/share", "mount"},
		{"https://sharepoint.example.com/docs", "REMOTE location"},
		{"file:///Volumes/share", "mount"},
		{`\\fileserver\docs`, "UNC"},
		{`\\fileserver\docs\sub`, "UNC"},
		// Relative paths resolve against wherever the gateway was started, which an operator cannot see
		// from the admin surface and which changes if it is ever launched from elsewhere.
		{"Mika/Documents", "relative"},
		{"./docs", "relative"},
		{"../shared", "relative"},
		{"", "required"},
		{"   ", "required"},
	}
	for _, tc := range refused {
		t.Run(tc.path, func(t *testing.T) {
			err := validateStorageLocation(storage.StorageKindSource, tc.path)
			if err == nil {
				t.Fatalf("validateStorageLocation(storage.StorageKindSource, %q) = nil; it would be stored and never work", tc.path)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantIn)) {
				t.Errorf("error %q does not mention %q", err, tc.wantIn)
			}
		})
	}

	// THE ADVICE MUST FIT THE SCHEME. The first version told an operator to run `mount_smbfs` against an S3
	// bucket — a command that cannot work. Each family gets the answer that is true for it.
	s3 := validateStorageLocation(storage.StorageKindSource, "s3://bucket/docs")
	if s3 == nil {
		t.Fatal("object storage was accepted")
	}
	if strings.Contains(s3.Error(), "mount_smbfs") || strings.Contains(s3.Error(), "mount -t cifs") {
		t.Errorf("the object-storage refusal suggests an SMB mount, which cannot work:\n%s", s3)
	}
	for _, want := range []string{"SQLite", "FUSE", "locking"} {
		if !strings.Contains(s3.Error(), want) {
			t.Errorf("the object-storage refusal is missing %q:\n%s", want, s3)
		}
	}
	// It must distinguish what WOULD work (a source over FUSE) from what would not (the SQLite files),
	// rather than refusing everything with one sentence.
	if !strings.Contains(s3.Error(), "SOURCE") {
		t.Errorf("the object-storage refusal does not say a source could work over FUSE:\n%s", s3)
	}

	// An http(s) URL is neither a share nor a bucket — it is most likely SharePoint, which the cleaner
	// already fetches directly. Pointing at a mount command there would send an operator the wrong way.
	web := validateStorageLocation(storage.StorageKindSource, "https://sharepoint.example.com/docs")
	if web == nil || !strings.Contains(web.Error(), "REMOTE location") {
		t.Errorf("an https URL as a PATH is not pointed at the remote kind that can fetch it:\n%v", web)
	}
	// The same URL as a REMOTE location is exactly what that kind is for.
	if err := validateStorageLocation(storage.StorageKindRemote, "https://sharepoint.example.com/docs"); err != nil {
		t.Errorf("an https URL was refused as a remote location: %v", err)
	}
	// Plain http must be refused even as a remote location: a token would cross the network in clear text.
	plain := validateStorageLocation(storage.StorageKindRemote, "http://sharepoint.example.com/docs")
	if plain == nil || !strings.Contains(plain.Error(), "not encrypted") {
		t.Errorf("plain http was accepted as a remote location: %v", plain)
	}
	// A bare path is not fetchable, so it cannot be a remote location.
	bare := validateStorageLocation(storage.StorageKindRemote, "/Volumes/share")
	if bare == nil || !strings.Contains(bare.Error(), "not a URL") {
		t.Errorf("a filesystem path was accepted as a remote location: %v", bare)
	}

	// And the shapes that DO work must still be accepted, including a share that is not mounted yet.
	for _, ok := range []string{
		"/Volumes/nas/docs", "/mnt/share/docs", "/srv/documents",
		"/Volumes/not-mounted-yet", "/", "/a b/c d",
	} {
		if err := validateStorageLocation(storage.StorageKindSource, ok); err != nil {
			t.Errorf("validateStorageLocation(storage.StorageKindSource, %q) = %v, want it accepted", ok, err)
		}
	}
}

// TestValidateStorageLocation_TheRefusalIsActionable. A refusal that only says no leaves an operator stuck;
// these name the command that makes it work.
func TestValidateStorageLocation_TheRefusalIsActionable(t *testing.T) {
	err := validateStorageLocation(storage.StorageKindSource, "smb://fileserver/docs")
	if err == nil {
		t.Fatal("a URL was accepted")
	}
	message := err.Error()
	for _, want := range []string{"mount_smbfs", "mount -t cifs", "/Volumes/share", "/mnt/share"} {
		if !strings.Contains(message, want) {
			t.Errorf("the refusal does not name %q:\n%s", want, message)
		}
	}
	// It must carry the host the operator typed, so the example command is one they can actually paste.
	if !strings.Contains(message, "fileserver") {
		t.Errorf("the example command does not use the host they typed:\n%s", message)
	}
}

func TestFirstSegment(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"fileserver/docs", "fileserver"},
		{"nas.local/export/deep", "nas.local"},
		{"justahost", "justahost"},
		{"", "server/share"},
	} {
		if got := firstSegment(tc.in); got != tc.want {
			t.Errorf("firstSegment(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestCredentialEnv_IsANameNeverASecret is the guard that makes this design safe.
//
// The whole point of referencing an environment variable is that no token is ever written to the database.
// An operator who pastes the token itself into the field would defeat that silently — it would be stored and
// echoed back by every later read of the page. The SHAPE is what catches the paste: a variable name is
// short, alphanumeric and underscored; a bearer token is not.
func TestCredentialEnv_IsANameNeverASecret(t *testing.T) {
	for _, ok := range []string{"", "PATRONUS_SHAREPOINT_TOKEN", "sp_token", "TOKEN_1", "  PADDED_NAME  "} {
		if err := validateCredentialEnv(ok); err != nil {
			t.Errorf("validateCredentialEnv(%q) = %v, want it accepted", ok, err)
		}
	}
	// Shapes that are tokens, not names. legalShapedToken is deliberately FAKE and carries no real provider
	// prefix, so secret scanners do not flag the repository for a test fixture.
	const legalShapedToken = "tok_EXAMPLEONLY0notArealToken000000000000"
	pasted := []string{
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxIn0.abc-def", // a JWT
		"Bearer abc123",           // a header value
		legalShapedToken,          // has no illegal chars but is long… see below
		"tok-123-456-abcdef",      // a dashed token
		"sk-proj-aaaa/bbbb+cccc=", // base64-ish
		"token with spaces",
	}
	for _, bad := range pasted {
		err := validateCredentialEnv(bad)
		if bad == legalShapedToken {
			// This one IS legal by shape — alphanumeric and underscored. The shape guard cannot catch every
			// token, and saying so is more honest than implying it can. It is caught by the surface telling
			// the operator what the field is for, and by the value never being echoed back.
			continue
		}
		if err == nil {
			t.Errorf("validateCredentialEnv(%q) = nil; a pasted secret would be stored", bad)
			continue
		}
		if !strings.Contains(err.Error(), "never the token itself") {
			t.Errorf("the refusal does not explain what the field is for:\n%s", err)
		}
	}
	// An absurdly long value is refused whatever its characters.
	if err := validateCredentialEnv(strings.Repeat("A", 200)); err == nil {
		t.Error("a 200-character 'name' was accepted")
	}
}

// TestCredentialState_ReportsPresenceNotValue — the same contract the locked settings use for secrets.
func TestCredentialState_ReportsPresenceNotValue(t *testing.T) {
	t.Setenv("PATRONUS_TEST_TOKEN", "super-secret-value")
	if got := credentialState("PATRONUS_TEST_TOKEN"); got != "configured" {
		t.Errorf("credentialState = %q, want configured", got)
	}
	// The VALUE must never appear in what the surface renders.
	if strings.Contains(credentialState("PATRONUS_TEST_TOKEN"), "super-secret") {
		t.Fatal("the credential value leaked into the state string")
	}
	t.Setenv("PATRONUS_TEST_TOKEN", "")
	if got := credentialState("PATRONUS_TEST_TOKEN"); got != "not configured" {
		t.Errorf("an empty variable = %q, want 'not configured'", got)
	}
	if got := credentialState(""); got != "none" {
		t.Errorf("no reference = %q, want 'none'", got)
	}
	// A referenced-but-unset variable must be distinguishable from no reference at all: one is a mistake,
	// the other is a deliberate public location.
	if credentialState("PATRONUS_NOT_SET_ANYWHERE") == credentialState("") {
		t.Error("an unset reference is indistinguishable from no reference")
	}
}

// TestStorageAdd_RemoteLocation covers the whole remote path through the handler.
func TestStorageAdd_RemoteLocation(t *testing.T) {
	cases := []struct {
		name, body string
		wantStatus int
		wantIn     string
	}{
		{"an https location", `{"kind":"remote","path":"https://acme.sharepoint.com/sites/support"}`, http.StatusOK, ""},
		{"with a credential reference", `{"kind":"remote","path":"https://acme.sharepoint.com/sites/x","credential_env":"PATRONUS_SP_TOKEN"}`, http.StatusOK, ""},
		{"plain http is refused", `{"kind":"remote","path":"http://acme.sharepoint.com/x"}`, http.StatusBadRequest, "not encrypted"},
		{"a filesystem path is not remote", `{"kind":"remote","path":"/Volumes/share"}`, http.StatusBadRequest, "not a URL"},
		{"a pasted token is refused", `{"kind":"remote","path":"https://acme.sharepoint.com/x","credential_env":"Bearer abc123"}`, http.StatusBadRequest, "never the token itself"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubStorageStore{}
			handler, _ := storageHandler(t, store)
			recorder := httptest.NewRecorder()
			handler.HandleAdd(recorder, httptest.NewRequest(http.MethodPost, "/add", strings.NewReader(tc.body)))
			if recorder.Code != tc.wantStatus {
				t.Fatalf("HTTP %d, want %d: %s", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
			if tc.wantIn != "" && !strings.Contains(recorder.Body.String(), tc.wantIn) {
				t.Errorf("body = %s, want %q", recorder.Body.String(), tc.wantIn)
			}
			if tc.wantStatus != http.StatusOK {
				if len(store.added) != 0 {
					t.Errorf("a refused remote location was stored: %+v", store.added)
				}
				return
			}
			// The response reports credential PRESENCE, never a value.
			if strings.Contains(recorder.Body.String(), "secret") || strings.Contains(recorder.Body.String(), "Bearer") {
				t.Errorf("the response carries something secret-shaped: %s", recorder.Body.String())
			}
		})
	}
}

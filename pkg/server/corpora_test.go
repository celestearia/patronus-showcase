// Brutal table over the boot-time corpus resolution, written as "assume it is wrong".
//
// The first test is the one that matters most. The whole registry is only safe to ship if an existing
// install answers IDENTICALLY the first time it boots with this code — so the compatibility property is
// asserted directly, not inferred from the seeding logic looking correct.
//
// The others cover the ways resolution can go wrong silently: a kill switch the registry revives, an
// administered change that does not take effect, a path outside the root that is followed anyway, and a
// broken corpus that takes the gateway down instead of degrading.
package server

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"patronus/pkg/config"
	"patronus/pkg/corpus"
	"patronus/pkg/storage"
)

// corporaFixture gives a config whose corpus root is a temp dir, plus an open store in the same place.
func corporaFixture(t *testing.T) (config.Config, *storage.SQLiteChatSessionStore, string) {
	t.Helper()
	root := t.TempDir()
	sqlitePath := filepath.Join(root, "gateway.sqlite3")
	store, err := storage.OpenSQLiteChatSessionStore(sqlitePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := config.Config{
		CorpusRoot:      root,
		SQLitePath:      sqlitePath,
		GoRAGSnapshot:   "corpus.db",
		EmailsSnapshot:  "emails.db",
		GoRAGEmbedModel: "qwen3-embedding:0.6b",
	}
	return cfg, store, root
}

// writeValidSnapshot builds a snapshot that probes as available. Deliberately a THIRD local copy of this
// fixture (pkg/rag and pkg/corpus have their own): if the exported schema drifts, each package's tests
// should fail on their own rather than all depending on one shared helper that was updated to match.
func writeValidSnapshot(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, source TEXT DEFAULT '', text TEXT DEFAULT '',
			vector BLOB, dim INTEGER)`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)`,
		`INSERT INTO chunks (id, source, text, vector, dim) VALUES
			('a', 'document', 'a grounded sentence', X'0000803F0000000000000000', 3)`,
		`INSERT INTO meta (key, value) VALUES ('schema_version', '1'), ('dim', '3'),
			('row_count', '1'), ('embedding_model', 'qwen3-embedding:0.6b')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previousOut, previousFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(previousOut); log.SetFlags(previousFlags) })
	return &buf
}

// TestResolveCorpora_FirstBootChangesNothing is the compatibility proof. An install upgrading into the
// registry must search exactly the corpus it searched before.
func TestResolveCorpora_FirstBootChangesNothing(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	writeValidSnapshot(t, filepath.Join(root, "corpus.db"))
	writeValidSnapshot(t, filepath.Join(root, "emails.db"))

	before := cfg
	resolved := resolveCorpora(cfg, store)

	// NOT corpus.ResolvePath: running the expectation through the same function as the result makes the
	// assertion tautological — a wrong corpus root yields the same wrong path on both sides and compares
	// equal. (It did: the shipped defaults produced "data/data/patronus_corpus.db" and this test passed.)
	// Before the registry, gorag.New received the raw string and the OS resolved it against the working
	// directory, which is exactly filepath.Abs. That is the behaviour that must not change.
	withinWorkingDir(t, root)
	wantPrimary, err := filepath.Abs(before.GoRAGSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	wantEmail, err := filepath.Abs(before.EmailsSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	// os.SameFile, not string equality: the claim is that the gateway searches the same FILE, and comparing
	// spellings would fail on any path reached through a symlink (macOS /var -> /private/var) while nothing
	// about which corpus is read had changed.
	assertSameFile(t, "primary corpus", wantPrimary, resolved.GoRAGSnapshot)
	assertSameFile(t, "email corpus", wantEmail, resolved.EmailsSnapshot)
	// Nothing else about the config may move.
	resolved.GoRAGSnapshot, resolved.EmailsSnapshot = before.GoRAGSnapshot, before.EmailsSnapshot
	if !reflect.DeepEqual(resolved, before) {
		t.Error("resolveCorpora changed a config field other than the two corpus paths")
	}
}

// withinWorkingDir makes the test's working directory the corpus root, so filepath.Abs reproduces exactly
// what the OS did with a relative corpus path before the registry existed.
func withinWorkingDir(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
}

// TestResolveCorpora_TheShippedDefaultsDoNotDoublePrefixThePath is the test that was missing. Every other
// test here builds its own config with a root and a bare filename, so none of them could ever see the
// interaction between the SHIPPED CorpusRoot and the SHIPPED corpus paths — which is where the bug was.
func TestResolveCorpora_TheShippedDefaultsDoNotDoublePrefixThePath(t *testing.T) {
	defaults := config.Default()
	resolved, err := corpus.ResolvePath(defaults.CorpusRoot, defaults.GoRAGSnapshot)
	if err != nil {
		t.Fatalf("the shipped defaults must resolve: root=%q path=%q: %v",
			defaults.CorpusRoot, defaults.GoRAGSnapshot, err)
	}
	absolute, err := filepath.Abs(defaults.GoRAGSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != absolute {
		t.Fatalf("the shipped defaults resolve to %q but the gateway has always read %q — the corpus root and "+
			"the corpus path both carry the same prefix", resolved, absolute)
	}
	doubled := string(filepath.Separator) + "data" + string(filepath.Separator) + "data" + string(filepath.Separator)
	for _, path := range []string{defaults.GoRAGSnapshot, defaults.EmailsSnapshot} {
		got, err := corpus.ResolvePath(defaults.CorpusRoot, path)
		if err != nil {
			t.Errorf("ResolvePath(%q, %q) = %v", defaults.CorpusRoot, path, err)
			continue
		}
		if strings.Contains(got, doubled) {
			t.Errorf("ResolvePath(%q, %q) = %q — the prefix is doubled", defaults.CorpusRoot, path, got)
		}
	}
}

func TestResolveCorpora_SeedsTheRegistryFromTheEnvironment(t *testing.T) {
	cfg, store, _ := corporaFixture(t)
	resolveCorpora(cfg, store)

	rows, err := store.Corpora(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("seeded %d corpora, want 2: %+v", len(rows), rows)
	}
	byID := map[string]storage.CorpusRow{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	primary, ok := byID[seedPrimaryID]
	if !ok {
		t.Fatalf("no %q row; got %+v", seedPrimaryID, rows)
	}
	if primary.Role != string(corpus.RolePrimary) || primary.Kind != string(corpus.KindDocs) {
		t.Errorf("primary seed is %s/%s, want primary/docs", primary.Role, primary.Kind)
	}
	if primary.Path != "corpus.db" {
		t.Errorf("the seed stored %q; it must record the path AS CONFIGURED, not a resolved absolute one — "+
			"an absolute path baked into the row would survive a change of corpus root", primary.Path)
	}
	escalation, ok := byID[seedEscalationID]
	if !ok {
		t.Fatalf("no %q row; got %+v", seedEscalationID, rows)
	}
	if escalation.Role != string(corpus.RoleEscalation) || escalation.Kind != string(corpus.KindEmail) {
		t.Errorf("escalation seed is %s/%s, want escalation/email", escalation.Role, escalation.Kind)
	}
	// Seeding is once only: a second boot must not rewrite rows an operator has since administered.
	if err := store.AssignCorpusRole(context.Background(), seedEscalationID, "inactive", ""); err != nil {
		t.Fatal(err)
	}
	resolveCorpora(cfg, store)
	after, _ := store.Corpora(context.Background())
	for _, row := range after {
		if row.ID == seedEscalationID && row.Role != "inactive" {
			t.Fatal("a second boot re-seeded and undid an administered role change")
		}
	}
}

// TestResolveCorpora_AnAdministeredChangeTakesEffect is the point of the whole registry.
func TestResolveCorpora_AnAdministeredChangeTakesEffect(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	ctx := context.Background()
	resolveCorpora(cfg, store) // seed

	writeValidSnapshot(t, filepath.Join(root, "fresh.db"))
	if err := store.UpsertCorpus(ctx, storage.CorpusRow{
		ID: "fresh", Label: "Fresh export", Path: "fresh.db", Role: "inactive", Kind: "docs"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AssignCorpusRole(ctx, "fresh", "primary", "inactive"); err != nil {
		t.Fatal(err)
	}
	resolved := resolveCorpora(cfg, store)
	want := resolvedIn(t, root, "fresh.db")
	if resolved.GoRAGSnapshot != want {
		t.Fatalf("primary corpus = %q, want the newly promoted %q", resolved.GoRAGSnapshot, want)
	}
	// The override of a deliberately-set env var must be ANNOUNCED, or an operator cannot find out why the
	// path they exported is not the one being searched.
	buf := captureLog(t)
	resolveCorpora(cfg, store)
	if !strings.Contains(buf.String(), "overrides PATRONUS_GO_RAG_SNAPSHOT") {
		t.Errorf("the registry silently overrode the environment; log was:\n%s", buf.String())
	}
}

// TestResolveCorpora_AgreementIsNotAnnounced: the override warning is only useful if it does NOT fire on
// the normal case, which is the registry and the environment naming the same file.
func TestResolveCorpora_AgreementIsNotAnnounced(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	writeValidSnapshot(t, filepath.Join(root, "corpus.db"))
	resolveCorpora(cfg, store) // seed
	buf := captureLog(t)
	resolveCorpora(cfg, store)
	if strings.Contains(buf.String(), "overrides") {
		t.Errorf("an agreeing registry announced an override; log was:\n%s", buf.String())
	}
	// Spelled differently, the same file must still read as agreement.
	cfg.GoRAGSnapshot = "./sub/../corpus.db"
	buf2 := captureLog(t)
	resolveCorpora(cfg, store)
	if strings.Contains(buf2.String(), "overrides") {
		t.Errorf("an equivalent path spelling read as an override; log was:\n%s", buf2.String())
	}
}

// TestResolveCorpora_OffIsAKillSwitchTheRegistryCannotRevive. An operator who switched the Go path off from
// the shell must get the worker, whatever the database holds.
func TestResolveCorpora_OffIsAKillSwitchTheRegistryCannotRevive(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	ctx := context.Background()
	writeValidSnapshot(t, filepath.Join(root, "corpus.db"))
	writeValidSnapshot(t, filepath.Join(root, "emails.db"))
	// A fully populated registry, as a previous boot would have left it.
	if err := store.SeedCorpora(ctx, []storage.CorpusRow{
		{ID: seedPrimaryID, Label: "Docs", Path: "corpus.db", Role: "primary", Kind: "docs"},
		{ID: seedEscalationID, Label: "Email", Path: "emails.db", Role: "escalation", Kind: "email"},
	}); err != nil {
		t.Fatal(err)
	}

	cfg.GoRAGSnapshot, cfg.EmailsSnapshot = "off", "OFF" // case-insensitive, as selectChatRuntime reads it
	resolved := resolveCorpora(cfg, store)
	if resolved.GoRAGSnapshot != "off" {
		t.Errorf("the registry revived a corpus the operator switched off: %q", resolved.GoRAGSnapshot)
	}
	if resolved.EmailsSnapshot != "OFF" {
		t.Errorf("the registry revived the email tier after OFF: %q", resolved.EmailsSnapshot)
	}
}

func TestResolveCorpora_SeedingSkipsSwitchedOffAndUnsetSlots(t *testing.T) {
	t.Run("off is not seeded as a corpus", func(t *testing.T) {
		cfg, store, _ := corporaFixture(t)
		cfg.EmailsSnapshot = "off"
		resolveCorpora(cfg, store)
		rows, _ := store.Corpora(context.Background())
		if len(rows) != 1 || rows[0].ID != seedPrimaryID {
			t.Fatalf("seeded %+v; a switched-off slot must not become a registry row", rows)
		}
	})
	t.Run("an unset email slot is not seeded", func(t *testing.T) {
		cfg, store, _ := corporaFixture(t)
		cfg.EmailsSnapshot = ""
		resolveCorpora(cfg, store)
		rows, _ := store.Corpora(context.Background())
		if len(rows) != 1 {
			t.Fatalf("seeded %+v, want only the primary", rows)
		}
	})
	t.Run("nothing configured seeds nothing and changes nothing", func(t *testing.T) {
		cfg, store, _ := corporaFixture(t)
		cfg.GoRAGSnapshot, cfg.EmailsSnapshot = "", ""
		resolved := resolveCorpora(cfg, store)
		rows, _ := store.Corpora(context.Background())
		if len(rows) != 0 {
			t.Fatalf("seeded %+v from an empty configuration", rows)
		}
		if resolved.GoRAGSnapshot != "" || resolved.EmailsSnapshot != "" {
			t.Errorf("an empty configuration resolved to %q / %q", resolved.GoRAGSnapshot, resolved.EmailsSnapshot)
		}
	})
}

// TestResolveCorpora_ANilStoreIsTheEnvironmentUnchanged covers the NewWithRuntime test paths and a boot
// whose store failed to open — neither may panic, and neither may lose the environment's corpus.
func TestResolveCorpora_ANilStoreIsTheEnvironmentUnchanged(t *testing.T) {
	cfg, _, _ := corporaFixture(t)
	if got := resolveCorpora(cfg, nil); !reflect.DeepEqual(got, cfg) {
		t.Errorf("a nil store changed the config: %+v", got)
	}
}

// TestResolveCorpora_APathOutsideTheRootIsIgnored: a row that escapes containment must not be followed, and
// must not take the gateway's corpus with it.
func TestResolveCorpora_APathOutsideTheRootIsIgnored(t *testing.T) {
	cfg, store, _ := corporaFixture(t)
	ctx := context.Background()
	if err := store.SeedCorpora(ctx, []storage.CorpusRow{
		{ID: "escaped", Label: "Elsewhere", Path: "../../../etc/passwd", Role: "primary", Kind: "docs"},
	}); err != nil {
		t.Fatal(err)
	}
	buf := captureLog(t)
	resolved := resolveCorpora(cfg, store)
	if resolved.GoRAGSnapshot != "corpus.db" {
		t.Fatalf("an out-of-root row was followed: %q", resolved.GoRAGSnapshot)
	}
	if !strings.Contains(buf.String(), "ignored") {
		t.Errorf("the refusal was silent; log was:\n%s", buf.String())
	}
}

// TestResolveCorpora_ABrokenPrimaryIsReportedAndStillAssigned pins a deliberate decision. The registry's
// path is assigned even when the corpus will not load, so gorag.New fails and chat falls back to the Python
// worker exactly as it did before the registry existed. Silently serving the ENVIRONMENT's corpus instead
// would make the Admin surface and the answers disagree about which corpus is in force.
func TestResolveCorpora_ABrokenPrimaryIsReportedAndStillAssigned(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	ctx := context.Background()
	writeValidSnapshot(t, filepath.Join(root, "corpus.db")) // the environment's corpus IS fine
	if err := store.SeedCorpora(ctx, []storage.CorpusRow{
		{ID: "broken", Label: "Broken export", Path: "missing.db", Role: "primary", Kind: "docs"},
	}); err != nil {
		t.Fatal(err)
	}
	buf := captureLog(t)
	resolved := resolveCorpora(cfg, store)
	if resolved.GoRAGSnapshot != resolvedIn(t, root, "missing.db") {
		t.Fatalf("primary = %q, want the administered path even though it is broken", resolved.GoRAGSnapshot)
	}
	logged := buf.String()
	if !strings.Contains(logged, "UNAVAILABLE") || !strings.Contains(logged, "broken") {
		t.Errorf("a broken primary was not announced; log was:\n%s", logged)
	}
}

// TestResolveCorpora_EveryRowIsProbedIncludingInactiveOnes: an operator diagnosing a failed refresh needs
// to see the corpus that went bad even when it is parked.
func TestResolveCorpora_EveryRowIsProbedIncludingInactiveOnes(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	ctx := context.Background()
	writeValidSnapshot(t, filepath.Join(root, "corpus.db"))
	if err := store.SeedCorpora(ctx, []storage.CorpusRow{
		{ID: "live", Label: "Docs", Path: "corpus.db", Role: "primary", Kind: "docs"},
		{ID: "parked", Label: "Parked", Path: "gone.db", Role: "inactive", Kind: "docs"},
	}); err != nil {
		t.Fatal(err)
	}
	buf := captureLog(t)
	resolveCorpora(cfg, store)
	logged := buf.String()
	if !strings.Contains(logged, `"parked"`) {
		t.Errorf("an inactive corpus was not probed; log was:\n%s", logged)
	}
	if !strings.Contains(logged, `"live"`) || !strings.Contains(logged, "1 chunks") {
		t.Errorf("the serving corpus was not described; log was:\n%s", logged)
	}
}

// TestResolveCorpora_EachCorpusIsAnnouncedExactlyOnce. Probing costs ~130 ms per corpus against the real
// snapshots, and every announcement is an event in a 5000-entry console ring that answers get diagnosed
// from — so saying the same thing twice costs both time and a slot that a real event wanted.
//
// Found by mutation: seeding unconditionally rather than only on an empty registry still RESOLVES correctly,
// because SeedCorpora refuses and the re-read returns the same rows. The only symptom is every corpus being
// probed and announced twice, which nothing noticed.
func TestResolveCorpora_EachCorpusIsAnnouncedExactlyOnce(t *testing.T) {
	cfg, store, root := corporaFixture(t)
	writeValidSnapshot(t, filepath.Join(root, "corpus.db"))
	writeValidSnapshot(t, filepath.Join(root, "emails.db"))
	resolveCorpora(cfg, store) // seed on the first boot

	buf := captureLog(t)
	resolveCorpora(cfg, store) // a second boot, with the registry already populated
	for _, id := range []string{seedPrimaryID, seedEscalationID} {
		if got := strings.Count(buf.String(), `"`+id+`"`); got != 1 {
			t.Errorf("corpus %s announced %d times, want exactly 1; log was:\n%s", id, got, buf.String())
		}
	}
	// And the first boot must not double-announce either, which is the same bug one call earlier.
	cfg2, store2, root2 := corporaFixture(t)
	writeValidSnapshot(t, filepath.Join(root2, "corpus.db"))
	writeValidSnapshot(t, filepath.Join(root2, "emails.db"))
	firstBoot := captureLog(t)
	resolveCorpora(cfg2, store2)
	if got := strings.Count(firstBoot.String(), `"`+seedPrimaryID+`"`); got != 1 {
		t.Errorf("on first boot the primary was announced %d times, want 1; log was:\n%s", got, firstBoot.String())
	}
}

// TestResolveCorpora_AnUnreadableRegistryKeepsTheEnvironment: no failure in this path may cost the gateway
// its corpus.
func TestResolveCorpora_AnUnreadableRegistryKeepsTheEnvironment(t *testing.T) {
	cfg, store, _ := corporaFixture(t)
	// A SIDE connection, so no test-only accessor has to exist on the production store.
	side, err := sql.Open("sqlite", cfg.SQLitePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := side.ExecContext(context.Background(), `DROP TABLE corpora`); err != nil {
		t.Fatal(err)
	}
	if err := side.Close(); err != nil {
		t.Fatal(err)
	}
	buf := captureLog(t)
	resolved := resolveCorpora(cfg, store)
	if resolved.GoRAGSnapshot != "corpus.db" || resolved.EmailsSnapshot != "emails.db" {
		t.Fatalf("an unreadable registry changed the corpus paths: %q / %q",
			resolved.GoRAGSnapshot, resolved.EmailsSnapshot)
	}
	if !strings.Contains(buf.String(), "unreadable") {
		t.Errorf("the degradation was silent; log was:\n%s", buf.String())
	}
}

// TestResolveCorpora_AnInvalidSeedSetIsRefusedWhole: seeding must not write a set the registry's own rules
// reject, or the next boot reads rows nothing can validate.
func TestResolveCorpora_AnInvalidSeedSetIsRefused(t *testing.T) {
	cfg, store, _ := corporaFixture(t)
	// The same file in both slots: one corpus cannot be its own escalation tier.
	cfg.EmailsSnapshot = cfg.GoRAGSnapshot
	buf := captureLog(t)
	resolved := resolveCorpora(cfg, store)
	rows, _ := store.Corpora(context.Background())
	if len(rows) != 0 {
		t.Fatalf("an invalid seed set was written: %+v", rows)
	}
	if resolved.GoRAGSnapshot != "corpus.db" {
		t.Errorf("a refused seed changed the corpus path to %q", resolved.GoRAGSnapshot)
	}
	if !strings.Contains(buf.String(), "refusing to seed") {
		t.Errorf("the refusal was silent; log was:\n%s", buf.String())
	}
}

// assertSameFile fails unless both paths name one file on disk.
func assertSameFile(t *testing.T, what, want, got string) {
	t.Helper()
	wantInfo, err := os.Stat(want)
	if err != nil {
		t.Fatalf("%s: cannot stat the expected file %q: %v", what, want, err)
	}
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatalf("%s: the resolved path %q does not exist (expected %q): %v", what, got, want, err)
	}
	if !os.SameFile(wantInfo, gotInfo) {
		t.Errorf("%s = %q, which is a DIFFERENT file from the one searched before (%q)", what, got, want)
	}
}

// resolvedIn builds the path ResolvePath would return for a name inside root — the resolved root joined to
// the name, so an expectation does not differ from the result by a symlink alone.
func resolvedIn(t *testing.T, root, name string) string {
	t.Helper()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(resolvedRoot, name)
}

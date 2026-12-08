// Brutal table over Probe: every reason code, each produced by a corpus someone could actually ship.
//
// The reason codes are what the Admin surface renders and what the console filters on, so a probe that
// returns the RIGHT availability with the WRONG reason is still a bug — an operator told "unreadable" when
// the real cause is an embedding-model mismatch will go looking for a corrupt file. Every case below
// therefore asserts the reason, not just the boolean.
package corpus

import (
	"database/sql"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"patronus/pkg/rag"
)

const testEmbedModel = "qwen3-embedding:0.6b"

// writeSnapshot builds a snapshot with the real exported schema. Kept local rather than shared with
// pkg/rag's helper: these tests must fail if pkg/rag's schema drifts away from what the exporter writes,
// and sharing a fixture would hide exactly that.
func writeSnapshot(t *testing.T, path string, schemaVersion int, model string, vectors [][]float32) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE chunks (id TEXT PRIMARY KEY, doc_id TEXT DEFAULT '',
		source TEXT DEFAULT '', text TEXT DEFAULT '', vector BLOB, dim INTEGER);
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatal(err)
	}
	for i, vec := range vectors {
		if _, err := db.Exec(
			`INSERT INTO chunks (id, source, text, vector, dim) VALUES (?,?,?,?,?)`,
			string(rune('a'+i)), "document", "a grounded sentence", encodeLE(vec), len(vec)); err != nil {
			t.Fatal(err)
		}
	}
	meta := map[string]string{
		"schema_version": itoa(schemaVersion),
		"dim":            itoa(len(vectors[0])),
		"row_count":      itoa(len(vectors)),
	}
	if model != "" {
		meta["embedding_model"] = model
	}
	for key, value := range meta {
		if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`, key, value); err != nil {
			t.Fatal(err)
		}
	}
}

func encodeLE(vec []float32) []byte {
	out := make([]byte, 4*len(vec))
	for i, v := range vec {
		binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(v))
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

// goodCorpus writes a snapshot that passes everything, as the baseline each case breaks in one way.
func goodCorpus(t *testing.T, root, name string) Ref {
	t.Helper()
	writeSnapshot(t, filepath.Join(root, name), rag.SnapshotSchemaVersion, testEmbedModel,
		[][]float32{{1, 0, 0}, {0, 1, 0}})
	return Ref{ID: "corpus-docs", Label: "Docs", Path: name, Role: RolePrimary, Kind: KindDocs}
}

func TestProbe_AWellFormedCorpusIsAvailableAndDescribesItself(t *testing.T) {
	root := t.TempDir()
	status := Probe(root, goodCorpus(t, root, "corpus.db"), testEmbedModel)
	if !status.Available || status.Reason != ReasonAvailable {
		t.Fatalf("a good corpus probed as (%v, %s): %s", status.Available, status.Reason, status.Detail)
	}
	if status.Chunks != 2 || status.Dim != 3 || status.EmbeddingModel != testEmbedModel {
		t.Errorf("probe misread the corpus: %+v", status)
	}
	if status.SizeBytes <= 0 {
		t.Error("a probe of a real file must report its size")
	}
	if status.ResolvedPath != filepath.Join(mustResolve(t, root), "corpus.db") {
		t.Errorf("ResolvedPath = %q, want the absolute path inside the root", status.ResolvedPath)
	}
	// Both numbers travel: chunks, and the documents they came from. A single count under a bare source label
	// is what made the Admin panel read 315 salesforce.case chunks as 315 cases.
	if got := status.Sources["document"]; got.Chunks != 2 {
		t.Errorf("source counts = %+v, want document chunks:2", status.Sources)
	}
	// The identity fields must survive the probe: the Admin surface renders them from the Status, and a
	// probe that returned a zeroed Ref would render an unnamed row.
	if status.ID != "corpus-docs" || status.Role != RolePrimary || status.Kind != KindDocs {
		t.Errorf("the probe lost the ref's identity: %+v", status.Ref)
	}
}

func TestProbe_TheModelComparisonIsCaseInsensitiveLikeTheLoader(t *testing.T) {
	root := t.TempDir()
	ref := goodCorpus(t, root, "corpus.db")
	if status := Probe(root, ref, strings.ToUpper(testEmbedModel)); !status.Available {
		t.Fatalf("the loader compares the model case-insensitively; the probe must agree: %s", status.Detail)
	}
	// Trailing whitespace in the configured model is an environment-variable artefact, not a mismatch.
	if status := Probe(root, ref, "  "+testEmbedModel+"  "); !status.Available {
		t.Fatalf("a padded configured model must not read as a mismatch: %s", status.Detail)
	}
}

func TestProbe_EveryUnavailableReasonIsNamedCorrectly(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, root string) Ref
		want  Reason
	}{
		{"a path outside the root", func(t *testing.T, root string) Ref {
			ref := goodCorpus(t, root, "corpus.db")
			ref.Path = "../escaped.db"
			return ref
		}, ReasonOutsideRoot},

		{"no file there", func(t *testing.T, root string) Ref {
			return Ref{ID: "x", Label: "X", Path: "absent.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonMissing},

		{"a directory where a corpus should be", func(t *testing.T, root string) Ref {
			if err := os.Mkdir(filepath.Join(root, "adir.db"), 0o755); err != nil {
				t.Fatal(err)
			}
			return Ref{ID: "x", Label: "X", Path: "adir.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonNotAFile},

		{"not a database at all", func(t *testing.T, root string) Ref {
			if err := os.WriteFile(filepath.Join(root, "text.db"), []byte("not sqlite"), 0o600); err != nil {
				t.Fatal(err)
			}
			return Ref{ID: "x", Label: "X", Path: "text.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonUnreadable},

		{"sqlite but not ours", func(t *testing.T, root string) Ref {
			path := filepath.Join(root, "other.db")
			db, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`CREATE TABLE unrelated (x TEXT)`); err != nil {
				t.Fatal(err)
			}
			db.Close()
			return Ref{ID: "x", Label: "X", Path: "other.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonUnreadable},

		{"a schema version this build does not read", func(t *testing.T, root string) Ref {
			writeSnapshot(t, filepath.Join(root, "future.db"), rag.SnapshotSchemaVersion+1, testEmbedModel,
				[][]float32{{1, 0, 0}})
			return Ref{ID: "x", Label: "X", Path: "future.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonSchemaMismatch},

		{"an unstamped snapshot is refused, never assumed", func(t *testing.T, root string) Ref {
			writeSnapshot(t, filepath.Join(root, "unstamped.db"), rag.SnapshotSchemaVersion, "",
				[][]float32{{1, 0, 0}})
			return Ref{ID: "x", Label: "X", Path: "unstamped.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonEmbedModelUnstamped},

		{"a different latent space", func(t *testing.T, root string) Ref {
			writeSnapshot(t, filepath.Join(root, "bge.db"), rag.SnapshotSchemaVersion, "bge-m3",
				[][]float32{{1, 0, 0}})
			return Ref{ID: "x", Label: "X", Path: "bge.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonEmbedModelMismatch},

		{"readable, ours, right model, but empty", func(t *testing.T, root string) Ref {
			path := filepath.Join(root, "empty.db")
			writeSnapshot(t, path, rag.SnapshotSchemaVersion, testEmbedModel, [][]float32{{1, 0, 0}})
			execOn(t, path, `DELETE FROM chunks`)
			execOn(t, path, `UPDATE meta SET value = '0' WHERE key = 'row_count'`)
			return Ref{ID: "x", Label: "X", Path: "empty.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonInvariantViolated},

		{"a truncated vector", func(t *testing.T, root string) Ref {
			path := filepath.Join(root, "ragged.db")
			writeSnapshot(t, path, rag.SnapshotSchemaVersion, testEmbedModel, [][]float32{{1, 0, 0}, {0, 1, 0}})
			execOn(t, path, `UPDATE chunks SET vector = X'0000' WHERE id = 'a'`)
			return Ref{ID: "x", Label: "X", Path: "ragged.db", Role: RolePrimary, Kind: KindDocs}
		}, ReasonInvariantViolated},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			status := Probe(root, tc.setup(t, root), testEmbedModel)
			if status.Available {
				t.Fatalf("%s probed as AVAILABLE: %+v", tc.name, status)
			}
			if status.Reason != tc.want {
				t.Fatalf("reason = %q, want %q (detail: %s)", status.Reason, tc.want, status.Detail)
			}
			if strings.TrimSpace(status.Detail) == "" {
				t.Error("an unavailable corpus must carry prose saying why — the reason token alone is not actionable")
			}
			// Sources is rendered by the UI; a nil map would be a panic on write and an awkward nil check on read.
			if status.Sources == nil {
				t.Error("Status.Sources must never be nil")
			}
		})
	}
}

// TestProbe_AnUnmatchedModelIsCheckedBeforeInvariants pins the ORDER of two reasons that can both apply.
// A corpus in the wrong latent space is useless regardless of its row-level integrity, and the mismatch is
// the actionable fact — so it must be the reason reported.
func TestProbe_AnUnmatchedModelIsCheckedBeforeInvariants(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "both.db")
	writeSnapshot(t, path, rag.SnapshotSchemaVersion, "bge-m3", [][]float32{{1, 0, 0}, {0, 1, 0}})
	execOn(t, path, `UPDATE chunks SET text = '' WHERE id = 'a'`) // also an invariant violation
	status := Probe(root, Ref{ID: "x", Label: "X", Path: "both.db", Role: RolePrimary, Kind: KindDocs}, testEmbedModel)
	if status.Reason != ReasonEmbedModelMismatch {
		t.Fatalf("reason = %q, want the model mismatch to win: %s", status.Reason, status.Detail)
	}
	// The problems must still be CARRIED even though they are not the headline, or the Admin surface cannot
	// show an operator everything that is wrong in one pass.
	if len(status.Problems) == 0 {
		t.Error("the probe dropped the invariant problems it found")
	}
}

// TestProbe_NoExpectedModelSkipsTheModelCheck covers the registry listing a corpus before the gateway has
// an embedder configured — the check is skipped, not failed, and the model is still reported.
func TestProbe_NoExpectedModelSkipsTheModelCheck(t *testing.T) {
	root := t.TempDir()
	writeSnapshot(t, filepath.Join(root, "bge.db"), rag.SnapshotSchemaVersion, "bge-m3", [][]float32{{1, 0, 0}})
	status := Probe(root, Ref{ID: "x", Label: "X", Path: "bge.db", Role: RoleInactive, Kind: KindDocs}, "")
	if !status.Available {
		t.Fatalf("with no configured model there is nothing to mismatch: %s", status.Detail)
	}
	if status.EmbeddingModel != "bge-m3" {
		t.Errorf("EmbeddingModel = %q; the snapshot's own stamp must still be reported", status.EmbeddingModel)
	}
}

func execOn(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

// mustResolve mirrors ResolvePath's contract: the FILE, not a spelling of it. On macOS t.TempDir() hands
// back a /var/... path that is really /private/var/..., so an expectation built with filepath.Abs alone
// would differ from the probe's answer by a symlink and nothing else.
func mustResolve(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}

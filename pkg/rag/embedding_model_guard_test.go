// Regression tests for the snapshot embedding-model guard.
//
// BUSINESS PURPOSE: the loader used to assume "bge-m3" when a snapshot recorded no embedding model,
// turning a MISSING stamp into a confident claim about the vectors. That guess was unfalsifiable:
// bge-m3 and qwen3-embedding:0.6b are both 1024-dim and no row records which produced it, so a wrong
// guess degrades retrieval silently instead of failing (spike_29 §9.8). These pin the refusal.
// CRITICALITY LEVEL: HIGH - a mis-stamped corpus is undetectable downstream.
package rag

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadSnapshotWithModel_MissingEmbeddingModelMetaIsNamedNotGuessed is the regression test for the
// bge-m3 guess. writeTestSnapshot deliberately writes only schema_version, so meta has no
// embedding_model - exactly the pre-stamp snapshot the old code silently labelled bge-m3.
func TestLoadSnapshotWithModel_MissingEmbeddingModelMetaIsNamedNotGuessed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unstamped.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
		{id: "a", source: "document", vec: []float32{1, 0, 0}},
	})

	_, err := LoadSnapshotWithModel(path, "qwen3-embedding:0.6b")
	if err == nil {
		t.Fatal("an unstamped snapshot must be refused when a model is expected, not guessed")
	}
	message := err.Error()
	if !strings.Contains(message, "records no embedding model") {
		t.Errorf("error should say the snapshot records no model; got: %v", message)
	}
	if !strings.Contains(message, "export-snapshot") {
		t.Errorf("error should name the fix (re-export); got: %v", message)
	}
	// The old message claimed the snapshot's model WAS bge-m3. Asserting its absence is what stops the
	// guess being reintroduced as a "helpful" default.
	if strings.Contains(message, "snapshot embedding model \"bge-m3\"") {
		t.Errorf("error must not assert the snapshot claims bge-m3 - that was the guess; got: %v", message)
	}
}

// TestLoadSnapshot_WithoutAnExpectedModelStillLoadsAnUnstampedSnapshot pins the compatibility half:
// LoadSnapshot passes expected="" and must keep working, or every caller that does not care about the
// latent space (tools, tests) breaks. This is the boundary case of the new guard.
func TestLoadSnapshot_WithoutAnExpectedModelStillLoadsAnUnstampedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unstamped.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
		{id: "a", source: "document", vec: []float32{1, 0, 0}},
	})
	store, err := LoadSnapshot(path)
	if err != nil {
		t.Fatalf("expected no model => no embedding check; got %v", err)
	}
	if len(store.Rows) != 1 {
		t.Fatalf("want 1 row, got %d", len(store.Rows))
	}
}

// TestCheckEmbeddingModel_BothSidesOfTheComparison walks the threshold rather than one happy case: an
// exact match, a case-insensitive match (EqualFold is deliberate), and a genuine mismatch.
func TestCheckEmbeddingModel_BothSidesOfTheComparison(t *testing.T) {
	cases := []struct {
		name          string
		stored        string
		expected      string
		wantErr       bool
		wantMentioned string
	}{
		{name: "exact", stored: "qwen3-embedding:0.6b", expected: "qwen3-embedding:0.6b"},
		{name: "case-insensitive", stored: "QWEN3-Embedding:0.6B", expected: "qwen3-embedding:0.6b"},
		{name: "mismatch names the stored model", stored: "bge-m3", expected: "qwen3-embedding:0.6b",
			wantErr: true, wantMentioned: "bge-m3"},
		{name: "no expectation skips the check", stored: "anything", expected: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "stamped.db")
			writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
				{id: "a", source: "document", vec: []float32{1, 0, 0}},
			})
			stampEmbeddingModel(t, path, c.stored)

			_, err := LoadSnapshotWithModel(path, c.expected)
			if c.wantErr && err == nil {
				t.Fatalf("stored=%q expected=%q: want an error", c.stored, c.expected)
			}
			if !c.wantErr && err != nil {
				t.Fatalf("stored=%q expected=%q: want no error, got %v", c.stored, c.expected, err)
			}
			if c.wantMentioned != "" && !strings.Contains(err.Error(), c.wantMentioned) {
				t.Errorf("error should name the stored model %q; got: %v", c.wantMentioned, err)
			}
		})
	}
}

// stampEmbeddingModel adds the meta row writeTestSnapshot omits, so a test can exercise a STAMPED
// snapshot without duplicating the schema builder.
func stampEmbeddingModel(t *testing.T, path, model string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES ('embedding_model', ?)`, model); err != nil {
		t.Fatal(err)
	}
}

// Cross-language contract between the Python exporter and the Go snapshot loader.
//
// BUSINESS PURPOSE: export_snapshot.py WRITES the snapshot and pkg/rag READS it, with no shared schema
// artifact between them. The version constant and the meta keys are therefore a handshake maintained by
// convention in two languages — and a silent disagreement means the gateway refuses every freshly built
// corpus at boot, or (worse) reads a key the exporter stopped writing.
// CRITICALITY LEVEL: HIGH. DEPENDS ON: services/ingest/src/patronus_ingest/export_snapshot.py.
package rag

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// exporterSource reads export_snapshot.py. A missing file fails the test rather than skipping: the whole
// point is to notice when the other side of the handshake moves.
func exporterSource(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "services", "ingest", "src", "patronus_ingest", "export_snapshot.py")
	bytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read the exporter at %s: %v (if it moved, re-point this contract test)", path, err)
	}
	return string(bytes)
}

// matchOnce extracts exactly one capture from source, failing when the anchor matched any other number of
// times. A cross-language assertion whose anchor has silently disappeared is worse than no assertion.
func matchOnce(t *testing.T, source, pattern string) string {
	t.Helper()
	found := regexp.MustCompile(pattern).FindAllStringSubmatch(source, -1)
	if len(found) != 1 {
		t.Fatalf("pattern %q matched %d times in export_snapshot.py, want exactly 1 — the anchor moved, so "+
			"re-point this test rather than deleting it", pattern, len(found))
	}
	return found[0][1]
}

// TestSnapshotSchemaVersionAgreesWithTheExporter pins the constant whose disagreement stops the gateway
// loading any newly exported corpus.
func TestSnapshotSchemaVersionAgreesWithTheExporter(t *testing.T) {
	raw := matchOnce(t, exporterSource(t), `(?m)^SCHEMA_VERSION = (\d+)$`)
	exporterVersion, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("exporter SCHEMA_VERSION %q is not an integer: %v", raw, err)
	}
	if exporterVersion != SnapshotSchemaVersion {
		t.Errorf("export_snapshot.SCHEMA_VERSION = %d but pkg/rag.SnapshotSchemaVersion = %d; the loader "+
			"compares these for EQUALITY, so every exported snapshot would be refused at boot",
			exporterVersion, SnapshotSchemaVersion)
	}
}

// TestEveryMetaKeyTheLoaderReadsIsWrittenByTheExporter walks the handshake from the reading side. A key
// the loader reads but the exporter never writes is a guaranteed boot failure (or, for an optional key,
// a silent fallback) — and nothing else in either tree would catch it.
func TestEveryMetaKeyTheLoaderReadsIsWrittenByTheExporter(t *testing.T) {
	source := exporterSource(t)
	// Keys read by pkg/rag/corpus.go (schema_version, embedding_model), pkg/rag/verify.go (dim,
	// row_count — it cross-checks the exporter's claim against the actual row count) and pkg/ingest/store.go.
	for _, key := range []string{"schema_version", "embedding_model", "dim", "row_count"} {
		if !strings.Contains(source, fmt.Sprintf("(%q, ", key)) {
			t.Errorf("the loader reads meta key %q but export_snapshot.py never writes it", key)
		}
	}
}

// TestTheLoaderReadsNoMetaKeyOutsideTheDeclaredSet is the reverse direction: it fails when someone adds a
// new meta read to the Go loader without extending the test above, which is how the handshake drifts.
func TestTheLoaderReadsNoMetaKeyOutsideTheDeclaredSet(t *testing.T) {
	declared := map[string]bool{"schema_version": true, "embedding_model": true, "dim": true, "row_count": true}
	keyPattern := regexp.MustCompile(`FROM meta WHERE key\s*=\s*'([a-z_]+)'`)
	for _, dir := range []string{".", filepath.Join("..", "ingest")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("reading %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("reading %s: %v", name, err)
			}
			for _, match := range keyPattern.FindAllStringSubmatch(string(body), -1) {
				if !declared[match[1]] {
					t.Errorf("%s reads meta key %q, which this contract test does not cover — add it to "+
						"`declared` AND to the exporter-side check so the handshake stays asserted",
						filepath.Join(dir, name), match[1])
				}
			}
		}
	}
}

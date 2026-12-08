package rag

import (
	"database/sql"
	"encoding/binary"
	"math"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// encodeVecLE mirrors Python export_snapshot.encode_vector (struct.pack("<Nf", ...)): little-endian
// float32. If the Go decoder and this encoder agree, the Python↔Go BLOB contract holds bit-for-bit.
func encodeVecLE(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

type testRow struct {
	id, source string
	vec        []float32
}

// writeTestSnapshot builds a snapshot DB with the exact schema export_snapshot.py writes.
func writeTestSnapshot(t *testing.T, path string, schemaVersion int, rows []testRow) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE chunks (id TEXT PRIMARY KEY, doc_id TEXT DEFAULT '', source TEXT DEFAULT '',
		case_number TEXT DEFAULT '', title TEXT DEFAULT '', uri TEXT DEFAULT '', image TEXT DEFAULT '',
		text TEXT DEFAULT '', context TEXT DEFAULT '', surface TEXT DEFAULT '', vector BLOB, dim INTEGER);
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO chunks (id, source, vector, dim) VALUES (?,?,?,?)`,
			r.id, r.source, encodeVecLE(r.vec), len(r.vec)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?)`, schemaVersion); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSnapshotDecodesVectorsBitExact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus.db")
	// Values chosen to catch endianness/precision bugs: a fraction, a negative, a tiny value.
	writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
		{id: "a", source: "document", vec: []float32{0.1, -2.5, 3.75}},
		{id: "b", source: "salesforce.case", vec: []float32{1, 0, 0}},
	})
	store, err := LoadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(store.Rows))
	}
	// float32 values must decode to their exact float64 promotions.
	want := []float64{float64(float32(0.1)), float64(float32(-2.5)), float64(float32(3.75))}
	for i, w := range want {
		if store.Rows[0].Vector[i] != w {
			t.Errorf("vector[%d] = %v, want %v (bit-exact float32→float64)", i, store.Rows[0].Vector[i], w)
		}
	}
}

func TestLoadSnapshotDenseSearchAndScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, []testRow{
		{id: "near", source: "salesforce.case", vec: []float32{1, 0}},
		{id: "orth", source: "salesforce.case", vec: []float32{0, 1}},
		{id: "doc", source: "document", vec: []float32{1, 0}},
	})
	store, err := LoadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	hits := store.DenseSearch([]float64{1, 0}, 5, "salesforce.case")
	if len(hits) != 2 || hits[0].ID != "near" {
		t.Fatalf("nearest-first + case scope: got %+v", hits)
	}
	if !approx(hits[0].Distance, 0.0) || !approx(hits[1].Distance, 1.0) {
		t.Errorf("distances = %v, %v; want 0, 1", hits[0].Distance, hits[1].Distance)
	}
}

func TestLoadSnapshotRejectsSchemaMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion+1, []testRow{{id: "a", source: "d", vec: []float32{1}}})
	if _, err := LoadSnapshot(path); err == nil {
		t.Error("a future schema_version must be rejected, not silently mis-read")
	}
}

func TestLoadSnapshotEmptyFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus.db")
	writeTestSnapshot(t, path, SnapshotSchemaVersion, nil)
	if _, err := LoadSnapshot(path); err == nil {
		t.Error("an empty snapshot should error, not return a usable-looking empty store")
	}
}

func TestDecodeVectorLengthGuard(t *testing.T) {
	if _, err := decodeVector([]byte{0, 0, 0}, 1); err == nil { // 3 bytes for a 1-float (4-byte) vector
		t.Error("a blob whose length != dim*4 must error")
	}
}

// FiguresNearVec returns only the target document's figures, nearest-first, deduped by image (nearest copy
// kept), capped at maxN; degenerate inputs yield nil without panicking.
func TestFiguresNearVec(t *testing.T) {
	near := []float64{1, 0}
	store := &Store{Rows: []Hit{
		{ID: "a#fig1", Source: "document.figure", DocID: "A", Image: "a1.png", Vector: []float64{1, 0}},     // nearest
		{ID: "a#fig2", Source: "document.figure", DocID: "A", Image: "a2.png", Vector: []float64{0.9, 0.1}}, // near
		{ID: "a#fig3", Source: "document.figure", DocID: "A", Image: "a3.png", Vector: []float64{0.1, 0.9}}, // far (off-topic)
		{ID: "a#fig4", Source: "document.figure", DocID: "A", Image: "a1.png", Vector: []float64{0.8, 0.2}}, // DUP image, farther copy
		{ID: "b#fig1", Source: "document.figure", DocID: "B", Image: "b1.png", Vector: []float64{1, 0}},     // OTHER doc — excluded
		{ID: "a-text", Source: "document", DocID: "A", Text: "words", Vector: []float64{1, 0}},              // text — excluded
	}}

	got := store.FiguresNearVec("A", near, 2)
	if len(got) != 2 || got[0].Image != "a1.png" || got[1].Image != "a2.png" {
		t.Fatalf("want [a1.png a2.png] (doc A, nearest-first, capped), got %+v", got)
	}
	for _, h := range got {
		if h.DocID != "A" || h.Source != "document.figure" {
			t.Errorf("only doc A figures allowed, got %+v", h)
		}
	}
	// The duplicate image is deduped (the nearer copy kept), even when maxN admits more.
	seen := map[string]int{}
	for _, h := range store.FiguresNearVec("A", near, 10) {
		seen[h.Image]++
	}
	if seen["a1.png"] != 1 {
		t.Errorf("a1.png must be deduped, appeared %d times", seen["a1.png"])
	}
	// Degenerate: empty query, maxN<=0, unknown doc -> no figures, no panic.
	if len(store.FiguresNearVec("A", nil, 2)) != 0 {
		t.Error("empty query should yield no figures")
	}
	if len(store.FiguresNearVec("A", near, 0)) != 0 {
		t.Error("maxN<=0 should yield no figures")
	}
	if len(store.FiguresNearVec("MISSING", near, 2)) != 0 {
		t.Error("unknown doc should yield no figures")
	}
}

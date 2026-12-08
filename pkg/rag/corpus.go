// Corpus store — loads the SQLite snapshot exported by the Python ingestion
// (services/ingest .../export_snapshot.py) and runs exact cosine search over it in memory.
//
// BUSINESS PURPOSE: the Go side of the Python→Go corpus contract. Ingestion writes chunks + metadata +
// float32-LE vector BLOBs to SQLite; this loads every row into memory (SQLite is transport, not the
// search index) and reproduces LanceDB's cosine `_distance = 1 − cos` exactly, so a hit's Distance is
// directly comparable to the Python `_distance` (grounding floor included).
// CRITICALITY: HIGH. Uses the pure-Go modernc.org/sqlite driver (no cgo — deliberately; cgo is what
// killed the LanceDB-native path).
package rag

import (
	"cmp"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// SnapshotSchemaVersion must match export_snapshot.SCHEMA_VERSION; a mismatch is a hard error rather
// than a silent mis-read of a format this loader does not understand.
const SnapshotSchemaVersion = 1

// Store is the in-memory corpus: the exported rows, searched by exact cosine.
type Store struct {
	Rows []Hit
	// entity registry (case numbers + document codes present in Rows) for grounded reference resolution,
	// built lazily on first use so a test that constructs &Store{Rows: …} directly works unchanged.
	reg     *EntityRegistry
	regOnce sync.Once
}

// Entities returns the corpus entity registry, building it once on first use.
func (s *Store) Entities() *EntityRegistry {
	s.regOnce.Do(func() { s.reg = NewEntityRegistry(s.Rows) })
	return s.reg
}

// LoadSnapshot opens the SQLite snapshot at path, validates its schema version, and loads every chunk
// row (metadata + decoded vector) into memory. Read-only; the file is never written.
func LoadSnapshot(path string) (*Store, error) {
	return LoadSnapshotWithModel(path, "")
}

// LoadSnapshotWithModel opens the SQLite snapshot and validates both schema version and embedding model latent space.
func LoadSnapshotWithModel(path, expectedModel string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()

	if err := checkSchemaVersion(db); err != nil {
		return nil, err
	}
	if err := checkEmbeddingModel(db, expectedModel); err != nil {
		return nil, err
	}

	rows, err := db.Query(`SELECT id, doc_id, source, case_number, title, uri, image, text, context,
	                              surface, vector, dim FROM chunks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	s := &Store{}
	for rows.Next() {
		var h Hit
		var blob []byte
		var dim int
		if err := rows.Scan(&h.ID, &h.DocID, &h.Source, &h.CaseNumber, &h.Title, &h.URI, &h.Image,
			&h.Text, &h.Context, &h.Surface, &blob, &dim); err != nil {
			return nil, err
		}
		vec, err := decodeVector(blob, dim)
		if err != nil {
			return nil, fmt.Errorf("chunk %q: %w", h.ID, err)
		}
		h.Vector = vec
		s.Rows = append(s.Rows, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(s.Rows) == 0 {
		return nil, fmt.Errorf("snapshot %s has no chunks", path)
	}
	return s, nil
}

func checkSchemaVersion(db *sql.DB) error {
	var v int
	err := db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).Scan(&v)
	if err != nil {
		return fmt.Errorf("reading snapshot schema_version: %w", err)
	}
	if v != SnapshotSchemaVersion {
		return fmt.Errorf("snapshot schema_version %d != supported %d", v, SnapshotSchemaVersion)
	}
	return nil
}

func checkEmbeddingModel(db *sql.DB, expected string) error {
	if expected == "" {
		return nil
	}
	var stored string
	err := db.QueryRow(`SELECT value FROM meta WHERE key = 'embedding_model'`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		// This used to assume "bge-m3", which turned a MISSING stamp into a confident claim about the
		// vectors. bge-m3 and qwen3-embedding:0.6b are both 1024-dim and no row records its embedder, so
		// the guess was unfalsifiable: it either matched by luck or produced a mismatch error naming a
		// model the snapshot never actually claimed. Refuse and say what to do instead.
		return fmt.Errorf("snapshot records no embedding model (exported before meta.embedding_model existed): "+
			"re-export it with 'export-snapshot --embed-model %s'; the loader will not guess, because both "+
			"candidate embedders are 1024-dim and a wrong guess is undetectable downstream", expected)
	} else if err != nil {
		return fmt.Errorf("reading snapshot embedding_model: %w", err)
	}
	if !strings.EqualFold(stored, expected) {
		return fmt.Errorf("snapshot embedding model %q does not match configured %q: run 'go run cmd/reembed/main.go' first", stored, expected)
	}
	return nil
}

// decodeVector decodes a little-endian float32 BLOB into []float64 — the exact inverse of Python's
// struct.pack("<Nf", ...) in export_snapshot.encode_vector. float32→float64 is exact (no precision
// added or lost), so the vectors are bit-for-bit what LanceDB stored.
func decodeVector(blob []byte, dim int) ([]float64, error) {
	if len(blob) != dim*4 {
		return nil, fmt.Errorf("vector blob is %d bytes, expected dim*4 = %d", len(blob), dim*4)
	}
	v := make([]float64, dim)
	for i := 0; i < dim; i++ {
		bits := binary.LittleEndian.Uint32(blob[i*4:])
		v[i] = float64(math.Float32frombits(bits))
	}
	return v, nil
}

// DenseSearch returns the top-k rows by ascending cosine distance (nearest first), each with Distance
// set — mirroring store.search(...).distance_type("cosine"). `sourceFilter`, when non-empty, PRE-filters
// to rows whose Source equals it (the cases-only scope; "" = deep search over the whole corpus).
//
// The O(N·D) cosine scan is the query-time bottleneck (measured 128 ms over 60k vectors single-threaded)
// and embarrassingly parallel, so it is sharded across cores. Each worker scores a contiguous slice into
// a per-row slot — no shared write — so the result is identical to (and as deterministic as) the
// sequential scan; the sort and its ID tie-break are unchanged.
func (s *Store) DenseSearch(query []float64, k int, sourceFilter string) []Hit {
	if k <= 0 || len(s.Rows) == 0 {
		return nil
	}
	n := len(s.Rows)
	dist := make([]float64, n)
	scoreShard := func(start, end int) {
		for i := start; i < end; i++ {
			if !sourceInScope(s.Rows[i].Source, sourceFilter) {
				dist[i] = math.Inf(1) // filtered out — a real cosine distance is finite (in [0,2])
				continue
			}
			dist[i] = 1.0 - cosine(query, s.Rows[i].Vector)
		}
	}
	workers := runtime.GOMAXPROCS(0)
	if perWorkerFloor := (n + 1023) / 1024; workers > perWorkerFloor {
		workers = perWorkerFloor // ≥~1k rows per worker; tiny corpora (and tests) run single-threaded
	}
	if workers <= 1 {
		scoreShard(0, n)
	} else {
		shard := (n + workers - 1) / workers
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			start := w * shard
			end := start + shard
			if end > n {
				end = n
			}
			if start >= end {
				break
			}
			wg.Add(1)
			go func(start, end int) {
				defer wg.Done()
				scoreShard(start, end)
			}(start, end)
		}
		wg.Wait()
	}

	// Sort INDICES, not the rows — a Hit carries several strings, so copying all N to sort them was a
	// big chunk of the tail. We sort ints and materialize only the k winners.
	idx := make([]int, 0, n)
	for i := range s.Rows {
		if !math.IsInf(dist[i], 1) {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return nil
	}
	// Ascending distance; ties break on ID so the order is deterministic (IDs are unique → total order).
	slices.SortFunc(idx, func(a, b int) int {
		if c := cmp.Compare(dist[a], dist[b]); c != 0 {
			return c
		}
		return cmp.Compare(s.Rows[a].ID, s.Rows[b].ID)
	})
	if k > len(idx) {
		k = len(idx)
	}
	out := make([]Hit, k)
	for i := 0; i < k; i++ {
		out[i] = s.Rows[idx[i]]
		out[i].Distance = dist[idx[i]]
	}
	return out
}

// FiguresNearVec returns up to maxN of docID's figure chunks — the ones nearest to query (topic-relevant),
// deduped by image (nearest copy kept). Email drafting uses it because the diluted "draft an email…" prompt
// vector under-ranks a document's figures in the shared dense pool; scanning the document's OWN figures
// directly is robust and cheap (one pass over the rows).
//
// BUSINESS PURPOSE: attach the on-topic screenshots to an email draft. CRITICALITY: LOW (read-only, best-
// effort). DEPENDS ON: chunk rows carrying vectors + Image.
func (s *Store) FiguresNearVec(docID string, query []float64, maxN int) []Hit {
	if maxN <= 0 || len(query) == 0 || docID == "" {
		return nil
	}
	var figs []Hit
	for i := range s.Rows {
		r := &s.Rows[i]
		if r.Source != "document.figure" || r.DocID != docID || strings.TrimSpace(r.Image) == "" {
			continue
		}
		h := *r
		h.Distance = 1.0 - cosine(query, r.Vector)
		figs = append(figs, h)
	}
	slices.SortFunc(figs, func(a, b Hit) int {
		if c := cmp.Compare(a.Distance, b.Distance); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID) // deterministic tie-break
	})
	seen := make(map[string]bool)
	out := make([]Hit, 0, maxN)
	for _, h := range figs {
		img := strings.TrimSpace(h.Image)
		if seen[img] {
			continue
		}
		seen[img] = true
		out = append(out, h)
		if len(out) >= maxN {
			break
		}
	}
	return out
}

// FigureByImage returns the (cleaned) figure for an image filename, or ok=false if no figure chunk carries it.
// The Canvas fallback uses it to surface a curated part schematic with its REAL corpus caption/title even when
// that figure was not among the answer's retrieved figures — a grounded lookup, not an injected diagram. First
// matching row wins (image copies share a caption).
//
// BUSINESS PURPOSE: ground the Canvas schematic's provenance. CRITICALITY: LOW (read-only, best-effort).
func (s *Store) FigureByImage(image string) (Figure, bool) {
	image = strings.TrimSpace(image)
	if image == "" {
		return Figure{}, false
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		if r.Source == "document.figure" && strings.TrimSpace(r.Image) == image {
			return Figure{Image: image, Caption: figureCaption(r.Text), Title: strings.TrimSpace(r.Title)}, true
		}
	}
	return Figure{}, false
}

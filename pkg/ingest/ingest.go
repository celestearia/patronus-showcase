// Ingest orchestration: cleaned markdown dir -> normalize -> chunk + figures -> batched/concurrent embed
// -> SQLite snapshot that pkg/rag.LoadSnapshot consumes unchanged. No LanceDB, no cgo.
//
// BUSINESS PURPOSE: the Go replacement for the Python document-ingest path (services/ingest ingest-docs).
// Retrieval parity is proven in spike_13; chunk + normalize + figure parity in spike_14. This is the
// promoted, production form of that engine.
// CRITICALITY: HIGH.
package ingest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Options configures a document ingest run.
type Options struct {
	Dir         string // directory of cleaned *.md documents (with sibling .json sidecars)
	Out         string // SQLite snapshot to write
	OllamaURL   string
	EmbedModel  string
	Limit       int  // max docs (0 = all)
	Batch       int  // texts per Ollama /api/embed request
	Concurrency int  // concurrent embedding batches
	DocBatch    int  // docs processed + written per streaming pass (0 = default; bounds memory at scale)
	WithFigures bool // also ingest vision-described figures as document.figure chunks
	WithTables  bool // also extract structured tables into the doc_tables container
	Clean       bool // scrub emails (PII policy)
}

const defaultDocBatch = 1000

// Result reports what a run produced.
type Result struct {
	Docs, TextChunks, FigureChunks, Rows int
	Tables, TableRows                    int // structured tables written into the container
	Out                                  string
}

// IngestDocuments runs the document path end-to-end and writes the snapshot.
func IngestDocuments(ctx context.Context, opts Options) (Result, error) {
	files, err := filepath.Glob(filepath.Join(opts.Dir, "*.md"))
	if err != nil {
		return Result{}, err
	}
	slices.Sort(files)
	if opts.Limit > 0 && len(files) > opts.Limit {
		files = files[:opts.Limit]
	}
	if len(files) == 0 {
		return Result{}, fmt.Errorf("no .md files in %s", opts.Dir)
	}
	docBatch := opts.DocBatch
	if docBatch < 1 {
		docBatch = defaultDocBatch
	}

	emb := newEmbedder(opts.OllamaURL, opts.EmbedModel)
	writer, err := NewSnapshotWriter(opts.Out)
	if err != nil {
		return Result{}, err
	}
	writer.EmbeddingModel = opts.EmbedModel // the loader refuses an unstamped snapshot
	defer writer.Abort()                    // no-op after a successful Finalize; cleans the temp DB on any early return

	// Stream in doc-batches: normalize + chunk (+ figures) a batch, embed it concurrently, write it, then
	// release it before the next batch. This keeps memory bounded regardless of corpus size (40k+ emails)
	// and caps how much is in flight to Ollama at once — the whole-corpus-in-memory pass did neither.
	var textN, figN int
	var allTables []DocTable // collected per batch, written once the snapshot exists (see below)
	for start := 0; start < len(files); start += docBatch {
		end := start + docBatch
		if end > len(files) {
			end = len(files)
		}
		var rows []Row
		for _, path := range files[start:end] {
			md, err := os.ReadFile(path)
			if err != nil {
				return Result{}, err
			}
			doc := NormalizeDocument(string(md), path, opts.Clean)
			for _, ch := range ChunkDocument(doc.ID, doc.Text, maxChars, overlap) {
				rows = append(rows, Row{ID: ch.ID, DocID: doc.ID, Source: doc.Source,
					Title: doc.Title, URI: doc.URI, Text: ch.Text, Surface: ClassifySurface(ch.Text)})
				textN++
			}
			if opts.WithFigures {
				figs := FigureChunks(path, doc, opts.Clean)
				rows = append(rows, figs...)
				figN += len(figs)
			}
			if opts.WithTables {
				allTables = append(allTables, DocTables(path, doc, docKindFor(path))...)
			}
		}
		if len(rows) == 0 {
			continue
		}
		texts := make([]string, len(rows))
		for i := range rows {
			texts[i] = rows[i].Text
		}
		vecs, err := embedAll(ctx, emb.embedBatch, texts, opts.Batch, opts.Concurrency)
		if err != nil {
			return Result{}, err
		}
		for i := range rows {
			rows[i].Vector = vecs[i]
		}
		if err := writer.AddRows(rows); err != nil {
			return Result{}, err
		}
	}

	n, err := writer.Finalize()
	if err != nil {
		return Result{}, err
	}
	// Tables are written AFTER Finalize, into the snapshot now at its final path. They must not go through
	// the streaming writer: a table is keyed by document, not by chunk batch, and the container has to be
	// replaced per-doc rather than appended to. Writing here — inside IngestDocuments rather than in a
	// separate CLI — is what stops a plain `go run ./cmd/ingest` from silently shipping an empty container.
	tableN, tableRowN, err := writeTablesToSnapshot(opts.Out, allTables)
	if err != nil {
		return Result{}, fmt.Errorf("writing table container: %w", err)
	}
	return Result{Docs: len(files), TextChunks: textN, FigureChunks: figN, Rows: n,
		Tables: tableN, TableRows: tableRowN, Out: opts.Out}, nil
}

// docKindFor labels the cleaner's own extracted tables by the ORIGINAL source file the sidecar came from.
// The cleaner pulls them from docx <w:tbl> and xlsx worksheets; the cleaned .md stem keeps the original
// extension when the source had one, so a spreadsheet's tables are not mislabelled as a Word document's.
func docKindFor(mdPath string) string {
	if strings.Contains(strings.ToLower(filepath.Base(mdPath)), ".xlsx") {
		return SourceXlsx
	}
	return SourceDocx
}

// writeTablesToSnapshot opens the finalized snapshot and replaces each document's tables. Returns the
// number of tables and data rows written.
func writeTablesToSnapshot(path string, tables []DocTable) (int, int, error) {
	if len(tables) == 0 {
		return 0, 0, nil
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return 0, 0, err
	}
	defer db.Close()
	if err := EnsureTableSchema(db); err != nil {
		return 0, 0, err
	}
	byDoc := map[string][]DocTable{}
	order := []string{}
	for _, t := range tables {
		if _, seen := byDoc[t.DocID]; !seen {
			order = append(order, t.DocID)
		}
		byDoc[t.DocID] = append(byDoc[t.DocID], t)
	}
	var nTables, nRows int
	for _, docID := range order {
		st, err := ReplaceDocumentTables(db, docID, byDoc[docID])
		if err != nil {
			return nTables, nRows, err
		}
		nTables += st.Tables
		nRows += st.Rows
	}
	return nTables, nRows, nil
}

// embedAll embeds texts by splitting them into batches of `batchSize` and sending up to `concurrency`
// batches at once — batching amortizes HTTP round-trips, concurrency keeps the GPU fed. Order-preserving
// (each batch writes its own output-slice range); the first error cancels the rest and aborts.
func embedAll(ctx context.Context, embedBatch func(context.Context, []string) ([][]float32, error),
	texts []string, batchSize, concurrency int) ([][]float32, error) {
	if batchSize < 1 {
		batchSize = 1
	}
	if concurrency < 1 {
		concurrency = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	out := make([][]float32, len(texts))
	sem := make(chan struct{}, concurrency)
	errCh := make(chan error, (len(texts)/batchSize)+1)
	var wg sync.WaitGroup

	for start := 0; start < len(texts); start += batchSize {
		end := start + batchSize
		if end > len(texts) {
			end = len(texts)
		}
		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			vecs, err := embedBatch(ctx, texts[start:end])
			if err != nil {
				errCh <- err
				cancel()
				return
			}
			for i, v := range vecs {
				out[start+i] = v // distinct index range per batch — no lock needed
			}
		}(start, end)
	}
	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		return nil, err
	}
	return out, nil
}

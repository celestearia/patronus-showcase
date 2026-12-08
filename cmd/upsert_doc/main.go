// cmd/upsert_doc — safely upserts a single markdown document into an existing SQLite corpus snapshot.
//
// BUSINESS PURPOSE: Ingest canonical product primer and high-level documents into the production snapshot
// without wiping the database or dropping existing Salesforce case threads.
// CRITICALITY: HIGH. Updates the production knowledge base (data/patronus_corpus.db).
// INTERCONNECTIONS: Uses pkg/ingest and pkg/rag embedder; read by pkg/rag.LoadSnapshot.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"math"
	"os"

	"patronus/pkg/config"
	"patronus/pkg/ingest"
	"patronus/pkg/rag"
)

func main() {
	fs := flag.NewFlagSet("upsert_doc", flag.ExitOnError)
	file := fs.String("file", "", "path to markdown file to upsert (required)")
	docID := fs.String("doc-id", "", "canonical document ID (e.g. doc:doc-000-acme-primer) (required)")
	title := fs.String("title", "", "document title (required)")
	surface := fs.String("surface", "platform_architecture", "corpus surface category")
	dbPath := fs.String("db", "data/patronus_corpus.db", "SQLite snapshot to update")
	ollama := fs.String("ollama", config.StringFromEnv("OLLAMA_URL", "http://localhost:11434"), "Ollama base URL")
	model := fs.String("embed-model", config.StringFromEnv("EMBED_MODEL", "qwen3-embedding:0.6b"), "embedding model")
	_ = fs.Parse(os.Args[1:])

	if *file == "" || *docID == "" || *title == "" {
		fmt.Fprintln(os.Stderr, "error: --file, --doc-id, and --title are required")
		os.Exit(2)
	}

	content, err := os.ReadFile(*file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error reading file %q: %v\n", *file, err)
		os.Exit(1)
	}

	ctx := context.Background()
	emb := rag.NewOllamaEmbedder(*ollama, *model)

	chunks := ingest.ChunkDocument(*docID, string(content), 1800, 200)
	if len(chunks) == 0 {
		fmt.Fprintf(os.Stderr, "error: document produced 0 chunks\n")
		os.Exit(1)
	}

	rows := make([]ingest.Row, 0, len(chunks))
	for _, ch := range chunks {
		vec64, err := emb.Embed(ctx, ch.Text)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error embedding chunk %s: %v\n", ch.ID, err)
			os.Exit(1)
		}
		if len(vec64) != 1024 {
			fmt.Fprintf(os.Stderr, "error: vector dimension %d != 1024\n", len(vec64))
			os.Exit(1)
		}
		vec32 := make([]float32, len(vec64))
		for i, v := range vec64 {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				fmt.Fprintf(os.Stderr, "error: vector contains NaN/Inf\n")
				os.Exit(1)
			}
			vec32[i] = float32(v)
		}

		rows = append(rows, ingest.Row{
			ID:         ch.ID,
			DocID:      *docID,
			Source:     "document",
			CaseNumber: "",
			Title:      *title,
			URI:        "",
			Image:      "",
			Text:       ch.Text,
			Context:    *title,
			Surface:    *surface,
			Vector:     vec32,
		})
	}

	if err := ingest.UpsertDocumentChunks(*dbPath, *docID, rows); err != nil {
		fmt.Fprintf(os.Stderr, "error upserting chunks: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Successfully upserted %d chunks for %q into %s\n", len(rows), *docID, *dbPath)
	warnStaleTables(*dbPath, *docID)
}

// warnStaleTables reports structured tables still stored for a document whose chunks were just replaced.
// This tool upserts hand-supplied chunks and has no sidecar to re-extract from, so it CANNOT refresh them
// — and deleting them would destroy data with no way to regenerate it. Surfacing the mismatch is the
// honest option: silence here would leave the container claiming tables for content that has changed.
func warnStaleTables(dbPath, docID string) {
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		return
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM doc_tables WHERE doc_id = ?`, docID).Scan(&n); err != nil {
		return // container absent (a pre-feature snapshot) — nothing to be stale
	}
	if n > 0 {
		fmt.Fprintf(os.Stderr,
			"warning: %d structured table(s) for %q were NOT refreshed (this tool has no sidecar to "+
				"re-extract from). Re-run: go run ./cmd/tables --sync <cleaned-dir>\n", n, docID)
	}
}

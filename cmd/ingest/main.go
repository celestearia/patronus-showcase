// cmd/ingest — the Go document-ingest CLI: cleaned markdown -> SQLite snapshot for the Go RAG (pkg/rag).
//
//	ingest --dir <cleaned-md-dir> --out patronus_corpus.db --embed-model <model> [--ollama URL]
//	       [--figures] [--tables=false] [--batch 16] [--concurrency 4] [--limit N] [--no-clean]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"patronus/pkg/config"
	"patronus/pkg/ingest"
)

func main() {
	fs := flag.NewFlagSet("ingest", flag.ExitOnError)
	dir := fs.String("dir", "", "directory of cleaned *.md documents (required)")
	out := fs.String("out", "patronus_corpus.db", "SQLite snapshot to write")
	ollama := fs.String("ollama", config.StringFromEnv("OLLAMA_URL", "http://localhost:11434"), "Ollama base URL")
	model := fs.String("embed-model", config.StringFromEnv("EMBED_MODEL", ""), "embedding model (required; no default — a guess corrupts the corpus)")
	figures := fs.Bool("figures", false, "also ingest vision-described figures (document.figure chunks)")
	tables := fs.Bool("tables", true, "extract structured tables into the doc_tables container")
	batch := fs.Int("batch", 16, "texts per Ollama /api/embed request")
	conc := fs.Int("concurrency", 3, "concurrent embedding batches (bounds Ollama memory)")
	docBatch := fs.Int("doc-batch", 1000, "docs embedded + written per streaming pass (bounds memory at scale)")
	limit := fs.Int("limit", 0, "max docs (0 = all)")
	noClean := fs.Bool("no-clean", false, "skip PII (email) scrubbing")
	_ = fs.Parse(os.Args[1:])

	if *dir == "" {
		fmt.Fprintln(os.Stderr, "error: --dir is required")
		os.Exit(2)
	}
	// Refuse up front rather than after chunking every document. There is deliberately no default: both
	// candidate embedders are 1024-dim and nothing records which produced a row, so a guessed model
	// corrupts the corpus in a way no downstream check can see (the same stance as export-snapshot).
	if strings.TrimSpace(*model) == "" {
		fmt.Fprintln(os.Stderr, "error: --embed-model is required (or set EMBED_MODEL); there is no default, "+
			"because a wrong embedder writes vectors into the wrong latent space undetectably")
		os.Exit(2)
	}
	res, err := ingest.IngestDocuments(context.Background(), ingest.Options{
		Dir: *dir, Out: *out, OllamaURL: *ollama, EmbedModel: *model, Limit: *limit,
		Batch: *batch, Concurrency: *conc, DocBatch: *docBatch, WithFigures: *figures, WithTables: *tables, Clean: !*noClean,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	fmt.Printf("ingested %d doc(s) -> %d text + %d figure = %d chunk(s) -> %s\n",
		res.Docs, res.TextChunks, res.FigureChunks, res.Rows, res.Out)
}

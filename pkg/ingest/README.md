# pkg/ingest — Go document ingestion

The Go replacement for the Python document-ingest path (`services/ingest` `ingest-docs`). Turns cleaned
Markdown (from `services/mika_cleaner`) into the SQLite corpus snapshot that [`pkg/rag`](../rag) reads —
no LanceDB, no pyarrow, no cgo.

Promoted from `spike_14_go_ingestion_feasibility`,
which proves **byte-identical `(id, source, text)`** vs the Python pipeline across text and figure chunks,
at ~5× the speed.

## Pipeline

```
cleaned .md (+ .json sidecar)
  → NormalizeDocument   strip boilerplate sections, title, email scrub, stable doc_id   (normalize.go)
  → ChunkDocument       rune-exact greedy paragraph packing + header prefix             (chunk.go)
  → FigureChunks        sidecar vision descriptions → document.figure chunks (dedup)    (figures.go)
  → embed               batched /api/embed + bounded concurrent batches                 (embed.go)
  → WriteSnapshot       float32-LE vectors, atomic temp+rename                           (store.go)
```

`IngestDocuments(ctx, Options)` is the entry point; `cmd/ingest` is the CLI wrapper.

## Why it's faster

The embedding handler is where Go pays off: it **batches** many chunks per Ollama `/api/embed` request
*and* runs several batches **concurrently** (bounded pool). Measured 4.5× over sequential single-calls
(the Python approach) with **byte-identical vectors** — batching is pure throughput, zero drift. Sweet
spot on this hardware: `--batch 16 --concurrency 4` (higher settings are GPU-bound and don't help).

## Usage

```bash
go build -o ingest ./cmd/ingest
./ingest --dir <cleaned-md-dir> --out patronus_corpus.db --figures
#   --ollama URL  --embed-model bge-m3  --batch 16  --concurrency 4  --limit N  --no-clean
```

The output snapshot is consumed directly by `pkg/rag.LoadSnapshot`.

## Contract

The SQLite schema is the Python↔Go corpus contract, shared with `services/ingest/.../export_snapshot.py`
(Python writer), `pkg/rag/corpus.go` (Go reader), and `store.go` (this writer): a `chunks` table
(metadata + `vector` BLOB = little-endian float32, `dim` per row) + a `meta` table (`schema_version`,
`dim`, `row_count`). Bump `schemaVersion` in lockstep across all three on any change.

## Scope

**Done (document path):** normalize, chunk, figures, batched embed, SQLite store — all parity-proven.
**Deferred:** the salesforce **case-thread** normalize path (no case data in the current corpus),
contextual **enrich** (optional per-chunk LLM context), and **entities** (disclosure UI). See the spike §5.

## Tests

`go test -race ./pkg/ingest/...` — chunk (rune/unicode/hard-split), normalize (section strip / slug /
email), figures (dedup / sidecar / scrub), and the batched embedder (order + concurrency-bound +
error-propagation, via an injected fake). End-to-end parity harnesses live in the spike.

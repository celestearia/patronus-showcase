# Case Study — Go vs Python RAG: benchmarking two engines, and why we rebuilt the query path

**Status**: Reference (findings + rationale). Decision recorded in [ADR-0016](../../adr/0016-go-query-rag-cosine-sqlite.md).
**Evidence**: spikes 12 /
13 / 14;
plan [`go-rag-rewrite.md`](../../plans/infra/go-rag-rewrite.md). Numbers are from the real 5,479-chunk
manual corpus and a 2,000-email ingest run (mailbox content never surfaced — counts/timings only).

---

## 1. TL;DR

We reimplemented the Patronus query-time RAG in **Go** (in-memory exact cosine + BM25 over a SQLite
snapshot) and benchmarked it against the incumbent **Python** engine (LanceDB + FastAPI worker). Findings:

- **Retrieval is at parity or exact.** Dense retrieval **100%** identical to LanceDB; full hybrid pipeline
  **0.97** Jaccard. The only divergence is BM25 (**0.83**), which is LanceDB engine internals we cannot see.
- **The "Go is faster" story is mostly handler design, not the language.** Go ingest was ~5× faster than
  the *naive* Python ingest — but once we gave Python the same batching + concurrency, **Python matched Go
  (41.6 s vs 42 s** on 2,000 emails). Embedding is I/O-bound; the language is not the differentiator.
- **LanceDB was over-engineered for our scale.** Its ANN + disk-backed value never activated (thousands of
  vectors), while its FTS cost us tokenizer divergence *and* a per-doc index-rebuild bottleneck. Exact
  cosine over SQLite is simpler, exact, faster here, and cgo-free.
- **We cut the query path over to Go by default; Python is the permanent backup.**

---

## 2. Context — why we did this

It started as a "rewrite the RAG in Go as a fun challenge" and turned into a real evaluation because each
step **challenged a presumption** and the evidence kept saying "go further":

1. *"Can Go match the Python retrieval?"* → yes, exactly (spike 13).
2. *"Is ingestion genuinely Python-shaped?"* → no; the hard parts (PDF/VLM) are already Go, the rest is
   ~635 LOC of stdlib (spike 14).
3. *"Is Go actually faster, or is that the handler?"* → the handler; optimized Python ties Go.
4. *"Do we even need LanceDB?"* → not at this scale.

The governing discipline throughout: **assume the code is wrong until adversarial tests prove otherwise.**
Notably, *every* failure the test passes surfaced was in a harness or a hand-computed expectation — never
in the ported algorithm. That is the strongest signal the port is faithful.

## 3. The two engines

|                 | Python (incumbent)                                 | Go (this work)                                                                  |
| :-------------- | :------------------------------------------------- | :------------------------------------------------------------------------------ |
| Retrieval store | **LanceDB** (ANN vectors + Tantivy BM25 FTS) | **SQLite snapshot** → loaded to RAM; **exact cosine** + Okapi BM25 |
| Fusion / select | intent-α, RRF+, MMR (`retriever.py`)            | identical constants, ported (`pkg/rag`)                                       |
| Generation      | Ollama (ornith), FastAPI worker                    | Ollama (ornith),`pkg/gorag`                                                   |
| Ingest          | normalize→chunk→embed→LanceDB                   | normalize→chunk→figures→embed→SQLite (`pkg/ingest`)                       |
| Deps            | lancedb, pyarrow (cgo/native)                      | pure Go (snowball, modernc sqlite) —**no cgo**                           |

## 4. Methodology

- **Staged parity** (retrieval): compare **chunk IDs** — not LLM text, which is non-deterministic — at
  three isolated stages (dense / BM25 / full), feeding Go the *same* bge-m3 query vectors Python computed,
  so the dense leg is apples-to-apples.
- **Ingest parity**: run the same documents/emails through both, diff `(id, source, text)` chunk-for-chunk;
  vectors compared byte-for-byte.
- **Cutover validation**: same corpus, Go answers vs Python worker answers over a query set — refusal
  agreement + retrieval overlap + answer quality + latency.
- **Hermetic gate**: `TestGoRAGParity` (hash embedder + fixtures, no Ollama) locks the deterministic layers
  in CI.

## 5. Findings — retrieval

| Stage                   | Result                             | Note                                                   |
| :---------------------- | :--------------------------------- | :----------------------------------------------------- |
| **Dense**         | **100%** exact chunk-IDs     | Go flat cosine == LanceDB, chunk-for-chunk             |
| **BM25**          | **0.83** Jaccard             | Okapi (Go) vs Tantivy (LanceDB) — the sole divergence |
| **Full pipeline** | **0.97** Jaccard             | all divergence traces to the BM25 leg feeding RRF+     |
| Retrieval latency       | dense ~2×, bm25 ~3× faster in Go | apples-to-apples (same query vectors)                  |

**The BM25 story.** A naive whitespace tokenizer gave **0.46**. Reading LanceDB's *live* FTS config
(`base_tokenizer=simple, stem=English, remove_stop_words, ascii_folding, max_token_length=40`) and
replicating that pipeline in Go — Snowball English stemmer + the 33-word stop list — lifted it to **0.83**.
The residual to 1.00 is engine internals a pure-Go reimpl cannot see (LanceDB's **fieldnorm quantization**
and exact stop list). Because RRF+ is rank-position sensitive, that 0.83 is what pulls the full pipeline to
0.97; everything else is exact.

**Why not just use LanceDB's own FTS from Go (Lane B)?** We probed `lancedb-go` v0.1.2 end-to-end: it links,
`Connect`/`OpenTable` open the real corpus, but **`FullTextSearch` returns "not currently supported"** and
**`VectorSearch` panics** in its bundled Rust `lance-encoding 0.37.0` (our file, written by Python
`lancedb 0.37.1`, uses a newer on-disk encoding). No newer release exists. Empirically closed; revisit when
`lancedb-go` ships FTS + a lance bump.

## 6. Findings — ingestion (the handler-vs-language lesson)

Same 2,000 emails / 2,140 chunks:

| Engine / handler                                                  | Embed rate   | Total ingest     |
| :---------------------------------------------------------------- | :----------- | :--------------- |
| Python — original (sequential`/api/embeddings`, per-doc write) | 7.4 chunks/s | ~5–6 min        |
| Python — + batched`/api/embed` + threads                       | 53 chunks/s  | 191 s            |
| Python — +**batched LanceDB write** (one FTS build)        | 53 chunks/s  | **41.6 s** |
| **Go** — batched + concurrent + one SQLite transaction     | 51 chunks/s  | **42 s**   |

Two bottlenecks, both **design not language**: (1) embedding is I/O-bound, so the GIL releases on the
network call and a `ThreadPoolExecutor` + batched `/api/embed` parallelizes exactly like Go's goroutines;
(2) `write_chunks` rebuilt the entire Tantivy FTS index on every call, so the per-doc loop rebuilt it 2,000
times (~150 s) — one batched write fixes it. With both fixed, **Python ties Go**, vectors byte-identical.

Document-path ingest parity (separate check): **byte-identical `(id, source, text)` for 341/341 chunks**
(text + `document.figure`), Go vs Python.

## 7. Findings — cutover validation

Go RAG vs the Python worker on the identical corpus (12 retrieval + 3 answer queries):

- **Refusal agreement: 12/12 (100%)** — both answer/refuse the same queries, incl. off-topic and
  corpus-gaps.
- **Retrieval overlap: 0.972** Jaccard.
- **Answer quality**: on a corpus-gap query both correctly said the procedure isn't present and cited the
  **same 3 docs**; on an answerable query both grounded + cited the same source.
- **Latency**: Go ~8–10 s vs Python ~12–17 s per answer.

## 8. LanceDB vs cosine + SQLite — the scale trade-off

The decision is almost entirely **corpus size** (and RAM). Exact cosine is O(N); an ANN index is the point
of a vector DB, but only pays off once O(N) hurts.

| Corpus (D=1024, float32) | Exact-cosine latency/query | Vectors in RAM    |
| :----------------------- | :------------------------- | :---------------- |
| 5K chunks (today)        | microseconds               | ~20 MB            |
| 100K                     | ~1–5 ms                   | ~400 MB           |
| 1M                       | ~50–100 ms                | ~4 GB             |
| 10M                      | ~1 s (too slow)            | ~40 GB (RAM wall) |

**Below ~1M vectors: in-memory exact wins** — simpler, exact (no ANN recall loss), fast enough, cgo-free,
deterministic, and full control over fusion/tokenizer/guardrails. **Above ~1–10M or past RAM: LanceDB**
(ANN + disk-backed) becomes necessary. Patronus's bounded corpus (manuals + cases + the whole 41K-email
mailbox ≈ 50–100K chunks, ~200–400 MB) sits comfortably in the first regime.

What LanceDB genuinely gives (and we forgo): sub-linear ANN, larger-than-RAM storage, built-in hybrid FTS,
incremental/versioned updates, scalar indexes. What cosine+SQLite gives: exactness, small-scale speed, no
cgo/version-skew (which literally dead-ended Lane B), determinism, and total control.

## 9. Decisions & why

| Decision                                                               | Why                                                                                       |
| :--------------------------------------------------------------------- | :---------------------------------------------------------------------------------------- |
| **Query RAG in Go, exact cosine + SQLite**                       | 100% dense parity, ~2× faster, exact (no ANN recall loss), cgo-free; corpus fits in RAM. |
| **Exported SQLite snapshot** (not LanceDB-native)                | Lane B (`lancedb-go`) is empirically closed (no FTS, encoding panic).                   |
| **Faithful Snowball BM25 tokenizer**                             | closes 0.46→0.83; the residual is unreachable engine internals.                          |
| **Batched + concurrent embed, batched write — in both engines** | the speed gap was handler design; fixing it makes the Python backup fast too.             |
| **Keep Python worker as the permanent backup**                   | a safety net; its LanceDB path also feeds the snapshot export.                            |
| **Multi-path surfaces = heuristic v1**                           | no labelled surface set yet; honest about the ceiling.                                    |

## 10. What we'd revisit

- **Scale past ~1M vectors / RAM** → ANN + disk-backed store (LanceDB, or a matured `lancedb-go`); our
  in-memory BM25 (also O(N)/query) would then want a real inverted index (Tantivy/Bleve) regardless.
- **`lancedb-go` maturity** (FTS + a lance-encoding bump) reopens the native-store option and would take
  BM25 parity to 1.00.
- **Surface classifier** → a validated model to lift the multi-path layer above heuristic v1.

## 11. Lessons

1. **Assume-it's-wrong found only harness/test bugs, never ported-code bugs** — the strongest evidence the
   port is faithful, and a template for future ports.
2. **Handler design beats language for I/O-bound work.** "Go is faster" was batching + concurrency, which
   Python matches; don't attribute a handler win to a runtime.
3. **Empirical beats presumption.** Every "obvious" assumption (ingestion is Python-shaped, Go is faster,
   we need LanceDB) was wrong on inspection. Measure the thing.

## Reproduce

`services/ingest/validate_go_cutover.py` (cutover), the spike-13 staged benchmark + spike-14
`parity.py`/`normalize_parity.py`/`ingest_parity.py` (parity), `go test -race ./pkg/rag/... ./pkg/ingest/... ./pkg/retrieval/...` (+ `TestGoRAGParity`). All need only a local venv + Ollama; no corpus content is emitted.

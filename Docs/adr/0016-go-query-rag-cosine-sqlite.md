---
status: accepted
date: 2026-08-20
deciders: Project Lead
supersedes:
superseded-by:
amends: 0005
---

# ADR-0016 — Query-time RAG in Go: exact cosine + SQLite (LanceDB → backup)

## Status

`accepted`. **Amends [ADR-0005](0005-storage-split-lancedb-sqlite.md)** — the corpus *query* path no longer
uses LanceDB; LanceDB is retained as the Python backup's store + the ingest source that feeds the snapshot.
The SQLite/session decision in ADR-0005 is unchanged. Evidence:
[go-vs-python-rag-case-study.md](../design/architecture/go-vs-python-rag-case-study.md).

## Context & Problem Statement

ADR-0005 chose LanceDB for the corpus on the premise that it "needs native vector ANN **and** BM25 hybrid
search." Rebuilding the RAG in Go to benchmark it (spikes 12–14) tested that premise on the real corpus and
found it does not hold at Patronus's scale: exact in-memory cosine reproduces LanceDB's dense retrieval
**100%** and is ~2× faster; the corpus (thousands of chunks, ~hundreds of MB even with the full mailbox)
fits comfortably in RAM, so ANN's sub-linear advantage never activates. Meanwhile the native-store route
from Go (`lancedb-go`) is empirically closed (no FTS in the FFI + a lance-encoding panic on our files).

## Decision Drivers

- Measured: 100% dense parity, 0.97 full-pipeline parity, ~2× retrieval speed, all in Go.
- Corpus fits in RAM; exact cosine is microseconds — ANN recall loss buys nothing here.
- `lancedb-go` cannot read our corpus and lacks FTS (spike 13 §8) — no cgo path exists.
- Ingest speed was **handler design, not language**: an optimized Python ingest ties Go (41.6 s vs 42 s).

## Considered Options

1. **Keep LanceDB, proxy queries to the Python worker** — status quo; a Python hop on the hot path.
2. **Go query RAG on LanceDB-native (`lancedb-go`)** — exact by construction, but empirically closed today.
3. **Go query RAG on an exported SQLite snapshot, exact cosine + Go BM25** — cgo-free, exact, fast at scale.

## Decision

Chosen: **option 3.** The query-time RAG runs in **Go** (`pkg/rag` + `pkg/retrieval`, served via
`pkg/gorag`) over a **SQLite corpus snapshot** loaded to memory, using **exact cosine** + a LanceDB-faithful
Okapi BM25. It is the **default** chat path (`PATRONUS_GO_RAG_SNAPSHOT`). The **Python worker + LanceDB are
retained as the permanent backup** (used on a missing snapshot or `off`); Python ingestion → LanceDB →
`export_snapshot` remains the bridge that produces the snapshot, alongside the Go ingest (`pkg/ingest`).

## Consequences

- **Good:** exact dense retrieval, ~2× faster, no cgo, deterministic + reproducible corpus, full control of
  fusion/tokenizer/guardrails, one language for the query path.
- **Cost:** BM25 is 0.83 (not 1.00) — LanceDB fieldnorm quantization we can't replicate; the corpus is a
  snapshot (re-export on change); surfaces for multi-path are a heuristic v1.
- **Revisit trigger:** measured on the full email mailbox — the original single-threaded scan did 60K
  vectors in 128 ms/query; a parallel scan + index-based top-k (no type changes) cut it to **~18 ms**,
  putting the interactive crossover back at **~1–2M vectors**. Past that, apply the remaining levers
  (float32 storage, SIMD) or move to an ANN + disk-backed store (a matured `lancedb-go`, or LanceDB). Case
  study §8 has the measured table.

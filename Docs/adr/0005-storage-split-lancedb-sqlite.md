---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# ADR-0005 — Storage Split: LanceDB Corpus + SQLite Sessions

## Status

`accepted`. Supersedes the single-`patronus.db` idea in plan.md v1.5.0 §3.

> **Amended by [ADR-0016](0016-go-query-rag-cosine-sqlite.md) (2026-08-20):** the corpus *query* path no
> longer uses LanceDB — benchmarking showed exact in-memory cosine over a SQLite snapshot matches LanceDB's
> dense retrieval 100% and is faster at our scale (ANN never activates below ~1M vectors). LanceDB is
> retained as the Python **backup** store and the ingest source that feeds the snapshot. The
> `patronus_corpus.db` snapshot below now describes the primary Go query store; the session-store split is
> unchanged. See [the case study](../design/architecture/go-vs-python-rag-case-study.md).

## Context & Problem Statement

The design has two very different data shapes — the retrieval corpus (append-heavy,
vector + full-text) and live chat state (transactional, mutable). The v1.5.0 spike
stored vectors as JSON text in SQLite and brute-force scanned them, which does not
scale and has no real ANN or BM25.

## Decision Drivers

- Corpus needs native vector ANN **and** BM25 hybrid search.
- Chat sessions need fast row-level transactional writes.
- Avoid two processes writing one store (locking/contention).

## Considered Options

1. **SQLite-only** with vectors-as-JSON — simplest, but no real ANN/BM25; O(N)/query.
2. **Pure LanceDB** — columnar/analytical, poor fit for mutable session state.
3. **Split: LanceDB + SQLite**, single writer each.

## Decision

Chosen: **split**. **LanceDB** (Python-owned) holds `documents`, `chunks`
(vector + BM25) and the future `training_examples`. **SQLite** (Go-owned) holds
`chat_sessions`, `chat_messages`. Each store has exactly one writer.

## Consequences

- 🟢 Right tool per job; native hybrid retrieval; no cross-process lock contention.
- 🔴 Citations cross a store boundary — Go persists the `chunk_id`s returned by `/retrieve`.
- ⚪ The v1.5.0 §3.2 schema splits: corpus DDL becomes LanceDB tables; only chat tables stay SQLite.

## Notes & Links

- Related: [ADR-0003](0003-service-topology.md), [Embeddings Model](../infrastructure/embeddings-model.md), [ADR-0008](0008-dual-lifecycle-sessions.md)
- Validated by: Spike 02
  (retrieval), Spike 03
  (training export)

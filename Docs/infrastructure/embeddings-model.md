---
status: superseded
date: 2026-07-23
deciders: Project Lead
superseded-by: Spike 26 / subconscious-reflex-engine.md (qwen3-embedding:0.6b)
---

# Embeddings = bge-m3 via Ollama

Former ADR: 0007.

## Status

**SUPERSEDED.** Spike 02 validated hybrid retrieval as designed here, and
Spike 26 then replaced the model itself:
`qwen3-embedding:0.6b` is the shipped embedder. It handles 2,000-word chunks where bge-m3 returns
HTTP 500, is ~2.4x faster, and keeps native 1024-dim parity. This record is kept for the decision
trail — the *shape* of the decision (embeddings via Ollama, stored beside a BM25 index) still holds;
the model named throughout does not. Do not build against the model choice below.

## Context & Problem Statement

Spike 01 used an MD5 bag-of-words hash as a stand-in "embedding" — it is lexical
overlap, not semantics. Real retrieval needs a real embedding model, and FSE queries
are heavy with exact identifiers (`E-402`, part numbers) as well as natural language.

## Decision Drivers

- Strong performance on technical, identifier-dense, multilingual text.
- One inference engine for both chat and embeddings (operational simplicity).
- Must pair cleanly with a BM25 index for hybrid retrieval.

## Considered Options

1. **bge-m3 via Ollama `/api/embeddings`** — reuses the serving engine.
2. **In-process sentence-transformers / MLX embedder** — more control, second runtime.

## Decision

Chosen: **bge-m3 via Ollama**, stored in LanceDB alongside a BM25 full-text index;
hybrid fusion + `bge-reranker-v2-m3`.

## Consequences

- 🟢 Consistent stack; strong retrieval on FSE-shaped text; hybrid handles both semantics and identifiers.
- 🔴 Embedding dim/normalization must match the LanceDB index config exactly.
- ⚪ Validated (or rejected) with scored eval queries in Spike 02 before build.

## Notes & Links

- Prerequisite: `ollama pull bge-m3`.
- Validated by: Spike 02. Related: [ADR-0005](../adr/0005-storage-split-lancedb-sqlite.md), [Inference Runtime](inference-runtime.md)

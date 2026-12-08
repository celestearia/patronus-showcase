---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# ADR-0002 — Corpus Before Model (Build Sequencing)

## Status

`accepted`. Sets the order of the entire build.

## Context & Problem Statement

The project's stated end goal is a fine-tuned local chatbot. But fine-tuning needs
training pairs, and nobody has a labelled set of "FSE question → ideal answer." The
realistic way to get one is to distil it from the corpus — which means the corpus,
ingestion, and chunking must exist first.

## Decision Drivers

- No training pairs exist yet; they must be generated from the corpus.
- Fine-tuning on a near-empty set yields a confidently wrong model.

## Considered Options

1. **Train first** — start fine-tuning immediately.
2. **Corpus first** — corpus → retrieval → eval → (later) training.

## Decision

Chosen: **corpus first**. Build order is ingestion → retrieval → eval set → training.
Training is the *last* step, not the first.

## Consequences

- 🟢 Fine-tuning, when it happens, trains on real distilled data with an eval gate.
- 🔴 The visible "chatbot" milestone waits behind retrieval quality.
- ⚪ Session capture must still be training-aware from day one — see [ADR-0008](0008-dual-lifecycle-sessions.md).

## Notes & Links

- Related: [ADR-0001](0001-rag-first-retrieval.md), [Eval Gate](../plans/design/eval-gate-before-training.md)

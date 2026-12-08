---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# ADR-0008 — Dual-Lifecycle Sessions + Training-Aware Capture

## Status

`accepted`. Shapes the session schema before any live chat is built on it.

## Context & Problem Statement

Chat sessions are both **live app state** and the **future training corpus**. An
earlier split treated them as throwaway state in SQLite. That is wrong: training
signal — whether an answer was actually good — can only be captured at interaction
time and **cannot be backfilled**.

## Decision Drivers

- Sessions serve live chat (fast, mutable) *and* feed fine-tuning (curated, versioned).
- The FSE's own corrections are the highest-quality training labels available — free if captured, gone if not.
- PII from customer interactions must be controllable before it enters a training set.

## Considered Options

1. **Sessions in SQLite only** — loses the training corpus.
2. **Sessions in LanceDB only** — bad fit for live mutable state.
3. **Two lifecycles** — live in SQLite, curated export to a LanceDB training table.

## Decision

Chosen: **two lifecycles**. Live capture in SQLite (Go-owned) records, per turn:
`query`, `answer`, `retrieved_chunk_ids`, `prompt_type`, `outcome_signal`
(accepted/edited/thumbs/sent-vs-draft), `edited_text`, `pii_flags`. A curation ETL
(filter → PII-redact → reshape to instruction pairs) exports to a LanceDB
`training_examples` table.

## Consequences

- 🟢 Training corpus accrues correctly from day one; FSE edits become gold labels.
- 🔴 PII handling and a retention/consent posture become required — a governance (not code) item.
- ⚪ "Design for training now, run training later" — the schema is built even though [ADR-0002](0002-corpus-before-model.md) defers the run.

## Notes & Links

- Validated by: Spike 03.
  Related: [ADR-0002](0002-corpus-before-model.md), [ADR-0005](0005-storage-split-lancedb-sqlite.md)

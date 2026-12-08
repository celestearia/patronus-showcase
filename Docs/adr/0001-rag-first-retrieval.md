---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# ADR-0001 — RAG for Facts, Fine-Tuning for Style

## Status

`accepted`. Governing principle for the assistant's design.

## Context & Problem Statement

The assistant must give an FSE answers they will repeat to a customer: part numbers,
error codes, protocol values. Two mechanisms can put domain knowledge into a model —
retrieval (RAG) or fine-tuning — and the project outline called it "training." The
two are not interchangeable.

## Decision Drivers

- Facts change and must never be hallucinated in front of a customer.
- Answers must be **citable** so an FSE can verify before repeating them.
- Domain tone/format (sounding like the organisation's FSE, email style) is also wanted.

## Considered Options

1. **Fine-tune only** — bake knowledge into weights.
2. **RAG only** — retrieve everything, generic base model.
3. **RAG for facts + fine-tuning for style** — each mechanism does what it is good at.

## Decision

Chosen: **RAG for facts, fine-tuning for style**. Retrieval carries volatile,
citable facts; fine-tuning (later) carries tone and fluency. A fine-tuned model that
also retrieves is the destination — not one or the other.

## Consequences

- 🟢 No hallucinated specs; fresh data without re-training; per-answer citations.
- 🔴 Retrieval quality becomes the make-or-break — see
  Spike 02.
- ⚪ Fine-tuning is deferred, not dropped — see [Fine-tune Target Model](../plans/design/finetune-target-model.md), [Training Backend](../plans/infra/training-backend.md).

## Notes & Links

- Related: [ADR-0002](0002-corpus-before-model.md), [ADR-0008](0008-dual-lifecycle-sessions.md)

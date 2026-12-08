---
status: proposed
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# Eval Gate Before Any Fine-Tune

Former ADR: 0011.

## Status

`proposed`. Recommended guardrail; awaiting sign-off.

## Context & Problem Statement

Fine-tuning can *degrade* a capable base model. Without a fixed, scored measure,
every training run is a guess about whether it helped or hurt.

## Decision Drivers

- Need to prove a fine-tune improved (or catch that it regressed) retrieval/answer quality.
- The measure must predate the first training run.

## Considered Options

1. **Eval after training** — score once a model exists.
2. **Eval before training** — a fixed question set gates every run.

## Decision

Chosen (proposed): **eval before training**. A fixed ~40-question set with known
answers, scored automatically, exists before the first fine-tune. It is seeded by the
scored eval queries built in Spike 02.

## Consequences

- 🟢 Training decisions become measured, not guessed; regressions are caught.
- 🔴 Up-front effort to author and maintain the question set.
- ⚪ The eval set doubles as a retrieval-quality regression guard during the RAG build.

## Notes & Links

- Seeded by: Spike 02. Related: [ADR-0002](../../adr/0002-corpus-before-model.md), [Fine-tune Target Model](finetune-target-model.md)

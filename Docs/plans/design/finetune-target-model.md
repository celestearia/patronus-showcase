---
status: deferred
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# Fine-Tune Target = Dense 8–14B Model

Former ADR: 0009.

## Status

`deferred`. Decided in principle; execution postponed until a corpus exists
([ADR-0002](../../adr/0002-corpus-before-model.md)).

## Context & Problem Statement

When fine-tuning happens, which base model? A fast 30B MoE was an early inference
pick, but the *training* goal changes the calculus.

## Decision Drivers

- MoE models are poorly supported by fine-tuning tooling (Unsloth/Axolotl).
- A dense 8–14B fits QLoRA comfortably in 64 GB unified memory.

## Considered Options

1. **30B MoE (e.g. qwen3:30b-a3b)** — fast inference, painful to fine-tune.
2. **Dense 8–14B (Qwen2.5-14B / Llama-3.1-8B)** — well-supported fine-tune target.

## Decision

Chosen (proposed): **dense 8–14B**. The training objective outweighs the MoE
inference-speed advantage.

## Consequences

- 🟢 Straightforward QLoRA path on the target hardware.
- 🔴 Slightly slower inference than a same-size MoE.
- ⚪ Revisit at the training phase; coupled to [Training Backend](../infra/training-backend.md).

## Notes & Links

- Related: [ADR-0001](../../adr/0001-rag-first-retrieval.md), [Training Backend](../infra/training-backend.md)

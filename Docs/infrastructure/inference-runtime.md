---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# Inference Runtime = Ollama

Former ADR: 0006.

## Status

`accepted`. Serves both chat and embeddings.

## Context & Problem Statement

The system needs a local runtime to *serve* the model (chat completions and
embeddings). Note this is **inference**, distinct from the *training* backend — an
earlier draft wrongly conflated the two by treating Ollama as part of training.

## Decision Drivers

- Local, OpenAI-compatible API so any frontend/orchestrator can attach.
- Easy model swapping without code changes.
- One engine for both chat and embeddings (`qwen3-embedding:0.6b`; `bge-m3` until Spike 26).

## Considered Options

1. **Ollama** — llama.cpp wrapper, OpenAI-compatible, trivial model management.
2. **llama.cpp directly** — more control, more plumbing.
3. **MLX serving** — native Apple Silicon; cleanest *if* training is also MLX.

## Decision

Chosen: **Ollama** for serving. The Python worker also calls its `/api/embeddings`
endpoint (see [Embeddings Model](embeddings-model.md)).

## Consequences

- 🟢 One engine, standard API, easy model swaps.
- 🔴 If fine-tuning lands via PyTorch, weights must be exported to GGUF to serve here.
- ⚪ An all-MLX path (train + serve) could later replace this — coupled to [Training Backend](../plans/infra/training-backend.md).

## Notes & Links

- Current local models observed for development: `ornith:latest` for the Patronus-trained
  Chat path, `qwen3-embedding:0.6b` for embeddings (was `bge-m3:latest` until Spike 26), and `gemma4:31b` as a memory-heavy general
  completion fallback that should not be the default local test model.
- The Go gateway default chat model is `ornith:latest` and calls Ollama `POST /api/generate`
  with streaming enabled, `think: false`, and a JSON schema `format` for the `patronus_answer`
  envelope. `think: false` is required for this model family so the structured answer lands in
  `response`, not Ollama's `thinking` field.
- Related: [Embeddings Model](embeddings-model.md), [Training Backend](../plans/infra/training-backend.md)

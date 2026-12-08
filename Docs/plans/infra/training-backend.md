---
status: open
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# Training Backend = MLX vs PyTorch

Former ADR: 0010.

## Status

`open`. No recommendation locked; resolve at the training phase. This revision adds the
selection plan, spike criteria, and Admin Settings monitoring contract.

## Context & Problem Statement

Which framework produces the fine-tuned weights, on an Apple M2 Max (64 GB)? Python
is mandatory for the *tooling*, but the framework beneath it is undecided — and the
mainstream QLoRA path has an Apple-Silicon wrinkle.

## Decision Drivers

- The hardware is Apple Silicon (unified memory, Metal).
- QLoRA's 4-bit path via **bitsandbytes is CUDA-centric and weak on MPS**.
- Tooling maturity vs hardware-native fit.

## Considered Options

1. **MLX (`mlx-lm`)** — Apple-native LoRA/QLoRA; can also serve inference; Swift API exists but its fine-tune tooling lags Python.
2. **PyTorch + PEFT/Unsloth** — mainstream recipes, but bitsandbytes fights MPS.

## Decision

Undecided. Current lean: **MLX**, because it sidesteps the CUDA assumptions baked
into the mainstream path and could unify train + serve. Spike 07
challenges that lean and keeps it only as the local-first lane; final selection still requires a
live training bake-off when [ADR-0002](../../adr/0002-corpus-before-model.md) unblocks training.

## Selection Plan

Do not select the backend from preference alone. Select it from a training spike that runs after
the corpus, curated training examples, and eval gate exist.

| Criterion | MLX path | PyTorch/PEFT path |
| :-- | :-- | :-- |
| Apple Silicon fit | Native Metal/unified-memory path. | MPS support exists, but 4-bit QLoRA remains less direct than CUDA recipes. |
| Tooling maturity | Smaller ecosystem; good local Apple path. | Broader community recipes and debugging knowledge. |
| Serving handoff | May serve through MLX or export for Ollama/GGUF. | Likely requires export/quantization before Ollama serving. |
| Admin observability | Needs custom metrics/log capture. | More existing callback/logger examples. |
| Risk | Framework narrower, less battle-tested. | Local hardware mismatch can dominate the work. |

Initial recommendation after Spike 07:
**MLX first, CUDA challenge lane required before final selection**. Local PyTorch/PEFT on MPS remains
a smoke-test/portability lane, not the primary fallback, unless it proves practical 4-bit training on
the target Mac.

The current MLX lean is a privacy and hardware-fit lean, not a free win. It buys local Apple-native
training and lower operational burden, but it may cost ecosystem maturity, default observability,
model/export coverage, and direct serving handoff to the accepted Ollama runtime. MLX can only win
the backend decision if it trains the selected dense model, exports or serves a promotable artifact,
and passes the eval gate against the same dataset used by the CUDA comparison lane.

Spike 07 adds a third decision lane that the final bake-off must include:

| Criterion | MLX local | PyTorch/PEFT local MPS | CUDA PyTorch with Unsloth/Axolotl |
| :-- | :-- | :-- | :-- |
| Default role | Local-first candidate. | Smoke-test/portability candidate. | Required challenge lane. |
| Convenience gained | No CUDA/cloud; native Apple Silicon; preserves local-private posture. | Familiar Hugging Face APIs without leaving the Mac. | Mature recipes, 4-bit paths, callbacks, logging, model coverage. |
| Convenience cost | Narrower ecosystem and export/serving risk. | Apple backend friction in the exact quantized path needed. | Requires non-target hardware or cloud and stricter PII/export governance. |
| Must prove | Train, eval, observability, artifact promotion. | No CPU fallback, practical memory/runtime. | Same dataset/eval, clean artifact handoff, privacy-governed data flow. |

## Spike Inputs

- A curated `training_examples` slice from ADR-0008 session capture.
- The fixed eval gate from the eval plan.
- The deferred dense 8-14B target model decision.
- A baseline RAG + base-model score before fine-tuning.
- A local machine profile: Apple M2 Max, 64 GB unified memory.

## Spike Outputs

Each backend candidate must produce:

- reproducible command manifest;
- package lock or exact dependency versions;
- training config;
- peak memory and wall-clock runtime;
- training/validation loss;
- eval score before and after;
- exported model artifact;
- serving path proof through the chosen inference runtime or a documented export gap;
- rollback instructions.

## Promotion Gate

A fine-tuned model can be promoted only if:

- eval score improves or preserves critical factual accuracy;
- no high-severity eval regression appears;
- generated answers still cite retrieved facts;
- PII/redaction tests pass;
- model artifact is digest-pinned;
- previous serving model remains available for rollback.

## Admin Settings Contract

The Admin Training page must expose training state without implying training is currently
available. Until prerequisites pass, controls are locked with specific blockers.

| Panel | Required fields |
| :-- | :-- |
| Readiness | corpus quality, curated examples, PII status, eval gate status, base model. |
| Backend selection | candidate backend, selected backend, reason, last spike result. |
| Runs | run id, backend, dataset version, model, state, metrics, logs, artifact path. |
| Eval comparison | base score, fine-tune score, regressions, promotion recommendation. |
| Artifact registry | artifact id, digest, size, created at, serving compatibility, rollback target. |
| Promotion | preflight, confirmation, active model, previous model, audit event id. |

## Backend API Sketch

- `GET /api/admin/settings/training`
- `POST /api/admin/settings/training/readiness-check`
- `POST /api/admin/settings/training/backend-spike/preflight`
- `POST /api/admin/settings/training/backend-spike/confirm`
- `POST /api/admin/settings/training/runs/preflight`
- `POST /api/admin/settings/training/runs/confirm`
- `POST /api/admin/settings/training/model-promotion/preflight`
- `POST /api/admin/settings/training/model-promotion/confirm`

All start/promote operations are Admin mutations with confirmation and audit events.

## Consequences

- ⚪ Coupled to [Inference Runtime](../../infrastructure/inference-runtime.md) via weight format: MLX-serve vs GGUF-export.
- ⚪ Python's advantage here is tooling maturity, not language performance — compute is native either way.
- ⚪ Admin Settings must show training as locked/readiness-gated until ADR-0002 and the eval gate
  are satisfied; hidden controls would make the lifecycle harder to understand.

## Notes & Links

- Related: [Inference Runtime](../../infrastructure/inference-runtime.md), [Fine-tune Target Model](../design/finetune-target-model.md),
  [Eval Gate](../design/eval-gate-before-training.md), [Admin Settings](../design/admin-settings.md)

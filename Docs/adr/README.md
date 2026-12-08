# Architecture Decision Records

**Keystone decisions only** — the foundational, expensive-to-reverse choices that shape
the whole system. Technology picks, features, and process decisions are **not** keystone;
they live by domain (see [`../README.md`](../README.md) classification guide) and are
listed as tombstones below for traceability.

Format: [MADR](https://adr.github.io/madr/)-style, from [`../templates/adr.md`](../templates/adr.md).

## Status legend

- **accepted** — ratified by the Project Lead. **proposed** — awaiting sign-off.
- **deferred** — decided, execution postponed. **open** — under discussion.
- **withdrawn / superseded** — kept as a tombstone.

## Keystone ADRs

| ADR | Title | Status |
| :-- | :-- | :-- |
| [0001](0001-rag-first-retrieval.md) | RAG for facts, fine-tuning for style | accepted |
| [0002](0002-corpus-before-model.md) | Corpus before model (build sequencing) | accepted |
| [0003](0003-service-topology.md) | Service topology: Python worker + Go gateway + React | accepted (query-time RAG amended by [0016](0016-go-query-rag-cosine-sqlite.md)) |
| ~~0004~~ | Connector/scraping language — **withdrawn** (folded into 0003) | withdrawn |
| [0005](0005-storage-split-lancedb-sqlite.md) | Storage split: LanceDB corpus + SQLite sessions | accepted (corpus query path amended by 0016) |
| [0008](0008-dual-lifecycle-sessions.md) | Dual-lifecycle sessions + training-aware capture | accepted |
| [0015](0015-llm-capability-contract.md) | LLM capability contract: allowlisted typed ops + human-confirmed side effects | proposed |
| [0016](0016-go-query-rag-cosine-sqlite.md) | Query-time RAG in Go: exact cosine + SQLite (LanceDB → backup) | accepted (amends 0005) |
| [0017](0017-identity-and-authentication.md) | Identity and authentication: named accounts replace the anonymous cookie | proposed |

## Reclassified out of `adr/` (tombstones)

These were decision records but are **not keystone**; moved to their domain folders:

| Was | Status | Now |
| :-- | :-- | :-- |
| 0006 Inference runtime = Ollama | accepted | [`../infrastructure/inference-runtime.md`](../infrastructure/inference-runtime.md) |
| 0007 Embeddings = bge-m3 | **superseded** — Spike 02 validated hybrid retrieval, then Spike 26 replaced the model with `qwen3-embedding:0.6b` | [`../infrastructure/embeddings-model.md`](../infrastructure/embeddings-model.md) |
| 0009 Fine-tune target model | deferred | [`../plans/design/finetune-target-model.md`](../plans/design/finetune-target-model.md) |
| 0010 Training backend | open | [`../plans/infra/training-backend.md`](../plans/infra/training-backend.md) |
| 0011 Eval gate before training | proposed | [`../plans/design/eval-gate-before-training.md`](../plans/design/eval-gate-before-training.md) |
| 0012 Promote Salesforce explorer | accepted | `../archive/promote-salesforce-explorer.md` |
| 0013 Two-surface frontend | accepted | [`../design/architecture/two-surface-frontend.md`](../design/architecture/two-surface-frontend.md) |
| 0014 Proactive enrichment | proposed | [`../design/architecture/proactive-enrichment.md`](../design/architecture/proactive-enrichment.md) |

## Adding an ADR

Only for a **keystone** decision. Copy [`../templates/adr.md`](../templates/adr.md) to
`NNNN-kebab-title.md` (next number — never reuse), fill it in, add a row above. If a
decision here later proves non-keystone, move it to its domain folder and replace its
row with a tombstone.

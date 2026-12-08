# Inter-service security contract

**Status**: ACCEPTED (2026-07-26) — flows from ratified [ADR-0003](../adr/0003-service-topology.md); the
query-time RAG boundary was **amended by [ADR-0016](../adr/0016-go-query-rag-cosine-sqlite.md)** (see §7)
+ [ADR-0013](../design/architecture/two-surface-frontend.md); the mechanisms below are the security
design to build against, living.
**Relates to**: [ADR-0003 service topology](../adr/0003-service-topology.md) ·
[trust-boundary](trust-boundary.md) · [content-security](content-security.md) ·
[threat-model](threat-model.md) · service HTTP contracts in [`../plans/plan.md`](../plans/plan.md) (Contracts A/B)

How the three services — React frontend, **Go gateway**, **Python worker** — authenticate and
authorize *each other*, so the human-facing boundary ([trust-boundary](trust-boundary.md)) cannot be
bypassed at the wire.

## 1. The gateway is the sole trust mediator

Recap of [ADR-0003](../adr/0003-service-topology.md): browser (two surfaces) → Go gateway (edge,
auth, SSE streaming, SQLite session state) → Python worker (RAG / ingest / scraping, stateless).

> **Principle:** the gateway is the **only** network-exposed service and the **sole authorization
> authority**. The worker is never reachable by the browser. If the browser could call the worker
> directly, the gateway's per-route authz ([trust-boundary](trust-boundary.md)) would be moot.

## 2. Exposure

- **Gateway** — the only listener on a routable interface; localhost by default, LAN/TLS only when a
  trusted network zone permits ([threat-model D3](threat-model.md#d3--network-zone-posture)).
- **Worker** — binds `127.0.0.1` or a **unix domain socket**; **never `0.0.0.0`**; reachable only by
  the gateway. This is what makes the gateway's authz un-bypassable (and retires the prototype's
  `0.0.0.0:8899`, threat-model T4).

## 3. Gateway ↔ worker authentication

Even on one machine, the channel is authenticated so no other local process can drive the worker:

- **Unix socket** with filesystem permissions (preferred, single-host), **or** loopback + a shared
  secret / mTLS. The secret rotates per deploy and never appears in logs or the corpus.

## 4. Authorization propagation (surface / role)

- The gateway authenticates the human (Chat vs. operator, per [trust-boundary](trust-boundary.md)) and
  passes a **trustworthy surface/role assertion** to the worker on each call.
- Worker operations are **split by privilege**: `ingest`/`scrape`/`config` are operator-only. (The
  Chat-allowed `retrieve`/`answer` operations no longer cross this boundary at all — since ADR-0016
  they run in-process in the gateway. What remains of the worker contract is the operator surface plus
  the optional `rerank` endpoint.) The worker **refuses privileged operations** unless the
  gateway asserts operator context — it trusts the gateway as the authority precisely because the
  gateway is its only caller.
- Outbound/mutating **capability** actions ([ADR-0015](../adr/0015-llm-capability-contract.md)) are
  human-confirmed at the gateway/Admin **before** the worker executes them.

## 5. What crosses each hop

| Hop | Carries | Rules |
| :-- | :-- | :-- |
| browser → gateway | user prompt (untrusted), session cookie | TLS per zone; CSRF on Admin mutations |
| gateway → worker | prompt + retrieve request; operator-authorized job for ingest/scrape | typed + validated; surface/role asserted |
| worker → gateway | grounded answer + citations, **already output-scrubbed** (emails/PII redacted by `guardrails`) | size/time bounded |
| gateway → browser | SSE structured answer/error/done events | rendered **escaped**; answer richness comes from validated fields, not model markup ([content-security](content-security.md)) |
| Salesforce tokens | stay **inside the worker's connector**, in-memory only | **never** returned to gateway/browser; only scrubbed scraped data crosses |

## 6. Contract integrity (the Go ↔ Python seam)

- The HTTP contracts ([`../plans/plan.md`](../plans/plan.md), Contracts A/B) are **typed and validated
  in both directions**; the serialization boundary is a validation boundary. Bound request/response
  sizes and timeouts; reject malformed payloads.
- The worker never trusts gateway payloads blindly (validate + the injection defenses of
  [threat-model T1](threat-model.md#t1--indirect-prompt-injection-via-the-corpus-high)); the gateway
  never trusts worker output blindly for rendering (content-security escapes it).

## 7. Least privilege per service

- **Worker** — reads the corpus; writes only on an operator ingest job; scraper holds a read-only
  Salesforce scope; **no** session store, **no** auth secrets, **no** browser exposure.
- **Gateway** — session store (SQLite), auth, routing, SSE, **and query-time RAG**: retrieval,
  grounding, guardrails and the ward run **in-process** in Go (`pkg/rag`, `pkg/gorag`) against the
  exported SQLite corpus snapshot. ADR-0003's original "stays thin, no ML logic" split was **amended by
  [ADR-0016](../adr/0016-go-query-rag-cosine-sqlite.md)**; the security property it was defending — a
  small, auditable edge with no network hop for the answer path — is arguably stronger now, because the
  Chat path makes no cross-service call at all. The gateway still holds no ingest credentials.
- Neither service exceeds its role; a compromise of one does not hand over the other's secrets.

## 8. Failure & audit

- Worker unreachable → gateway returns an error, **never fabricates** an answer.
- Inter-service auth failure → **fail closed** (refuse), never fail open.
- Inter-service calls are audit-logged (who/what/when) locally; logs **never** contain tokens or raw PII.

## 9. Status

| Control | State |
| :-- | :-- |
| Gateway = sole exposed service; worker localhost/socket-only | **To build** |
| Gateway ↔ worker authentication (socket perms / shared secret) | **To build** |
| Surface/role assertion + privileged-op split in the worker | **To build** |
| Typed/validated, size/time-bounded HTTP contracts | **Contracts drafted** (plan.md A/B); **to enforce** |
| Output scrub before answers leave the worker | **Built** (`guardrails.scrub_output`) |
| Salesforce tokens in-worker, in-memory-only | **Policy set** (ADR-0013); **to enforce** |
| Inter-service audit log (no tokens/PII) | **To build** |

## Not in this document

Contract **shapes** (endpoints/schemas) → [`../plans/plan.md`](../plans/plan.md) (Contracts A/B). The
human-facing Chat/Admin boundary → [trust-boundary](trust-boundary.md). Rendering/CSP →
[content-security](content-security.md).

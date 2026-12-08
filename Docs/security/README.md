# Security

Security-focused design: **prompt-injection & jailbreak defenses, trust boundaries,
data-exfiltration guards, and security contracts**. Guardrail *policy* lives with the
code (`services/ingest/.../guardrails.*`); the *threat design and rationale* live here. Since [ADR-0016](../adr/0016-go-query-rag-cosine-sqlite.md) the enforcing copy on the live answer path is Go: [`pkg/rag/guardrails.go`](../../pkg/rag/guardrails.go), [`pkg/rag/ward.go`](../../pkg/rag/ward.go), [`pkg/rag/injection.go`](../../pkg/rag/injection.go) and the System-1 pre-screen in [`pkg/reflex/`](../../pkg/reflex/reflex.go); the Python files remain for the ingest worker.

| Document | Covers |
| :-- | :-- |
| [threat-model.md](threat-model.md) | Ranked threats + defenses; ratified decisions (escape-at-render + structured envelope, capability contract, network-zone posture with content-integrity floors, verifiable zero-egress). **T8 account compromise / privilege escalation** added with [ADR-0017](../adr/0017-identity-and-authentication.md), which also retired "single trusted user" from the posture |
| [trust-boundary.md](trust-boundary.md) | Chat ↔ Admin security contract: separate origins, gateway per-route authz, Admin auth, CSRF, scraper token handling, posture floors. Amended by [ADR-0017](../adr/0017-identity-and-authentication.md): **every surface is authenticated, Chat included**, identity is a user record rather than a session flag, and the Status table is corrected against what actually shipped |
| [content-security.md](content-security.md) | Output-side contract: escape-at-render, structured envelope, entity-links-from-metadata, CSP, exfiltration guards + verifiable zero-egress |
| [inter-service-contract.md](inter-service-contract.md) | Frontend ↔ Go gateway ↔ Python worker: gateway as sole trust mediator, worker localhost-only, service auth, role propagation, data-crossing rules |

The core set (threat model, trust boundary, exfiltration guards, inter-service contract) is now
written; each carries a **Status table** for the build track. Cross-refs:
[two-surface frontend](../design/architecture/two-surface-frontend.md),
[ADR-0015 capability contract](../adr/0015-llm-capability-contract.md).

Future additions belong here too: a data-handling / PII policy (T5), a standalone network-zone
posture spec (D3, when built), and supply-chain integrity (T6).

---
status: proposed
date: 2026-07-25
deciders: Project Lead
supersedes:
superseded-by:
---

# ADR-0015 — LLM Capability Contract

## Status

`proposed` — awaiting Project Lead sign-off. Decision agreed in discussion; this record
formalizes it as keystone because it governs the entire future action architecture.

## Context & Problem Statement

Patronus retrieves untrusted case content (scraped Salesforce text, Chatter, emails) and
feeds it to the model. Indirect prompt injection through that content is **unfilterable** —
mitigations reduce but never eliminate it. Today the model is read-only and egress-less, so a
hijack yields only a wrong answer. But the roadmap adds capability: live Salesforce queries,
the proactive-enrichment engine ([ADR-0014](../design/architecture/proactive-enrichment.md)),
and drafting/sending emails. The moment the model can *act*, an injected instruction stops
being a bad answer and becomes a bad action (a wrong query, an unintended send).

We need a durable contract for **how the model is allowed to gain capability**, decided before
those features are built, so they are built against it from day one rather than retrofitted.

## Decision Drivers

- Indirect injection is unfilterable; security cannot depend on detecting it.
- The corpus is untrusted, identically on any network — blast radius must be bounded
  independent of location.
- Future usefulness genuinely requires actions (queries, drafts, sends) — the contract must
  not cripple the product.
- The constraint must be enforceable structurally, not by prompt wording or operator memory.

## Considered Options

1. **Free-form tool / function calling** — the model composes queries and actions directly.
   Maximum flexibility; a hijack composes arbitrary actions. Rejected.
2. **Allowlisted typed operations + human-confirmed side effects** — the model *selects* from a
   fixed, server-validated menu; anything outbound/mutating needs a human click.
3. **Dual-LLM / quarantine** — the LLM that sees untrusted content never holds capability; a
   separate privileged path executes only structured, pre-approved actions. Strongest, more
   complex to build.

## Decision

Chosen: **Option 2, with the quarantine principle of Option 3 as its backbone** — because it
bounds the blast radius of an unpreventable hijack while still permitting real actions.

The contract:

- **The LLM that processes untrusted content never composes capability.** It may only *select*
  from a fixed registry of **typed, server-validated operations** (e.g. `open case N`,
  `instrument-history for serial S`) with constrained parameters — never free-form SOQL, URLs,
  or shell. A hijack can at most pick a legal operation on a legal entity. The server validates
  both the operation and the target; a model-proposed id is never sufficient provenance.
- **Human confirmation is mandatory for any operation that is outbound or mutating.** The
  responsible human actor sees exactly what will happen and clicks. Allowlisted *local/cached
  reads* (e.g. retrieval-backed enrichment) may run automatically. *Live external reads* are
  allowlisted and zone-gated; their registry policy decides whether they auto-run or require
  confirmation in a given posture. Writes and sends never auto-run. For generative actions
  (email drafting), the guarded step is the **send**, not the writing — drafting stays free-form (see
  [threat-model D1](../security/threat-model.md#d1--escape-at-render--structured-envelope)).
- **Every new capability must be modeled as a typed operation** to exist. There is no generic
  "let the model do X" escape hatch.

This binds [ADR-0014](../design/architecture/proactive-enrichment.md) (enrichment reads only
allowlisted operations) and all future actions.

## Required Contracts / Missed Opportunities to Build

These are not optional polish; they are the concrete contracts ADR-0015 needs before enrichment,
live Salesforce, or sends can ship:

- **Operation registry schema.** Each operation declares `operation_id`, `risk_class`
  (`local_read`, `live_read`, `draft`, `outbound`, `mutation`, `destructive`), allowed surface,
  required role, network-posture gate, parameter schema, target-provenance rule, confirmation
  policy, and audit event name.
- **Target provenance contract.** Legal targets must come from server-extracted/retrieved metadata,
  current authenticated case/session context, or an explicit user-entered identifier that the
  gateway validates. The model cannot invent an executable target.
- **Confirmation actor matrix.** FSE-confirmed actions are limited to FSE-owned sends or drafts.
  Operator/Admin confirmation is required for privileged corpus, connector, policy, live-source,
  or destructive operations.
- **Preview envelope.** Any confirmed action shows the human the target, payload/effect, source of
  the target, risk class, and whether it leaves the local machine before the execution call exists.
- **Audit envelope.** Every executed capability writes a local audit event with actor, operation,
  target, confirmation id if any, result, timestamp, and sanitized error. Tokens and raw PII are
  excluded.
- **Negative fixtures.** Tests must prove that free-form SOQL/URLs/shell, unknown operations,
  forged entity ids, wrong-surface operations, missing confirmation, and blocked-zone live reads
  fail closed.

## Consequences

- 🟢 An unpreventable prompt-injection hijack is reduced to "pick a legal operation on a legal
  entity" — bounded, auditable, and network-independent.
- 🟢 The contract is enforced by the operation registry and confirmation gate (structure), not by
  prompt wording — it cannot be talked around.
- 🟢 Enrichment and future actions inherit a safe capability model instead of retrofitting one.
- 🔴 Friction: outbound/mutating actions require confirmation; no arbitrary autonomous automation.
- 🔴 Development cost: a typed-operation registry, server-side validation, and confirmation UX;
  every capability is a modeled operation (deliberate governance overhead).
- ⚪ The [network-zone posture](../security/threat-model.md#d3--network-zone-posture) may relax
  *read* friction on trusted zones, but the allowlist and the outbound/mutating-confirm rule are
  **immutable floors** — never relaxed by network.
- ⚪ Follow-up: turn the required registry, provenance, preview, audit, and negative-fixture
  contracts above into build tickets before enrichment/actions land.

## Notes & Links

- Elaborated in: [Docs/security/threat-model.md](../security/threat-model.md) (decision **D2**).
- Binds: [ADR-0014 / proactive enrichment](../design/architecture/proactive-enrichment.md).
- Related: [ADR-0013 two-surface frontend](../design/architecture/two-surface-frontend.md) (Admin
  is where confirmation + posture live); guardrail policy (`services/ingest/.../guardrails.*`).
- Validated by / pending: operation-registry + confirmation-UX design (to build).

---
status: proposed
date: 2026-07-24
deciders: Project Lead
supersedes:
superseded-by:
---

# Proactive Enrichment: Deterministic, Pluggable, Adaptive

Former ADR: 0014.

## Status

`proposed` — **drafted for the Project Lead's review.** Not yet ratified.

## Context & Problem Statement

The assistant should not just answer the question — it should surface the supporting
data an FSE will likely need next (the instrument's other cases, warranty status, a
recurring fault pattern). Done well this is a "space robo-butler"; done poorly it is an
eager mess (Clippy) that buries the answer under everything it can find.

Two forces shape the design:

1. The enrichment data will come from **multiple sources over time** — the Salesforce
   corpus now, and **other sources later (documents, emails, …)**, not Salesforce alone.
2. **Live/real-time Salesforce querying is deferred** until the project is formally
   approved ("green light"). But the architecture must be laid down now so that turning
   it on — or adding any new source — is a plug-in, not a rewrite ("prepare the terrain").

## Decision Drivers

- Butler, not Clippy: restraint, ranking, and a hard cap decide the whole feel.
- Extensibility: new data sources must slot in without touching the core.
- Respect the approval gate: no live external calls until the project is green-lit.
- Adaptivity: match how much to surface to the individual FSE.
- Must never compromise grounding or the guardrails (ADR-0001, guardrails).

## Considered Options

1. **Model free-form anticipation** — let the LLM decide what extra to surface.
   Rejected: uncontrolled, over-eager, unreliable, and hard to gate or cap.
2. **Deterministic, system-built enrichment behind a pluggable provider interface,
   presented adaptively.** Chosen.

## Decision

- **Deterministic & system-built.** The model answers; the *system* computes the
  enrichment from reliable data. The model does not get to free-associate extra content.
  (The persona's inline anticipation is dialed back: **model = answer, system = enrichment**.)
- **Typed, surface-agnostic item.** `EnrichmentItem { severity, headline, action }`,
  rendered per surface — plain text now, interactive cards in the Chat/Admin UI later
  ([Two-Surface Frontend](two-surface-frontend.md)).
- **Pluggable providers.** Every source implements a common `EnrichmentProvider`
  interface. **v1 ships one provider: the corpus + case fields** (no live external
  calls). Documents, email, and **live Salesforce are future providers** — live
  Salesforce **gated behind project green-light** and a config flag. Adding a source =
  registering a provider.
- **Presentation discipline.** The answer stays clean and complete; enrichment is
  **ranked by actionability**, **capped (≤3)**, and **relevance-gated** (show nothing if
  nothing clears the bar). On the rich surface it renders as **entity-driven spatial
  disclosure** — the answer's entities are live, and clicking one docks the chat aside
  and opens a context panel; on text-only surfaces it degrades to an inline block. Full
  interaction spec: `Docs/design/ux/enrichment-ui-interaction.md`.
- **Adaptive proactivity.** The default is quiet-capped-ranked; the *amount* adapts to
  whether the FSE engages with suggestions. This depends on the habit-memory layer
  ([ADR-0008](../../adr/0008-dual-lifecycle-sessions.md)); until it exists, v1 ships a sensible
  **static** default with the **engagement signal captured** so it can become adaptive.

## Consequences

- 🟢 Controllable and extensible: sources plug in; the answer never gets buried; the
  approval gate on live data is respected structurally, not by discipline alone.
- 🔴 True adaptivity is blocked on the memory layer (ADR-0008); v1 is static-but-wired.
- ⚪ Requires the provider interface + a config flag up front (the "terrain").

## Notes & Links

- Design detail + mockup: `Docs/spikes/spike_05_proactive_enrichment/`.
- Related: [ADR-0001](../../adr/0001-rag-first-retrieval.md), [ADR-0008](../../adr/0008-dual-lifecycle-sessions.md), [Two-Surface Frontend](two-surface-frontend.md).

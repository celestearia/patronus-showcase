---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
---

# Two-Surface Frontend: Chat UI + Admin UI

Former ADR: 0013.

## Status

`accepted`. Refines the React frontend decided in [ADR-0003](../../adr/0003-service-topology.md).

## Context & Problem Statement

The product has two very different audiences and risk profiles: the **FSE** who just
wants to ask the assistant questions, and the **operator** (you / Mika) who scrapes
Salesforce, manages the corpus, and runs ingestion. The validated Salesforce scraper
(`prototype/salesforce_explorer`, promoted in Prototype Promotion)
handles **live session tokens and customer PII** — it must not sit on the same surface
an end FSE can reach.

## Decision Drivers

- FSE chat and data administration have different users, permissions, and blast radius.
- The scraper touches credentials and PII — a security boundary, not just a UI split.
- Keep the FSE surface simple; keep powerful/dangerous operations gated.

## Considered Options

1. **One combined UI** — chat + admin tools together. Simple, but exposes scraping and
   tokens to every user; unacceptable.
2. **Two surfaces in one React app** — a Chat UI and an Admin UI behind operator auth.

## Decision

Chosen: **two surfaces.**

- **Chat UI** — FSE-facing. Ask the assistant; grounded answers with citations; email
  drafting. No data-management or scraping controls.
- **Admin UI** — operator-facing, behind separate auth. Houses the **scraper**
  (the Salesforce explorer/connector), corpus/ingestion management, config, and eval.

The Go gateway routes both; **Admin routes require operator authentication** and are
never served to the Chat surface.

## Consequences

- 🟢 Clear security boundary: session tokens and PII-bearing scraping stay operator-only.
- 🟢 Simpler FSE experience; powerful operations gated.
- 🔴 Two surfaces + an auth boundary to build and maintain.
- ⚪ Graduation path: `prototype/salesforce_explorer` splits — its **fetch logic**
  becomes the Salesforce connector in the Python worker (`services/`, per
  [ADR-0003](../../adr/0003-service-topology.md)); its **UI** becomes the Admin UI's scraper
  section. Read-only-by-policy and never-persist-token carry over.

## Notes & Links

- Related: [ADR-0003](../../adr/0003-service-topology.md), Prototype Promotion, [ADR-0008](../../adr/0008-dual-lifecycle-sessions.md)

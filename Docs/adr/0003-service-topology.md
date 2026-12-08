---
status: accepted
date: 2026-07-23
deciders: Project Lead
supersedes:
superseded-by:
amended-by: 0016
---

# ADR-0003 — Service Topology: Python Worker + Go Gateway + React

## Status

`accepted`. Project Lead elected to keep the Go gateway.

## Context & Problem Statement

The system needs document ingestion + RAG, responsive chat streaming, and a GUI.
The ML ecosystem is Python-only, so a Python component is mandatory. The open
question was whether to add a second backend language.

## Decision Drivers

- ML/RAG tooling exists only in Python (non-negotiable core).
- Chat needs low-latency SSE transport with validated structured answer events.
- A future migration path to a multi-user enterprise Linux server is desired.
- Clean seams matter more than minimizing language count.

## Considered Options

1. **All-Python + web UI** — one backend language; FastAPI serves SSE natively.
2. **Python worker + Go gateway + React** — Go owns the edge/streaming/state.

## Decision

Chosen: **Python worker + Go gateway + React**. Python = ingest / RAG / scraping
(stateless); Go = SSE streaming, orchestration, and SQLite session state;
React = web UI (the client's requested interface).
Communication over the HTTP contracts in `Docs/plans/plan.md` (Contracts A/B).

> The recommendation on record was all-Python — for a single-user, LLM-latency-bound
> app the Go routing benefit is negligible. The Project Lead chose to retain Go for
> the enterprise scaling path. Decision respected and recorded.

## Amendment

**[ADR-0016](0016-go-query-rag-cosine-sqlite.md) amends this record.** Query-time RAG — retrieval,
grounding, guardrails, ward — no longer runs in the Python worker; it runs in-process in the Go gateway
against an exported SQLite corpus snapshot. The three-service topology stands, but the Chat answer path
makes no gateway-to-worker call: the worker is now an ingest, cleaning and scraping engine (plus the
optional rerank endpoint). The "gateway stays thin / no ML logic" division of labour recorded below is
superseded to that extent.

## Consequences

- 🟢 Clean seams; Go owns streaming + transactional state; ready for multi-user scale.
- 🔴 Tri-lingual toolchain (Python/Go/TS) and a Go↔Python serialization boundary.
- ⚪ Go must stay thin — no ML logic — or the boundary's value is lost.

## Notes & Links

- Related: [ADR-0005](0005-storage-split-lancedb-sqlite.md)

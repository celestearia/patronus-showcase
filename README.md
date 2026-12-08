> **Showcase snapshot.** This repository is a history-free export of a private working repository. It names
> no real organisation: the shipped deployment data is a fictional placeholder (*Acme* / *Arbor*, see §1.2).
> Research records (spikes, evidence, archive) stay private; references to them below are kept as text.

---
status: Production-Ready Architecture & Core Engine
start date: 2026-07-24
developer: Aria CELESTE
---

# Project Patronus

[![License: Proprietary](https://img.shields.io/badge/License-Proprietary-blue.svg)](#)
[![Go Version](https://img.shields.io/badge/Go-1.27-00ADD8.svg)](go.mod)
[![Python Version](https://img.shields.io/badge/Python-3.10%2B-3776AB.svg)](services/ingest/pyproject.toml)
[![React](https://img.shields.io/badge/React-19-61DAFB.svg)](apps/web/package.json)
[![Engineering Standards](https://img.shields.io/badge/NASA%20Power%20Rules-Enforced-success.svg)](Docs/conventions.md)

A **local, privacy-first AI assistant for instrument Field Service Engineers (FSEs)** — grounded technical
support Q&A, error-code and part lookup, interactive entity disclosure, a companion **Canvas** that opens
the manual's own schematic or reference table beside an answer, and grounded email draft composition.

Patronus operates **100% on-device**: local LLM inference via Ollama, hybrid retrieval over a corpus
built from the customer's own manuals and service history, and a compiled Go gateway. No customer data,
instrument diagnostics, or Salesforce service history ever leaves the machine — there is no cloud call
on any path.

## What it looks like

Real answers from the running app, over **public** documentation: the
[OpenFlexure Microscope](https://openflexure.org) assembly and troubleshooting guides (open hardware by the
OpenFlexure Project, CERN-OHL-S-2.0), served as a demo deployment — see [`demo/openflexure/`](demo/openflexure).
Answer model `ornith-1.5:9b`, embeddings `qwen3-embedding:0.6b`, all local.

![The empty thread: ask in plain words, with starter questions declared by the deployment](screenshots/01-ask.png)

![A grounded procedure: numbered steps, the manual's own diagram beside the step it shows, and its source cited](screenshots/02-grounded-procedure.png)

![The Canvas: asking about a part opens its diagram from the manuals in the Spotlight panel](screenshots/03-canvas-spotlight.png)

![A troubleshooting answer in the high-contrast sunlight theme, with a safety note and the diagrams it relied on](screenshots/04-troubleshooting-sunlight.png)

![The command palette: threads, actions and settings from the keyboard](screenshots/05-command-palette.png)

---

## 1. Product Overview & Purpose

### 1.1 Core Mission
Field Service Engineers servicing laboratory instruments (the shipped domain is electroporation) work with highly sensitive technical, customer, and diagnostic data in unpredictable environments (harsh lab lighting, dim server rooms, or customer sites). Patronus acts as an on-device technical co-pilot that delivers fast, verifiable, cited answers without cloud API exposure.

### 1.2 Vendor-neutral by construction
Patronus names no manufacturer in its source. Whose instruments it serves — the organisation, its product
family, the instruments, the consumable's name, the ticketing system — is **declared data**:
[`pkg/deployment/data/vocabulary.json`](pkg/deployment/data/vocabulary.json) and
[`pkg/taxonomy/data/`](pkg/taxonomy/data). The tracked files describe a **fictional placeholder** (*Acme* and
its *Arbor* line — Aspen, Spruce, Ginkgo, Vine), which is what CI and a fresh clone build.

A real deployment keeps its own files beside them as git-ignored `*.local.json`, plus its byte-exact prompt
goldens in `*golden.local/` folders. When they exist, the Makefile serves them everywhere a deployment runs
(Go `-tags deployment_local`, `PATRONUS_DEPLOYMENT=local` for Python and the web build), and
`make deployment-check` proves that deployment's prompts are unchanged byte for byte. The gateway logs which
deployment it serves at boot. Plan of record:
[`deployment-vocabulary-decoupling.md`](Docs/plans/design/deployment-vocabulary-decoupling.md).

### 1.3 Target User Personas
* **Field Service Engineers (FSEs)**: Need instant, grounded troubleshooting guidance, diagnostic code lookup (e.g. `E-402`, `HV-102`), entity disclosure panels, and draft resolution emails while servicing customer instruments.
* **System Operators**: Manage the local corpus, ingestion pipelines, source connectors (Salesforce, Outlook/EML, PDF manuals), guardrail thresholds, security posture, and model execution settings via the dedicated Admin surface.

> Looking for how to **use** Patronus rather than how it is built? That is
> [`UserGuide/README.md`](UserGuide/README.md) — written for the engineer at the instrument, with
> screenshots of the real workspace.

### 1.4 What Patronus Does Today

| Capability | What it means in the field |
| :--- | :--- |
| **Grounded answers with citations** | Every claim traces to a retrieved chunk of the customer's own manuals or past service cases. Below the grounding threshold Patronus refuses rather than guesses, and says why. |
| **Canvas** | A companion panel that opens the manual's own **part schematic** (reticled, resolved per instrument) or a **grounded reference table** beside the answer — so the values are read, not recalled. |
| **Entity disclosure** | Case numbers, instruments and part numbers in an answer are live: opening one shows its provenance panel — warranty state, open cases, source document. |
| **Clarify, not guess** | When a question spans several instruments Patronus asks which one — except where the answer is identical across the platform. Answers for each option are prefetched while the FSE reads. |
| **Follow-ups that hold context** | Deictic follow-ups ("and on the Ginkgo?") are condensed against the conversation, which is woven into generation while grounding still rides on the retrieved hits. |
| **Email drafting** | Compose-intent questions produce a grounded draft card signed with the FSE's own profile, with referenced figures rendered inline. |
| **Field checklists** | Procedural answers render as tickable steps with progress, and a lockout/tagout gate that must be acknowledged before a high-voltage procedure is readable. |
| **Named accounts** | Patronus is multi-user: everyone signs in, and a `users` row holds the role that decides what the gateway allows. Sessions are revocable server-side — signing out, suspending an account or resetting a password ends it on every device. See [ADR-0017](Docs/adr/0017-identity-and-authentication.md). |
| **Durable threads** | Sessions and messages are server-authoritative, so history survives a cleared browser — and now a changed browser, since a thread belongs to the person rather than the cookie jar; aged threads are archived (compressed, never deleted) and rehydrate on reopen. |
| **Operator surface** | Corpus statistics, document cleaning, re-ingest jobs, the user directory, role management and a real PTY shell — loopback-only, permission-gated. Reached by holding the Admin role; `PATRONUS_ADMIN_PASSCODE` has one job left, claiming a fresh instance to create its first administrator. |

### 1.5 Brand Personality & Anti-References
* **Personality**: Calm, exacting, and operational. Patronus feels like precision laboratory support software: restrained, explicit about risk, dense where professionals need density, and quietly confident.
* **Anti-References**: Patronus is **not** a consumer chatbot, marketing SaaS dashboard, or decorative AI experiment. It avoids ornamental cards, vague "AI magic" copy, oversized hero elements, and controls that lack state or auditability.

### 1.6 Accessibility & Inclusion
Targeting **WCAG 2.2 AA** compliance:
* Fully operable via keyboard with visible focus rings (`:focus-visible`).
* Respects `prefers-reduced-motion` and `prefers-reduced-transparency`.
* Coarse pointer targets of at least **44px** on field tablets and mobile touchscreens.
* Non-color cues for state indicators (`ok`, `warn`, `danger`, `info`).

---

## 2. System Architecture & Security Boundaries

```mermaid
graph TD
    subgraph Frontend["React + TypeScript Surface (apps/web)"]
        ChatUI["Chat Surface<br/>(FSE Q&A & Entity Disclosure)"]
        AdminUI["Admin Surface<br/>(Operator Auth & Ingestion Jobs)"]
    end

    subgraph Gateway["Go API Gateway (cmd/server & pkg/)"]
        Router["HTTP Router & Middleware"]
        Breaker["EWMA Circuit Breaker"]
        Limiter["Token Bucket Rate Limiter"]
        Cache["Cosine Semantic Cache"]
        GoRAG["Go query-time RAG<br/>pkg/rag + pkg/gorag"]
        Snapshot[("SQLite corpus snapshot<br/>data/patronus_corpus.db")]
        SQLite[("SQLite App State<br/>chat_sessions & chat_messages")]
    end

    subgraph Runtimes["Local Model Engine & Offline Ingest"]
        Ollama["Ollama Local Model Engine<br/>(ornith chat · ministral-3:3b reflex<br/>qwen3-embedding:0.6b)"]
        PyWorker["Python Ingest Worker<br/>(services/ingest) — OFFLINE"]
        LanceDB[("LanceDB canonical corpus<br/>documents & vectors")]
    end

    ChatUI -->|REST API & SSE Token Stream| Router
    AdminUI -->|Operator Config & Re-index Jobs| Router

    Router --> Breaker
    Breaker --> Limiter
    Limiter --> Cache
    Router --> SQLite

    Cache --> GoRAG
    GoRAG -->|in-process retrieval| Snapshot
    GoRAG -->|Model Inference Stream| Ollama

    PyWorker -->|ingest / clean / embed| LanceDB
    LanceDB -.->|make snapshot-refresh<br/>OFFLINE export| Snapshot
```


### 2.1 The Two-Surface Security Boundary
The split between the **Chat Surface** and **Admin Surface** is a hard security boundary ([ADR-0013](Docs/design/architecture/two-surface-frontend.md)):
* **Chat Surface**: FSE-facing, restricted to read-only grounded retrieval, citation rendering, entity disclosure, and email drafting. It cannot access raw tokens, ingestion triggers, or administrative controls.
* **Admin Surface**: Operator-facing behind explicit authentication and role permissions ([`pkg/authz`](pkg/authz)). Houses live scraper tokens, corpus management, cleaner and re-ingest jobs, role management, and a real operator PTY shell. Differentiated visually by a persistent cyan-steel operator chrome marker.

**The boundary is enforced, not merely designed.** Every `/api/v1/admin/*` route is wrapped in a
permission check, and [`pkg/server/admin_guard.go`](pkg/server/admin_guard.go) refuses the whole tree
from any non-loopback address. This matters because the Admin shell hosts a genuine PTY — remote code
execution by design — so the gateway is **never** bound to the LAN. `make SERVE-LAN` exists to make that
testable: it binds only the Vite preview outward and hard-denies `/api/v1/admin/*` at the edge, because a
proxy would otherwise defeat a `RemoteAddr` check. Contact PII in answers is separately gated by
`PATRONUS_AUDIENCE` and fails closed to the scrubbing path.

### 2.2 Layer Responsibilities

| Tier | Component | Technology | Role & Security Guarantees |
| :--- | :--- | :--- | :--- |
| **Frontend GUI** | Web Surface | React 19 + TypeScript + Vite | Glassmorphic dark/light design system ([Docs/design/ui/](Docs/design/README.md)), real-time SSE answer streaming, response versioning (`‹ 1/2 ›`), entity disclosure, the companion **Canvas**, field checklists over procedural steps, an inline email-draft card, a command palette, and a server-backed thread history. The rendering layers are split out of `App.tsx` into `ThreadView` / `Composer` / `RightPanel` / `HistoryPanel`, with `envelope.ts` as the fail-closed trust boundary between gateway payloads and the screen. |
| **API Gateway** | Go Gateway | Go (`net/http`) | Sub-millisecond routing, session management, EWMA circuit breaking ([`pkg/httpx/breaker.go`](pkg/httpx/breaker.go)), token-bucket rate limiting ([`pkg/httpx/limiter.go`](pkg/httpx/limiter.go)), and cosine semantic response caching ([`pkg/cache/`](pkg/cache/semantic_cache.go)). |
| **Query-time RAG** | In the Go gateway | Go ([`pkg/rag`](pkg/rag), [`pkg/retrieval`](pkg/retrieval), [`pkg/gorag`](pkg/gorag)) | Hybrid BM25 + dense retrieval with intent-aware RRF fusion and MMR selection, per-intent routing and context budgets, hierarchical and sibling-chunk stitching, entity resolution, the clarify gate, grounding verification, guardrails and the injection ward. Runs **in-process** against the SQLite corpus snapshot — the answer path makes no cross-service call. |
| **System-1 reflex** | In the Go gateway | Go ([`pkg/reflex`](pkg/reflex)) + `ministral-3:3b` | One low-latency autonomic pulse before retrieval: threat screening (nociception), pronoun/deixis grounding (proprioception), and retrieval-depth sizing. Fail-open by design — a reflex outage degrades to the heuristics, it never blocks an answer. |
| **Ingest & corpus build** | Python worker + Go ingest | [`services/ingest`](services/ingest) (LanceDB, PyArrow) · [`services/mika_cleaner`](services/mika_cleaner) · [`pkg/ingest`](pkg/ingest) | **Offline.** Cleans heterogeneous source documents, runs the vision passes (figure description + data-table transcription), chunks, embeds, and writes the canonical LanceDB corpus; `make snapshot-refresh` exports the SQLite snapshot the gateway serves. Also the permanent fallback RAG if that snapshot is missing. |
| **Local Inference** | Ollama | Ollama REST Engine | Standard OpenAI-compatible local model engine running entirely on-device without cloud egress: `ornith` / `ornith-1.5` (chat), `ministral-3:3b` (System-1 reflex, Spike 26), `qwen3-embedding:0.6b` (embeddings, Spike 26). |

> **On the two RAG implementations.** Query-time RAG moved into the Go gateway
> ([ADR-0016](Docs/adr/0016-go-query-rag-cosine-sqlite.md), amending
> [ADR-0003](Docs/adr/0003-service-topology.md)) and that is what every answer is served by. The Python
> worker keeps a query path of its own, used as a **fallback** when the snapshot is missing or
> `PATRONUS_GO_RAG_SNAPSHOT=off` — but the two are **not at parity**: fourteen `pkg/rag` modules have no
> Python counterpart. Use `make ask` to reproduce an answer the way the gateway produces it;
> `make ask-lance` asks the canonical LanceDB corpus instead. Cutover validation (100% refusal agreement,
> 0.97 retrieval parity, comparable answers) and the phased plan:
> [`Docs/plans/infra/go-rag-rewrite.md`](Docs/plans/infra/go-rag-rewrite.md), with spikes
> 12–14.
>
> A Go ingest path ([`pkg/ingest`](pkg/ingest) + [`cmd/ingest`](cmd/ingest)) also exists and writes the
> SQLite corpus directly, byte-identical to the Python pipeline and at equal speed once the Python side
> batched its embeds and writes (~42 s both — the original ~5× gap was handler design, not the language).
> The production corpus is still built through the Python path, because that is where the vision passes
> and the LanceDB canonical store live.

---

## 3. The Answer Path

An FSE's question passes through the stages below. Everything here runs **in-process in the Go
gateway** — there is no network hop on the answer path.

```mermaid
flowchart TD
    Q["FSE question"] --> R["System-1 reflex<br/>pkg/reflex + ministral-3:3b"]
    R -->|"threat screen · deixis grounding · depth sizing"| I["Intent routing<br/>pkg/retrieval"]
    I --> H["Hybrid retrieval<br/>BM25 + dense, intent-aware RRF"]
    H --> M["MMR selection under a context budget"]
    M --> CL{"Clarify gate<br/>ambiguous instrument?"}
    CL -->|"ask"| ASK["Clarify card<br/>(answers prefetched per option)"]
    CL -->|"answer"| G["Grounding + guardrails + ward"]
    G --> A["Structured answer envelope<br/>summary · steps · notes · citations"]
    A --> CV["Canvas directive<br/>part schematic or grounded table"]
```

**1 — System-1 reflex** ([`pkg/reflex`](pkg/reflex)). One sub-second pulse before any retrieval:
threat screening, pronoun and deictic grounding for follow-ups, and retrieval-depth sizing. Fail-open —
if the reflex model is down the heuristics stand.

**2 — Intent routing** ([`pkg/retrieval`](pkg/retrieval)). Five intents (`procedural`, `case_query`,
`document_qa`, `prose_generation`, `email_draft`), each with its own retrieval scope, grounding
threshold and answer envelope. Prose generation deliberately bypasses grounding and is marked *Drafted*.

**3 — Hybrid retrieval and fusion.** Lexical BM25 and dense vector search are fused by intent-aware
Reciprocal Rank Fusion, then reduced by Maximal Marginal Relevance under a context budget so redundant
manual snippets do not crowd out the canonical section:

$$S_{\text{RRF+}}(q, c) = \alpha(q) \cdot \frac{1}{k_0 + R_{\text{bm25}}(c)} + (1 - \alpha(q)) \cdot \frac{1}{k_0 + R_{\text{dense}}(c)}$$

where $\alpha(q)$ shifts weight toward lexical matching for error codes and part numbers. Sibling and
hierarchical stitching keep a numbered procedure from truncating mid-sequence.

**4 — Clarify gate.** When retrieval spans several instruments the gate asks which one, *unless* the
question is shared-platform (zero `hardware_physical` content in the hits) — a monotonically safe rule
whose worst case is still asking. While the FSE reads the card, the answers for each option are
speculatively prefetched, highest-match first, so the pick renders instantly.

**5 — Grounding, guardrails and the ward.** Claim coverage is verified before an answer is emitted;
below threshold Patronus refuses rather than guesses. Retrieved text is spotlighted as data, never as
instruction. Contact PII is audience-gated and fails closed.

**6 — The envelope and the Canvas.** Answers are emitted as a schema-validated envelope
(`summary` / `step` / `note` blocks plus citations), normalised fail-closed by
[`envelope.ts`](apps/web/src/envelope.ts) before it reaches the screen — anything unverifiable is
dropped rather than rendered as fact. Alongside it the gateway may send a **Canvas directive**: either a
reticled **part schematic** resolved through the instrument/part taxonomy, or a **grounded table** lifted
verbatim from the answer's top source document. Figures come from the top reranked hit's document only,
behind a cosine-distance floor, so an off-topic image is never donated to an unrelated answer.

> **Enabled separately.** A Stage-2 **cross-encoder reranker** exists
> ([`pkg/gorag/rerank.go`](pkg/gorag/rerank.go) → the worker's `/api/rerank`) and is switched on by
> `PATRONUS_RERANK=1`, which `make gateway` and `make SERVE` set. It is opt-in because it needs a
> torch-enabled worker process. The fuller formal treatment — including the NLI entailment stage, which
> is **not** implemented — lives in
> [`Docs/plans/design/mathematical-rag-algorithm.md`](Docs/plans/design/mathematical-rag-algorithm.md);
> read that as a design record, not as a description of what ships.

---

### 3.1 The Corpus and How It Is Built

Answer quality is bounded by the corpus, so the ingest side is a first-class part of the architecture
rather than a preprocessing detail.

| Stage | What happens |
| :--- | :--- |
| **Clean** | [`services/mika_cleaner`](services/mika_cleaner) extracts text, tables and embedded figures from `.docx` / `.pptx` / `.xlsx` / PDF / images, repairs truncation, and bounds archive decompression. Salesforce cases and Outlook mail have their own cleaners. |
| **See** | Two vision passes: figure **description**, and literal **table transcription** for data-bearing images the text extractor loses — recovering values (alert codes, registers, settings) that exist only inside an image. |
| **Structure** | Extracted tables are stored as a queryable **table container** (`doc_tables` / `doc_table_rows`) rather than flattened into prose, so a value can be looked up and cited by row. |
| **Chunk & embed** | Chunking with micro-context; embeddings via `qwen3-embedding:0.6b` into LanceDB alongside a BM25 index. |
| **Export** | `make snapshot-refresh` performs an atomic re-ingest → export → table-container build, producing the SQLite snapshot the gateway serves. `make snapshot-verify` asserts the invariants a bad refresh would break. |
| **Curate** | An offline vision pass derives the **instrument/part taxonomy** ([`pkg/taxonomy`](pkg/taxonomy)) — 73 parts across 7 instruments, with figures keyed by `(part, instrument)` so a Vine question is never answered with the Aspen manual's photograph. Regenerated by `make taxonomy-build`. |

State the gateway owns lives in its own SQLite database, separate from the corpus: chat sessions and
messages (server-authoritative, so history survives a cleared browser), gzip'd `chat_archives` with a
retention sweeper, per-user settings, FSE profiles, and roles.

---

## 4. Repository Structure

```text
Patronus/
├── README.md                    # Single authoritative project specification
├── Makefile                     # Standardized build, test, and lint targets
├── go.mod / go.sum              # Go module definition
├── UserGuide/                   # The FSE-facing guide that ships WITH Patronus (screenshots included)
├── .github/workflows/           # CI: every gate in Docs/conventions.md, run on push and PR
├── cmd/
│   ├── server/                  # Go gateway server entrypoint (main.go)
│   ├── rag/                     # Query the gateway's own RAG engine from the CLI (`make ask`)
│   ├── ingest/                  # Document ingest entrypoint
│   ├── tables/                  # Inspect/repair the structured-table container (`make tables`)
│   ├── reembed/                 # Re-embed a corpus after an embedder change
│   └── upsert_doc/              # Upsert one document into an existing snapshot
├── pkg/                         # Go Gateway core packages
│   ├── api/                     # HTTP handlers (chat, sessions, health, entity, admin)
│   ├── audit/                   # Admin action audit trail
│   ├── authz/                   # Roles & permission resolution
│   ├── cache/                   # In-memory cosine semantic response cache
│   ├── cleaner/                 # Admin /parse + Salesforce document cleaning (network-facing)
│   ├── config/                  # Strict boot defaults & network zone config
│   ├── gorag/                   # Answer runtime: intent routing, condensation, envelopes
│   ├── httpx/                   # EWMA circuit breaker, rate limiter, request ID
│   ├── ingest/                  # Go document ingest + the doc_tables container
│   ├── llm/                     # Ollama & Python worker client adapters
│   ├── mdtable/                 # Markdown table parser/classifier (leaf; shared)
│   ├── officexml/               # Office XML text/row extraction (leaf; shared by both cleaners)
│   ├── rag/                     # Query-time RAG: retrieval, grounding, guardrails, ward
│   ├── reflex/                  # The subconscious reflex/ward pass
│   ├── retrieval/               # Multi-path retrieval & intent classification
│   ├── server/                  # HTTP server composition & middleware
│   ├── shell/                   # Admin PTY session manager (loopback-only by design)
│   ├── storage/                 # SQLite persistence (chat_sessions, chat_messages, profiles)
│   └── taxonomy/                # Instrument/part taxonomy + derived snapshot mirror
├── services/
│   ├── ingest/                  # Python ML & Data Ingestion Microservice
│   │   ├── src/patronus_ingest/ # Ingestion, parsers, LanceDB, rerank service
│   │   └── tests/               # Pytest suite for RAG, guardrails, scrubbing
│   └── mika_cleaner/            # Offline corpus builder (vision, table transcription, detrim)
├── apps/
│   └── web/                     # React 19 + Vite Web Application
│       ├── src/                 # App shell, ThreadView, Composer, RightPanel, HistoryPanel, Admin
│       └── package.json
├── prototype/                   # Local prototypes — git-ignored, NOT part of the build
└── Docs/                        # Formal documentation taxonomy (enforced)
    ├── adr/                     # Keystone Architecture Decision Records
    ├── design/                  # Product UI/UX & architectural design specs
    ├── infrastructure/          # Inventory of schemas, contracts, dependencies
    ├── security/                # Threat models, trust boundaries, PII contracts
    ├── plans/                   # Proposals & execution build specs
    ├── spikes/                  # Timeboxed technical investigations
    └── conventions.md           # Engineering conventions & NASA Power Rules
```

---

## 5. Engineering Standards & Quality Discipline

Development strictly enforces the standards defined in [`Docs/conventions.md`](Docs/conventions.md):

* **Adapted NASA 10 Power Rules**:
  - **Simple Control Flow**: Zero recursion in production code.
  - **Bounded Loops**: Explicit iteration caps on all loops to prevent hangs.
  - **Single Page Functions**: Modular routines targeted at $<60$ LOC. Known exceptions, carried
    deliberately rather than silently: `gorag.Runtime.generate` (~300), `rag.RetrieveContext` (~226),
    `api.Chat` (~172), and the web `App()` component (~1,870). Each is a single orchestration whose
    steps share too much state to split without inventing indirection; they are the standing
    candidates for the next decomposition pass, not evidence the rule is honoured everywhere.
  - **100% Explicit Error Handling**: Mandatory `if err != nil` checking in Go; zero swallowed exceptions in Python.
* **3-Pillar Code Commenting**: Every module, struct, and function header documents **Business Purpose**, **Criticality Level** (`[CRITICAL | HIGH | MEDIUM | LOW]`), and **Upstream/Downstream Interconnections**.
* **Documentation Taxonomy**: Every non-source document lives in exactly one folder under `Docs/` per [`Docs/README.md`](Docs/README.md).
* **UI Design System**: All UI components consume predefined Layer 1–5 tokens with design detector compliance (`detect.mjs`).

---

## 6. Development & Verification Guide

### 6.1 Building & Running Tests

```bash
# 1. Go gateway — the race detector is not optional (see the dunk test, Docs/conventions.md §2.1)
make go-test                     # go test -race ./...
make go-vet

# 2. Python ingest worker — lint + format-check + mypy + pytest, warnings are errors
make check

# 3. React web application
cd apps/web && npx tsc --noEmit && npx vitest run && npm run build

# 4. Repository hooks
make hook-test

# Spike harnesses carry `//go:build spike` and are excluded from the default build:
make spike-build
```

All of the above run on every push and pull request via `.github/workflows/ci.yml`. CI additionally
sets `PATRONUS_REQUIRE_PTY=1`, which turns "no PTY available here" from a silent skip into a failure —
the Admin shell tests are the only coverage of that path.

### 6.2 Plan-Before-Build Protocol
No code is added to the repository without a written plan or spike proposal in `Docs/` that has been explicitly reviewed and approved by the Project Lead.

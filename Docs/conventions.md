<!-- lifecycle-banner: machine-readable metadata for documentation authority
lifecycle_status: canonical
lifecycle_tier: 0
-->

> **Lifecycle:** `canonical` (Tier 0) — current authority for Patronus engineering conventions.
> **Scope:** Project Patronus Repository (`/cmd`, `/pkg`, `/services/ingest`, `/apps/web`, `/prototype`, `/Docs`).
> **Enforcement:** Mandatory for all pull requests, code modifications, and agent/subagent tasks.

# Project Patronus — Engineering Conventions & Quality Standards

**Version**: 2.0.0
**Status**: Canonical Tier 0 Working Standard

This document defines the engineering conventions, safety rules, documentation taxonomy, architectural guidelines, and git workflows governing Project Patronus. This is the authoritative standard checked during implementation and code review.

---

## 1. Feature & Change Workflow

Every feature or non-trivial change follows a **Document → Spike → Document → Code → Test → Document** cycle. Documentation and proof bracket all engineering work; code is never the first step.

```mermaid
flowchart LR
    A["1. Document (Intent)"] --> B["2. Spike (Prove)"]
    B --> C["3. Document (Findings)"]
    C --> D["4. Code (Implement)"]
    D --> E["5. Dunk Test (Verify)"]
    E --> F["6. Document (Evidence & Close)"]
```

1. **Document (Intent):** Capture *what* and *why* first in a proposal (`Docs/plans/`), architectural record (`Docs/adr/`), or threat model (`Docs/security/`). No feature begins as undocumented code.
2. **Spike (Prove):** Validate risky, unproven, or performance-sensitive paths with a timeboxed spike under `Docs/spikes/spike_<0N>_<topic>/`, carrying a `harness.py`, `fixtures/`, and `README.md`.
3. **Document (Findings):** Fold spike verdicts, benchmark numbers, and decisions back into the owning plan or ADR *before* production code is written.
4. **Code:** Implement against the approved design and these conventions.
5. **Dunk Test (Verify):** Validate implementation with unit and integration tests under adversarial inputs and race conditions (`go test -race ./...`, `make check`, `make web-test`).
6. **Document (Evidence & Close):** Record an evidence packet in `Docs/evidence/` and update catalogs in folder `README.md` files.

### 1.1 Build-Entry Gate

Before implementation starts, the work MUST have:
- An approved proposal or build plan in `Docs/plans/` or an active spike in `Docs/spikes/`;
- Accepted ADR coverage for material technical trade-offs (`Docs/adr/`);
- Known limitations and security trust boundaries recorded before code is written (`Docs/security/`);
- Mechanical hook verification (`orient_guard.py`) confirming an active proposal context.

### 1.2 Evidence Gate

Runtime and security claims must match the explicit evidence level:
- **`VALIDATED`**: Reproducible test evidence or a committed evidence packet (`Docs/evidence/`) exists.
- **`FEASIBLE`**: Supported by a prototype or spike harness, but not yet production proof.
- **`PARTIAL`**: Only part of the claim is proven; remaining gaps are explicitly documented.
- **`PLANNED` / `DEFERRED`**: No implementation or readiness claim may depend on it.
- **`INVALIDATED`**: Do not build against the rejected path without a new ADR or spike verdict.

---

## 2. Core Safety & Reliability Standards (Adapted NASA/JPL 10 Power Rules)

Project Patronus adapts **NASA JPL's 10 Power Rules for Safety-Critical Code** to guarantee maximum reliability and security across Go, Python, and TypeScript services:

| NASA Principle | Adapted Engineering Rule for Patronus |
| :--- | :--- |
| **Rule 1: Simple Control Flow** | No recursion in production code. Use simple loops and explicit state machines to avoid stack overflow risks. |
| **Rule 2: Bounded Unbounded-Risk Loops** | Loops whose termination depends on **external or unbounded input** (network retries, polling, streaming, queue draining) MUST carry an explicit maximum iteration cap and context timeout. Loops that iterate a **finite, already-materialized dataset** (parsed rows, pages, chunks) run to completion and MUST NOT impose a cap that silently truncates data — validate the count instead. |
| **Rule 3: Single Page Functions** | Functions MUST fit on a single logical screen (target **< 60 lines** of code). Break complex routines into modular helper functions. |
| **Rule 4: Defensive Parameter Validation** | Validate all incoming parameters, non-nil pointer states, and bounded string lengths at function entry points. |
| **Rule 5: 100% Explicit Error Handling** | **Zero swallowed errors**. Every non-void function return MUST be explicitly checked (mandatory `if err != nil` with `%w` wrapping in Go; explicit exception catching with logging in Python). Never swallow exceptions silently. |
| **Rule 6: Narrow Variable Scope** | Declare variables at the narrowest possible scope level to minimize state mutation risks. |
| **Rule 7: Zero Static Analysis Warnings** | Code must pass static analysis with zero warnings (`go vet`, `golangci-lint`, `ruff`, `mypy`, `tsc`, `vitest`). |
| **Rule 8: Immutable Data Contracts** | Treat data models as immutable where possible. Use Pydantic models in Python and value receivers/struct copies in Go when passing state. |
| **Rule 9: Minimum Abstractions Discipline** | Prefer the simplest concrete construct. Do **not** add an interface, wrapper, indirection layer, or backward-compatibility shim ahead of a second real implementation (YAGNI). Change signatures directly and update callers. |
| **Rule 10: Named-Field Struct Construction** | Avoid positional constructors with multiple same-typed parameters. Construct structs with named fields at call sites so parameters cannot be silently transposed. |

---

### 2.1 Testing Discipline — the Dunk Test

Prototypes get dunked in water: you keep improving the design until **no air bubbles appear**. A change is
not done when it "works"; it is done when it survives an adversarial test pass **run as if the code were wrong**.

- **Assume it's wrong.** Approach every change as broken until adversarial tests prove otherwise, and treat a
  first-try green run as *suspect* — probe harder before trusting it. Add a regression test named for every
  bug the pass surfaces.
- **Right-size it — never over-engineer.** Ship the *simplest correct* solution: no abstraction,
  configurability, or generality the task doesn't demand. When a pass finds a wart — an inconsistency, a
  footgun, a redundant code path — **fix or delete it, don't wrap it**.
- **Write brutal, not gentle, tests.** Probe degenerate, boundary and adversarial inputs, not the happy path:
  empty/whitespace/huge/unicode/malformed inputs; both sides of every threshold; duplicate/missing keys;
  zero/one/over-budget collections; opposite/mismatched vectors; silent fallbacks.
- **Concurrency is not optional.** Anything with shared state (maps, counters, breakers, caches) is hammered
  from many goroutines/threads and run under the race detector (`go test -race`).
- **The suite must pass before you finish** — `go test -race ./...`, and (ingest) `ruff` + `mypy` + `pytest`.
  A green happy-path test is not a dunk; if the change touched a store, guardrail or limiter, prove the
  failure mode, not just the success.
- **No overclaiming.** Code must do what its doc/comment says, or the doc says what the code does. If a claim
  isn't backed by the implementation, fix one side and note it — never ship the gap.

## 3. Multi-Service Architecture & Tech-Stack Conventions

### 3.1 Go Gateway (`cmd/server`, `pkg/`)

- **Formatting & Imports**: Standard `gofmt` and `goimports` formatting.
- **Context Propagation**: Pass `ctx context.Context` as the first parameter for all network, database, and cancellation-sensitive functions. Never use `context.Background()` deep in call trees.
- **Error Wrapping**: Wrap errors with context: `fmt.Errorf("action description: %w", err)`. Branch on `errors.Is()` / `errors.As()`, never string matching on `err.Error()`.
- **HTTP Request Bounds**: Bound untrusted browser inputs using `http.MaxBytesReader` (e.g. `maxChatBodyBytes = 64KB`). Strictly decode JSON with `decoder.DisallowUnknownFields()`.
- **SSE Streaming**: Set read timeouts appropriately; do NOT set `WriteTimeout` on SSE handlers as it kills in-flight event streams. Flush after every event.
- **Concurrency Safety**: Guard shared state with `sync.Mutex` or `sync.RWMutex`. Always use `defer mu.Unlock()`.
- **Fail-Closed Policy**: Security, authorization, and session policies deny by default.

### 3.2 Python Ingest Service (`services/ingest`)

- **Python Version**: Python 3.12+ slim.
- **Host Venv Tooling**: Quality gates run in host venv via `make check` (`ruff check`, `mypy --ignore-missing-imports`, `pytest`).
- **Type Annotations**: Mandatory type hints on ALL function parameters and return values (`def parse_document(file_bytes: bytes, filename: str) -> list[DocumentChunk]:`).
- **Data Models**: Use `Pydantic` `BaseModel` for API payloads, config settings, and internal data structures.
- **Error Handling**: No bare `except:`. Log error detail and re-raise or return structured domain error responses.

### 3.3 React Chat/Admin Web UI (`apps/web`)

- **Framework**: React + Vite SPA with TypeScript (`tsc -b`).
- **Design Tokens**: Consume Layer 1–5 tokens (`index.css`) for color, radius, spacing (4px grid + 2px sub-grid), z-index, and duration.
- **No Ad-Hoc Styling**: Avoid hardcoded hex colors, arbitrary inline margins, or ad-hoc utility hacks.
- **Accessibility & Contrast**: Text contrast ≥ 4.5:1, keyboard focusable targets (coarse targets ≥ 44px), explicit `:focus-visible` states, and `prefers-reduced-motion` fallbacks.
- **Unit Testing**: Component state and API client logic tested with `vitest` (`make web-test`).

---

## 4. Documentation & GFM Taxonomy Standards

### 4.1 GitHub Flavored Markdown (GFM) Standard

- All `.md` files MUST strictly adhere to GFM and CommonMark specifications.
- Use GFM alerts (`> [!NOTE]`, `> [!IMPORTANT]`, `> [!WARNING]`, `> [!TIP]`, `> [!CAUTION]`) for critical context.
- Fenced code blocks MUST specify a language tag (`go`, `python`, `json`, `sql`, `mermaid`, `bash`).
- **Mermaid Block Mandate**: Flowcharts, decision trees, sequences, and architecture diagrams MUST use ```mermaid blocks — **never ASCII box-drawing characters** (`►`, `◄`, `█`, `═`, `╔`, `╗`, `╭`, `╯`). Enforced mechanically by `mermaid_guard.py`.

### 4.2 Code Commenting Standard (The 3 Pillars)

Every non-trivial package, module, class, and function header MUST include structured comments addressing:
1. **Business Aspect / Purpose**: Why is this code here, what business/technical goal does it serve?
2. **Criticality Level**: `[CRITICAL | HIGH | MEDIUM | LOW]`.
3. **Interconnections & Dependencies**: Upstream data feeds and downstream code consumers.

```go
// Chat handles POST /api/chat using the gateway SSE contract.
//
// Business purpose: Provide streaming RAG chat response endpoints for the React browser client.
// Criticality: HIGH - core user chat interaction pipeline.
// Interconnections: Mounted by pkg/server, delegates to llm.ChatRuntime or llm.StreamingChatRuntime.
```

### 4.3 Documentation Taxonomy & Placement (Drift-Proofing)

Every non-source document lives in **exactly one** category under `Docs/`, per the taxonomy in [`Docs/README.md`](README.md). Nothing loose in `Docs/` root (only `README.md` and `conventions.md`), and **no `.md` docs under `services/`, `prototype/`, etc.** (component `README.md` excepted).

| Folder | What Lives Here | Catalog |
| :-- | :-- | :-- |
| [`adr/`](adr/README.md) | **Keystone** architecture decisions only (foundational, expensive to reverse) | ✓ |
| [`design/`](design/README.md) | Design docs — split into `ux/`, `ui/`, `architecture/` | ✓ |
| [`infrastructure/`](infrastructure/README.md) | Inventory of methods, dependencies, schema, contracts | ✓ |
| [`security/`](security/README.md) | Security design — prompt injection, trust boundaries, threat models | ✓ |
| `evidence/` | Evidence packets of landed build slices | ✓ |
| [`plans/`](plans/README.md) | Proposals & forward plans — split into `design/`, `infra/`, `security/` | ✓ |
| `spikes/` | Timeboxed technical investigations (harness + fixtures + report) | ✓ |
| [`templates/`](templates/README.md) | Canonical doc templates | ✓ |
| `archive/` | Superseded / withdrawn documents | ✓ |

Updating or adding a document **MUST update that folder's `README.md` catalog** in the same change. Enforced mechanically by `doc_placement.py`.

---

## 5. Git, Shell, & Hook Security Standards

### 5.1 Versioning Strategy

Project Patronus adheres to **Semantic Versioning 2.0.0 (`MAJOR.MINOR.PATCH`)**:
- `MAJOR`: Incompatible API or database schema breaking changes.
- `MINOR`: Backwards-compatible new features, new parsers, or API additions.
- `PATCH`: Backwards-compatible bug fixes and performance patches.

### 5.2 Conventional Commit Message Format

Commit messages MUST follow Conventional Commits (`type(scope): summary`) and articulate technical context, changes, and lead approval status:

```text
<type>(<scope>): <short description in present tense>

1. CONTEXT:
   Explain the business/technical context driving this commit.

2. WHAT CHANGED:
   Detailed bullet points of modified files, structs, or functions.

3. APPROVAL STATUS:
   Reviewed and Approved by Project Lead: [YES / APPROVED IN PLAN #...]
```

Allowed commit types: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `style`, `perf`, `build`, `ci`, `revert`.

### 5.3 Shell & Git Safety Guard Rules

Enforced by a pre-execution shell guard in the development tooling:
1. **No Direct Main Push**: `git push origin main` / `master` is forbidden. Push feature branches and open PRs.
2. **Stage Only Your Own Files**: Broad staging (`git add .`, `git add -A`, `git commit -a`) is forbidden. Stage slice files explicitly by path.
3. **No Trailers**: Commit messages carry no `Co-authored-by:` or `Generated with` trailers.
4. **No Destructive rm**: `rm -rf` on workspace, home, or root paths is forbidden. Use `make clean`.
5. **No Raw DB Drops**: `dropdb` and `DROP DATABASE` are forbidden. Use migrations.


---

## 6. Compliance & Pre-Merge Checklist

Before marking any task, pull request, or milestone complete, verify:

- [ ] Proposal or spike approved in `Docs/plans/` or `Docs/spikes/` before code creation (`orient_guard.py`).
- [ ] Code follows NASA Power Rules (no recursion, bounded loops, <60 line functions, explicit error handling).
- [ ] All exported functions and package headers include 3-Pillar comments (Business Purpose, Criticality, Dependencies).
- [ ] Zero static analysis warnings (`golangci-lint`, `go vet`, `ruff`, `mypy`, `tsc`).
- [ ] Unit test suite passes 100% cleanly (`make hook-test && make go-test && make check && make web-test`).
- [ ] UI files pass impeccable design check and adhere to Layer 1–5 design tokens.
- [ ] Commit message follows Conventional Commits standard with Context, What Changed, and Approval Status.
- [ ] Documentation added to the correct category under `Docs/` and catalog updated in folder `README.md`.
- [ ] Evidence packet recorded in `Docs/evidence/` for landed build slices.

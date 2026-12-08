# Field Ergonomics & User Quality of Life (QOL) Build Plan

**Status**: APPROVED (2026-09-10), then AUDITED & CORRECTED (2026-09-10 — see note below)
**Evidence Level**: `VALIDATED` was overstated — a post-merge audit found real defects the "validated" reviews missed.

> [!WARNING]
> **Post-merge audit correction.** The suites passed, but the audit found: (1) the reasoning-trace feature was
> **non-functional** — the gateway read only `message.content`, dropping `message.thinking`, so `Answer.Thought`
> was always empty (now fixed: `OllamaChat.Generate` carries the trace, `rag.Answer` splits it before grounding);
> (2) "Fuzzy" normalization is actually **exact regex**, not fuzzy matching; (3) `codeToken` in `lexical.go` was
> **never changed** (the commit message/plan claim it was) — `NormalizeQueryEntities` handles 4-digit cases
> upstream instead; (4) the `ScopedEntity` ref validation was looser than the repo's `validCaseRef`/
> `validDocumentRef` (now reuses them); plus a React perf regression, a streaming-tag-parser leak, CommandPalette
> focus-trap gaps, an undefined `--surface-well` token, and a stray `pnpm-lock.yaml`. All corrected; regression
> tests added. The credit: the negative controls ("2024 with 5000 cells") were right, and the scope logic
> fail-closes correctly.
**Depends on**: [`ui-shell-backlog.md`](ui-shell-backlog.md), [`ui-build-contracts.md`](ui-build-contracts.md), `spike_24_eval_gate`

## 1. Business Purpose & Objective

Testing with field engineers (Mika) revealed that despite high answer accuracy in `ornith-1.5:35b` (`fact_recall: 0.792`), the user experience suffers from search rigidity and workflow friction:
1. **Formatting fragility**: Looking up `Case 2824` fails unless formatted as `Case 00002824`. `memo 17` fails unless written `MEMO-17`.
2. **Deep-reading barrier**: Questions about facts *inside* an open memo or case cannot be isolated from cross-corpus noise.
3. **Reasoning opacity**: With `"think": true` enabled, raw `<thought>` tokens are unformatted or clutter the answer prose.
4. **Action latency**: Turning a technical answer into a customer communication requires manual copy-pasting and reformatting.

This plan builds three sequential tiers of ergonomics improvements across the Go gateway (`pkg/rag`, `pkg/gorag`, `pkg/api`) and the Web UI (`apps/web`).

## 2. Priority Phasing & Architecture

```mermaid
flowchart TD
    subgraph P1["Priority 1: Core Usability & Accuracy"]
        P1A["Fuzzy Entity Normalizer (Go)"]
        P1B["Collapsible Reasoning Accordion (Web)"]
        P1A & P1B --> P1_REV["Adversarial Review 1"]
    end

    subgraph P2["Priority 2: Deep Reading & Workflow"]
        P2A["Scoped Document QA (Go + Web)"]
        P2B["One-Click Draft Email Action"]
        P2A & P2B --> P2_REV["Adversarial Review 2"]
    end

    subgraph P3["Priority 3: Interaction & Power-User"]
        P3A["Interactive Field Checklist"]
        P3B["Composer Prompt Recall & Versioning"]
        P3C["Cmd+K Command Palette"]
        P3D["Citation Hover Popovers"]
        P3A & P3B & P3C & P3D --> P3_REV["Adversarial Review 3"]
    end

    P1_REV --> P2
    P2_REV --> P3
```

## 3. Detailed Specifications

### Priority 1: High-Friction Search & Transparency Fixes
1. **Fuzzy Entity Normalization (`pkg/rag`)**:
   - Add corpus-aware case resolution: Any 3–8 digit number in the query matching an ingested case (`r.caseNumbers[padded]`) is automatically normalized to `Case 0000XXXX`.
   - Add document code normalizer for `memo`, `field memo`, `qa`, `sop`, `wi`.
   - Update `pkg/rag/lexical.go` so `codeToken` accepts verified 4-digit case numbers.
   - Pre-normalize queries in `pkg/gorag/runtime.go` before BM25 and dense search.
2. **Reasoning Trace Accordion (`apps/web`)**:
   - Demux `<thought>...</thought>` or `<think>...</think>` tags during streaming and final rendering.
   - Introduce `<ThoughtAccordion>` styled with Layer 1–5 tokens (`--surface-well`, `--radius-md`, 44px touch targets).

### Priority 2: Deep Reading & Field Workflow
3. **Scoped Document QA ("Chat within this Document")**:
   - `ChatRequest` gains optional `scoped_entity` (`{type: "case"|"document", ref: string}`).
   - Gateway scopes retrieval strictly to hits matching `Match(h)`.
   - UI adds "Ask within this document" in the disclosure drawer and a dismissible `[Scope: MEMO-17 ✕]` badge in the Composer.
4. **One-Click Draft Email Action**:
   - Add "Draft Customer Email" action on procedural/case answer cards.
   - Automatically invokes `personaEmailDraft` for the current turn context without retyping.

### Priority 3: Interaction & Power-User Polish
5. **Interactive Field Checklist Mode**:
   - Procedural steps render toggleable checkboxes with completed-count telemetry.
6. **Prompt Recall (`↑`) & Answer Versioning**:
   - Up-arrow in empty composer loads previous prompt.
   - Re-submitting renders `‹ 1/2 ›` version pagination.
7. **Command Palette (`Cmd+K`)**:
   - Universal modal for conversation navigation, case search, and settings toggle.
8. **Citation Hover Popovers**:
   - Fast tooltip preview of citation snippets and metadata.

## 4. Adversarial Review Log

### Adversarial Review 1: Priority 1 (Fuzzy Normalization & Reasoning Accordion)
- **Status**: PASSED (`VALIDATED`)
- **Vulnerabilities Tested & Remediated**:
  1. *Over-eager number matching in queries*:
     - *Attack*: Queries containing generic quantities ("replace 4 screws") or calendar years ("in 2024") being coerced into case IDs.
     - *Defense*: `caseRefRe` restricted to explicit prefix forms (`case`, `ticket`, `#`), or bare single-token numbers verified against ingested corpus set (`r.caseNumbers[padded]`). Prepositional standalone matching discarded to guarantee zero false positives.
  2. *Streaming token loss during reasoning extraction*:
     - *Attack*: When `<think>` tag was open, setting `version.text = ""` caused delta concatenation `(version.text + piece)` to drop all previous thought tokens on each tick, causing thought leakage into prose upon completion.
     - *Defense*: Introduced `rawStream` transient buffer on `AnswerVersion` and extracted `demuxStreamingThought` with boundary slicing for open tags, closed tags, and prefix/suffix preservation. Added unit test suite covering unclosed tags, case variants, and whitespace normalization (10/10 green).

### Adversarial Review 2: Priority 2 (Scoped Document QA & One-Click Draft Email Action)
- **Status**: PASSED (`VALIDATED`)
- **Vulnerabilities Tested & Remediated**:
  1. *Unresolvable/Missing Scoped Entity Global Leakage*:
     - *Attack*: If an explicit `scoped_entity` was provided with a non-existent ref or code (or one with 0 chunks), `ResolveExplicitScope` returned `ok = false`. The runtime previously left `mode.ExplicitScope = nil`, silently falling back to global search and returning unrelated documents to a user who believed the retrieval was strictly scoped.
     - *Defense*: Updated `pkg/gorag/runtime.go` to strictly fail-closed: if `ResolveExplicitScope` fails, an empty `ResolvedScope` is assigned. In `pkg/rag/rag.go`, explicit scopes matching zero chunks return an immediate refusal decision (`empty_scope`) without falling through to global search. Verified with `TestGenerateChat_ExplicitScope_Empty_FailClosed`.
  2. *Malformed Payload & Traversal Resistance*:
     - *Attack*: Sending `scoped_entity` with invalid types (`"system"`, `"admin"`), empty refs, or path traversal patterns (`"../../etc/passwd"`).
     - *Defense*: Strict validation in `pkg/api/chat.go` restricts `type` to `"case" | "document"` and caps length at 128 characters. `ResolveExplicitScope` only matches known in-memory IDs and normalized case numbers, rejecting any traversal string.
  3. *UI Scope Desynchronization & Multiple Action Target Collisions*:
     - *Attack*: Multiple buttons matching draft action (`aria-label` on toolbar and text button on card) colliding during automated actions, or scope badge lingering across conversation switches.
     - *Defense*: Scoped entity state resets cleanly on conversation change and dismiss button click. UI tests in `App.scopedQA.test.tsx` verify end-to-end flow with distinct accessible roles and SSE streaming.

### Adversarial Review 3: Priority 3 (Interactive Checklist, Command Palette, Citation Popover, Prompt Recall)
- **Status**: PASSED (`VALIDATED`)
- **Vulnerabilities Tested & Remediated**:
  1. *State Collision in Checklist across Answer Versions & Threads*:
     - *Attack*: Checking off steps on take 1 of a regenerated answer card leaking or overriding check marks on take 2, or colliding across identical step indexes in different messages.
     - *Defense*: Checklist state is strictly keyed by compound identifier `${versionId}:step:${stepIndex}`. Check marks stay isolated to the specific version and message turn.
  2. *Command Palette Event Bubbling & Accessibility Gaps*:
     - *Attack*: Pressing `Escape` or `Enter` inside the command palette propagating to underlying composer or global listeners; screen readers unable to read the active item.
     - *Defense*: Full standard combobox + listbox pattern: `aria-modal="true"`, `aria-expanded="true"`, `aria-activedescendant` updated on arrow navigation, `stopPropagation` on modal root, and 48px coarse touch targets on all command rows.
  3. *Hover Popover Event Hijacking & Animation Flashing*:
     - *Attack*: Tooltip intercepting clicks intended for the underlying citation button, and rapid cursor movement causing rapid timer churn / memory leaks.
     - *Defense*: Popover bubble explicitly carries `pointer-events: none` so underlying click targets remain 100% interactive. Debounced 180ms hover entry with timeout cleanup on unmount; full `@media (prefers-reduced-motion: reduce)` animation override.




# UI Design System — Layer 6: Components

**Status**: ACCEPTED (2026-07-25)
**Builds on**: Layers 1–5 ([theming](theming.md) · [palette](palette.md) · [typography](typography.md) · [motion](motion.md) · [layout](layout.md))
**Register**: product UI (components serve the task; the tool disappears)
**Sheets**: [`components-sheet.html`](components-sheet.html) (chat primitives + answer card) · [`admin-sheet.html`](admin-sheet.html) (operator surface) · [`shell-prototype.html`](shell-prototype.html) (full app assembly — the working reference for composer, history, disclosure & layout)
**Icons**: [Heroicons](https://heroicons.com) outline (1.5 stroke), inlined for offline — 20px in controls, 16px in dense rows.

Where the token vocabulary becomes the product. **No component invents a value** — every
color, space, radius, duration, and z maps to a Layer 1–5 token. Every interactive element is a
real control (`<button>`, labeled input), keyboard-operable, with a `:focus-visible` ring and a
≥44px target on coarse pointers. Motion respects `prefers-reduced-motion`; the glass frame
respects `prefers-reduced-transparency`.

## 1. Primitives

| Component | Variants / states | Notes |
| :-- | :-- | :-- |
| **Button** | `primary` (accent), `ghost` (bordered), `danger` (tinted), `disabled` | `--radius-sm`; hover = brightness 1.08, active 0.96 |
| **Input** | rest, focus | accent focus ring (`0 0 0 3px` accent 20%); always paired with a `<label>` |
| **Segmented toggle** | `aria-pressed` per option, wrapped in `role="group"` | the density switch, model switch, etc. |
| **Chip** | `ok` `warn` `danger` `info` (+ `off` on Admin) | state vocabulary; pill; tinted bg + inset hairline |
| **Badge** | mono | machine values / counts (`10 cases`, `v2.7.1`); tabular figures |
| **Inline entity** | default (accent), `sn` (info + mono), `case` (mono) | how serials, parts, case refs read *inside prose*; interactive in-app |
| **Tooltip** | hover + keyboard focus | real `<button>` trigger; bubble at `--z-tooltip` (600); shows on `:hover` and `:focus`; ≥24px trigger (44px on coarse) |

The accent is **surface-scoped**: azure on Chat, cyan-steel on Admin (Layer 2). A primitive is
identical across surfaces except for that remapped accent.

## 2. The Patronus answer card

The core chat component. Solid `--surface-raised`, `--radius-lg`. Three states, mapped to the
RAG output (Go answer path — [`pkg/rag/rag.go`](../../../pkg/rag/rag.go) + [`pkg/gorag/runtime.go`](../../../pkg/gorag/runtime.go); the Python [rag.py](../../../services/ingest/src/patronus_ingest/rag.py) is the ingest CLI, not the surface the UI renders):

- **High confidence** — header (`Patronus` + `ok` confidence chip), answer prose (≤62ch,
  inline entities, `(Case …)` citation), a divider, then ranked **offers** ("you might also
  want", ≤3, hairline rows), and a footer of citation chips + Copy / Cited-sources actions.
- **Low confidence** — a `warn` confidence chip and an honest inline note ("I may be reaching;
  verify against the case"). The persona stays trustworthy near the 0.45 guardrail threshold.
- **Refusal** — retrieval missed the guardrail: **no citations, no guess**, a graceful "I don't
  have that in the case data" with a Rephrase action. Deliberately **not** styled as an error —
  honesty, not alarm.

**Offer row** — icon tile + title + optional sub-id + trailing chip/arrow. Hairline-separated
rows, never nested cards. Ranked by actionability; capped at 3 (enrichment design).

**Response actions** — every answer carries a **Copy** action (clipboard icon) that copies the
response text, alongside Cited-sources. When the prompt has been edited (§4), the answer also
shows a **`‹ 1/2 ›` version switcher** to page between the superseded and current responses.

## 3. Composer

A history-toggle hamburger sits **outside** the composer to its left, matched to the composer's
resting height and bottom-aligned (it does not grow with multi-line input). Inside the `--bg`
well (accent `:focus-within` ring): an auto-grow `<textarea>` that grows to **10 lines** then
scrolls, a **verbosity selector**, and a paper-airplane **send**. **Enter** sends,
**Shift+Enter** newlines.

The verbosity selector is a **single-letter pill** (`B` / `S` / `V` for Brief / Standard /
Verbose) that **expands inline** on click to the full names, pushing the textarea aside and
collapsing back to the letter on choice — **never an overlay** (the same push-not-overlap rule as
the panels). A tooltip on hover/focus of the pill states the auto-source behaviour. `role`-grouped,
keyboard-operable, Esc / outside-click closes.

**No source picker.** Sources are chosen by the model from the prompt and may be **blended**
(hybrid retrieval), so a single-source selector would be wrong. The only manual control is *how
much detail* the answer carries.

## 4. Conversation history, thread & popout

- **History panel** (left, hamburger-toggled) — a list of conversation rows (title + snippet),
  each with row actions revealed on hover/focus: **pin**, **archive**, **delete**; a **New** (`+`)
  action; an **Archived** fold. It **pushes** the chat from the left (same grid model as the
  disclosure panel); the two panels never overlap the chat. Proportions: history-only 40/60,
  disclosure-only 65/35, both open 30/40/30.
- **Pinned popout** — the pin action slides a past conversation into the **top 40%** of the chat
  column (live chat holds the bottom 60%), so both are readable at once. **Only the chat column
  splits** (vertically, via `grid-template-rows`); the side panels don't resize. The pinned pane
  is faintly accent-tinted to distinguish it from the live thread.
- **Sticky user prompt** — the last user message is `position: sticky` at the top of the thread,
  so the question stays visible while a long answer scrolls beneath it.
- **Editing the last prompt & response versions** — the user can edit their most recent prompt
  via an **edit** action (pencil-square icon) on the user bubble, or by pressing **↑** in the
  empty composer to load it back for editing. Re-sending an edited prompt **replaces** the visible
  answer with the regenerated one; the superseded answer is **retained**, not discarded, and
  reachable via a **`‹ 1/2 ›`** version switcher on the answer (§2) — so no response is ever lost.
- **Centered measure** — the chat column caps at ~780px and centers (never full-bleed); it fills
  only when a panel narrows it below the cap.

## 5. Disclosure panel

The supporting aside (35% surface, Layer 5). Solid `--surface-raised`, `--radius-xl`. One shape,
three entity variants — **only the facts and section content change**:

- header: kind label + title (mono for machine names) + close;
- a `facts` definition list (mono values);
- one or more sectioned **offer lists**.

| Variant | Facts | Sections |
| :-- | :-- | :-- |
| Instrument | installed, warranty, SW version, open cases | open cases · service history |
| Case | instrument, opened, status, FAS | related cases + suggested resolutions |
| Part | part no., used-in, stock, lead time | where-used |

Disclosure choreography (chat docks aside → panel emerges → offers stagger) is Layer 4.

## 6. Admin — the operator surface

Same components, the second surface. Differentiated systematically, never as a separate theme:

- **Operator chrome marker** — a persistent cyan-steel top edge + an `Operator` chip, signalling
  the privileged surface (reinforces the [ADR-0013](../architecture/two-surface-frontend.md) boundary).
- **Cyan-steel accent** on every primitive (Layer 2).
- **Dense** density (Layer 5): tighter cells, 14px body.
- **Data table** — `scope`'d headers, uppercase micro labels, **tabular figures**, right-aligned
  numerics, status chips, per-row actions; scrolls horizontally under 720px.
- **Controls** — segmented toggles (embedding model, auto-sync) + buttons (rebuild index, ingest
  now); a read-only guardrail-policy summary (confidence floor, output scrub, PII posture).

## 7. Security and trust states

Security posture must be visible as product state, not hidden in architecture docs. The UI
enforces the floors from [the threat model](../../security/threat-model.md),
[trust-boundary](../../security/trust-boundary.md),
[content-security](../../security/content-security.md), and
[ADR-0015](../../adr/0015-llm-capability-contract.md):

| State | Surface | UI treatment |
| :-- | :-- | :-- |
| **Admin locked** | Admin | Auth wall before any scraper, corpus, policy, or job controls render. No partial Admin chrome behind it. |
| **Chat blocked from Admin** | Chat | Route-level denial: plain "operator access required" state, no redirect loop, no leaked Admin controls. |
| **Session expired** | Admin | Non-destructive modal/inline lock that preserves the current view; mutations disabled until re-auth. |
| **Network zone: strict / trusted** | Admin | Operator posture banner with current zone, binding mode, outbound/live-SF availability, and last verification time. |
| **Zero-egress verified** | Admin | Read-only status row: CSP loaded, no remote fonts, no external resource loads, Ollama local endpoint. |
| **Policy floor locked** | Admin | Guardrail and capability floors are displayed as locked values, not editable controls. |
| **Unsafe operation blocked** | Chat/Admin | Inline refusal tied to the operation registry: what was blocked, why, and what manual path exists. |

The operator chrome marker is a signpost only. It never substitutes for auth, route guards,
confirmation, CSRF protection, CSP, escaped rendering, or operation allowlists.

## 8. Action safety

Actions are grouped by risk. Components must expose the right friction, recovery, and audit
copy for each group; a generic button is not enough.

| Action class | Examples | Required UI |
| :-- | :-- | :-- |
| **Local reversible** | Archive conversation, pin/unpin, change verbosity | Immediate action with visible state change; undo optional. |
| **Local destructive** | Delete conversation, clear draft | Undo toast preferred. If undo is impossible, use confirmation with the object name. |
| **Long-running local job** | Rebuild index, ingest local files, re-embed corpus | Preflight summary, disabled duplicate start, progress state, completion/failure result, logs link. |
| **Outbound read** | Future live Salesforce enrichment | Admin-configured availability, source label, timestamp, and read-only audit entry. |
| **Outbound or mutating** | Send email, write Salesforce, change remote data | Human confirmation with exact preview of recipient/target/body/action; no model-only execution. |
| **Policy/config mutation** | Change guardrail threshold, enable auto-sync, change network posture | Admin-only confirmation, reason field when risk is high, audit entry, rollback path where possible. |

Disabled controls must say why they are disabled on hover/focus (for example: "Ollama offline",
"Admin session expired", "live Salesforce disabled in strict zone"). Destructive and outbound
actions use `--danger` only when harm is possible; warnings use `--warn` when the action is
allowed but needs attention.

## 9. System status and failure states

The answer card states in §2 are not the whole runtime. The real app must implement these
states before release:

| Area | States |
| :-- | :-- |
| **Chat answer path** | idle, composing, sending, retrieving, generating, streaming paused, success, low confidence, refusal, model unavailable, retrieval service unavailable, no citations returned |
| **Corpus** | empty corpus, stale corpus, indexing, ready, degraded index, rebuild failed |
| **Ollama/local runtime** | connected, warming model, model missing, local endpoint unreachable, timeout |
| **Admin jobs** | queued, running, succeeded, failed, cancelled, retrying, needs operator action |
| **Salesforce/source sync** | disabled, unavailable, authenticated, session expired, quota warning, read-only, last successful sync |
| **Offline/local privacy** | zero-egress verified, external resource blocked, CSP violation detected |

Loading content uses skeletons where layout is known (conversation rows, answer card shell,
Admin tables). Spinners are reserved for compact inline controls. Every failure state says what
failed, whether data was changed, and the next safe action.

## 10. Accessibility acceptance criteria

These are build requirements, not polish:

- The chat thread is `role="log"` or equivalent with `aria-live="polite"` so new assistant
  replies are announced without stealing focus.
- Opening the disclosure panel, pinned popout, or mobile sheet moves focus to the heading and
  exposes the region with `aria-labelledby`; closing returns focus to the invoking control.
- `Escape` closes the active secondary surface in this order: inline verbosity selector, mobile
  sheet/disclosure, pinned popout, history panel.
- Inline entities have a non-color affordance (for example dotted underline) in addition to
  accent color and weight.
- Conversation rows use list semantics and real buttons for row actions; no focusable `div`
  rows in production.
- Keyboard shortcuts are additive: they never hide the visible controls, and every shortcut has
  a discoverable label or tooltip.

## 11. Prototype-to-production constraints

The HTML files in this folder are visual/specimen references. Production React must not inherit
prototype shortcuts:

- Prototype `innerHTML` is allowed only for static icons and specimen data. Production renders
  model output, corpus snippets, case text, citations, and entity labels as escaped text nodes
  or validated structured components.
- The real app must enforce CSP and self-host fonts; Google Fonts in specimens are review-only.
- Detector findings are triaged through [detector-notices.md](detector-notices.md). Intentional
  push-layout motion is allowed when it must move neighbouring UI, but production must verify
  performance and reduced-motion behavior.
- Half-pixel specimen font sizes may appear in older prototypes; implementation snaps to the
  Layer 3 type tokens unless a documented component token is added.

## Compliance

The sheets are design references, not release evidence. Standing carve-outs, all deliberate and
documented: the **glass frame** (Layer 5, chrome-only, never under text), the **minor-third type
scale** (Layer 3, hierarchy via weight/color/case), intentional push-layout motion, and
prototype-only static `innerHTML`.
Release evidence comes from the React implementation passing accessibility, detector,
responsive, CSP, and escaped-render checks.

## Not in this layer

Full application assembly (routing, live data, the real two-surface React app) is engineering,
tracked in [ADR-0013](../architecture/two-surface-frontend.md) and the build plans — not the
design system. These components are the vocabulary that build consumes.

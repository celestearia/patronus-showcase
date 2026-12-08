---
status: proposed
date: 2026-07-25
deciders: Project Lead
supersedes:
superseded-by:
---

# UI Build Contracts

## Status

`proposed`. Drafted from the approved UI critique follow-up. This is the bridge between
the accepted UI design layers and the future React implementation.

## Context & Problem Statement

The UI design system is visually mature, but the build needs contracts that prevent drift
in the places where Patronus carries real risk: security posture, untrusted model/corpus
text, local-private guarantees, operator actions, accessibility, and runtime failure states.

## Decision Drivers

- The Chat/Admin split is a security boundary, not only navigation.
- The model and corpus output are untrusted at render time.
- Operators will run powerful local and future outbound actions.
- FSE devices are Windows laptops, Surface tablets, and phones.
- Professional density is acceptable; ambiguity around safety states is not.

## Contract Matrix

| Area | Contract | Acceptance evidence |
| :-- | :-- | :-- |
| **Answer card** | Implements high confidence, low confidence, refusal, generating, model unavailable, retrieval unavailable, and no-citation states. | Component stories or fixtures for each state; no state shares misleading color/copy. |
| **Untrusted text rendering** | Model output, corpus snippets, Salesforce case text, citations, and entity labels render as escaped text or validated structured fields. | Test fixture with HTML/script payload renders inert text; no `dangerouslySetInnerHTML` for untrusted fields. |
| **Entity disclosure** | Wide: 65:35 aside. 768–1359px constrained tablet/window: side reveal remains beside chat, but secondary panes are mutually exclusive. Phone: one full-screen sheet. Drill-down replaces in place with breadcrumb. | Responsive tests at laptop 1440p, Surface landscape/portrait, constrained desktop window, phone width. |
| **Secondary surfaces** | History, pinned popout, and disclosure do not stack as competing secondary panes on narrow screens. | Interaction test: opening one secondary surface closes/replaces the prior active one where the breakpoint requires it. |
| **Admin auth** | Admin controls never render before authentication. Expired sessions disable mutations while preserving view context. | Route tests for locked, authenticated, expired, and denied states. |
| **Operation registry** | The UI renders only server-declared typed operations; no free-form tool/action execution is exposed. | Fixture with unknown operation is rejected with a safe blocked state. |
| **Outbound/mutating confirmation** | Email send and future remote mutations require human confirmation with exact preview of target, payload, and effect. | Interaction test verifies no send/write call before confirmation. |
| **Local destructive actions** | Delete/clear actions provide undo or object-name confirmation when undo is impossible. | Test verifies recovery path and accessible announcement. |
| **Long-running Admin jobs** | Ingest, rebuild, re-embed, and sync jobs show preflight, running, success, failure, retry/cancel where available, and logs link. | Job-state fixtures cover queued/running/succeeded/failed/cancelled. |
| **Network posture** | Admin shows strict/trusted zone, local binding, outbound availability, zero-egress status, and locked security floors. | Static fixture and policy fixture; locked controls cannot be toggled in UI. |
| **Accessibility** | Chat is announced as a live log; disclosure/sheets manage focus; Escape dismisses active secondary surfaces; entities have non-color cues. | Automated a11y check plus keyboard walkthrough. |
| **Keyboard efficiency** | Visible controls remain primary; shortcuts add speed for professionals and are discoverable. | Shortcut map documented; tests for composer focus, history toggle, search/new, and list navigation. |
| **Detector triage** | Detector output is interpreted through `detector-notices.md`; sanctioned findings are justified, real findings are fixed. | Review notes cite the relevant design layer or fix the issue. |
| **Prototype constraints** | Static HTML specimens can use trusted-icon shortcuts; production React cannot inherit untrusted `innerHTML`, CDN fonts, or arbitrary type values. | Lint/audit rule or review checklist blocks unsafe production patterns. |

## Component Contracts

### Chat Shell

- Owns thread, composer, history, pinned popout, and disclosure layout.
- Inputs: session list, active session, runtime status, active secondary surface.
- Events: new session, select session, archive, delete, pin, open disclosure, close secondary.
- Required states: empty thread, history empty, archived empty, loading history, runtime offline.
- Accessibility: thread `role="log"` or equivalent; visible heading; focus-return on secondary close.

### Composer

- Owns prompt text, send action, answer verbosity, and edit-last-prompt affordance.
- Inputs: draft text, sending state, selected verbosity, disabled reason.
- Events: submit, update draft, select verbosity, load last prompt.
- Required states: idle, focused, multiline, max-height scroll, sending, disabled, validation error.
- Keyboard: Enter sends, Shift+Enter inserts newline, Up on empty draft loads last prompt.

### Answer Card

- Owns answer prose, citations, confidence state, response actions, and version switcher.
- Inputs: structured answer envelope, citations, retrieved chunk metadata, confidence/refusal reason.
- Events: copy answer, open cited sources, switch version, open entity.
- Required states: high confidence, low confidence, refusal, generating, no citations, copy success/failure.
- Rendering: answer prose and snippets are escaped text; entities come from structured annotations.

### Disclosure Sheet/Panel

- Owns instrument/case/part/account context and ranked offers.
- Inputs: entity type, entity id, facts, ranked offers, breadcrumb stack, loading/error state.
- Events: close, breadcrumb back, open nested entity, trigger typed operation.
- Required states: loading, populated, empty/no enrichment, failed, stale source.
- Responsive: aside on wide screens; side reveal remains beside chat on constrained
  tablet/desktop widths but only one secondary pane may be active; full-screen sheet on phone.

### Admin Surface

- Owns operator-only corpus, source, policy, job, model, and posture controls.
- Inputs: auth state, network posture, source status, job list, guardrail policy, model status.
- Events: authenticate, run ingest, rebuild index, retry job, cancel job, change allowed config.
- Required states: locked, session expired, permission denied, job running, job failed, source unavailable.
- Security: locked floors displayed read-only; outbound/mutating actions require confirmation.

## Verification Plan

- Run the UI detector on every HTML/CSS/React file touched.
- Triage detector findings through [detector-notices](../../design/ui/detector-notices.md);
  do not rewrite ratified design choices solely to quiet advisory output.
- Run accessibility checks against Chat, Admin, and mobile sheet states.
- Test escaped rendering with malicious case text, malicious model output, and malicious entity labels.
- Test responsive behavior at 1440p laptop, constrained desktop window, Surface landscape,
  Surface portrait, and phone widths.
- Test zero-egress posture: no remote fonts, no external images, no external scripts, CSP blocks remote loads.
- Test action safety: destructive actions recover; outbound/mutating actions cannot execute without confirmation.

## Notes & Links

- Design layers: [components](../../design/ui/components.md), [layout](../../design/ui/layout.md),
  [enrichment interaction](../../design/ux/enrichment-ui-interaction.md).
- Security: [threat model](../../security/threat-model.md),
  [trust boundary](../../security/trust-boundary.md),
  [content security](../../security/content-security.md),
  [ADR-0015](../../adr/0015-llm-capability-contract.md).
- Backlog: [UI shell critique backlog](ui-shell-backlog.md).

# UI shell — critique backlog

**Status**: open (build-time)
**Source**: dual-agent impeccable critique of [`../../design/ui/shell-prototype.html`](../../design/ui/shell-prototype.html), 2026-07-25; follow-up critique review, 2026-07-25.
**Design health at capture**: 25/40 ("Fair") — strong as a tool; gaps in destructive-action safety, system-status/error states, and keyboard efficiency.

These are **product-behavior items for the real two-surface app**, not design-system spec
changes. The design system (Layers 1–6) is settled; the prototype deliberately mocks static
content. Approved follow-up items were promoted into
[`components.md`](../../design/ui/components.md) and
[`ui-build-contracts.md`](ui-build-contracts.md). Detector findings are triaged through
[`detector-notices.md`](../../design/ui/detector-notices.md); intentional push-layout motion,
the minor-third type scale, token-heavy em-dash counts, and specimen-only single-font pages are
not cleanup work by themselves. The shell prototype's data rendering no longer uses data-driven
`innerHTML`.

## P1 — before release

- **Destructive action guard.** ✅ _Done (2026-07-31)._ Deleting a conversation now shows an
  **undo toast** (`role="status"`, keyboard-reachable Undo/Dismiss, 6s window, reduced-motion +
  coarse-target safe); Undo restores it at its original position. Contracted in
  [`components.md`](../../design/ui/components.md#8-action-safety).
- **Screen-reader parity.** ✅ _Done (2026-07-31)._ Thread has `role="log"` / `aria-live="polite"`;
  the disclosure panel and the pinned popout are each a `role="region"` with `aria-labelledby` and
  move focus to their heading on open. Contracted in
  [`components.md`](../../design/ui/components.md#10-accessibility-acceptance-criteria).
- **Escape to dismiss.** ✅ _Done (2026-07-31)._ Escape closes the right panel, then the pinned
  popout. Contracted in
  [`components.md`](../../design/ui/components.md#10-accessibility-acceptance-criteria).
- **Entity non-color cue.** ✅ _Done._ In-body entity links carry a dotted underline
  (`border-bottom: 1px dotted currentColor`) + weight, not colour alone. Contracted in
  [`components.md`](../../design/ui/components.md#10-accessibility-acceptance-criteria).
- **Security posture states.** _Chat portion done (2026-07-31); Admin portion deferred._ Per
  [`components.md §7`](../../design/ui/components.md#7-security-and-trust-states), only **"Unsafe
  operation blocked"** lives on the **Chat** surface, and it is first-class: a blocked answer-card
  (warn-tinted border), a status chip (what/why), a `.safe-action` manual-path line, announced via
  the `role="log"` thread. The remaining states — **Admin locked / Chat-blocked-from-Admin / session
  expired / network-zone banner / zero-egress row / policy-floor locked** — are all **Admin-surface**
  in the contract and cannot be built until the Admin surface exists; they move to the Admin build,
  not this backlog.

## P2 — soon

- **Keyboard-efficiency layer** (power-user persona): `Cmd/Ctrl+K` new/search, a shortcut to
  toggle history, a key to focus the composer, arrow-key navigation of the conversation list.
- **System status & states.** Pending/"thinking" indicator on send; retrieval-failure,
  empty-thread, and the grounded-refusal states rendered (the answer-card refusal state exists in
  the component sheet; wire it to real retrieval outcomes). Expanded in
  [`components.md`](../../design/ui/components.md#9-system-status-and-failure-states).
- **Responsive secondary surfaces.** Constrained desktop/tablet widths keep side panes beside
  chat, but opening one secondary context closes/replaces the prior active one; phones use
  one full-screen sheet. Contracted
  in [`layout.md`](../../design/ui/layout.md#responsive--driven-by-the-real-device-fleet) and
  [`enrichment-ui-interaction.md`](../../design/ux/enrichment-ui-interaction.md#7-responsive-panel-model).
- **Build contract matrix.** Implement against the component/state/security/a11y contracts in
  [`ui-build-contracts.md`](ui-build-contracts.md), not only the static prototypes.

## Requested features (to build)

Specced in [components.md](../../design/ui/components.md) (§2, §4); no prototype yet.

- **Copy response** — a Copy action on every answer that copies the response text.
- **Edit last prompt + response versions** — edit the most recent prompt via a pencil action on
  the user bubble or **↑** in the empty composer; re-sending replaces the visible answer with the
  regenerated one, the superseded answer is retained and reachable via a **`‹ 1/2 ›`** version
  switcher (no response lost).

## P3 — polish

- **Type scale.** Collapse genuinely arbitrary half-pixel one-offs during React implementation.
  Do not flatten the ratified minor-third scale just to satisfy `flat-type-hierarchy`.
- **Repeated sender label.** Collapse the "PATRONUS" eyebrow on runs of consecutive same-sender
  cards.
- **Self-host IBM Plex.** Prototypes fetch Google Fonts over the network, which contradicts the
  local/private posture; production self-hosts (already noted in [typography.md](../../design/ui/typography.md#2-self-hosting-production)).
- **Pinned-state affordance.** The pin/popout button doesn't reflect an active pinned state.
- **Semantics.** Conversation rows are focusable `div`s; use real button/listitem semantics.
- **Prototype-only shortcuts.** Static specimens may use trusted SVG insertion, but production
  must render untrusted model/corpus text through escaped text or validated structured fields.

## Deferred

- **Full Admin IA.** Corpus health, source sync jobs, Salesforce scrape/session handling,
  guardrail policy, evals, audit logs, network posture, model status, and retention/PII review
  will be designed after the security posture work is complete.

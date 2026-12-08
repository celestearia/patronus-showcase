# UI Design System — Layer 1: Theming

**Status**: ACCEPTED (2026-07-25)
**Relates to**: [ADR-0013](../architecture/two-surface-frontend.md) (two-surface frontend), [enrichment UI](../ux/enrichment-ui-interaction.md)
**Register**: product UI (design serves the task — earned familiarity, the tool disappears)

The foundation the later layers plug into: [palette](palette.md) · typography · motion.

## The scene (why, not taste)

> An FSE at a customer's open instrument, glancing at a laptop between diagnostic
> steps — sometimes under harsh lab fluorescents, sometimes a dim server room, sometimes
> bright daylight by a window — needing to read a fix and act fast, without eye strain
> across a two-hour service call.

This forces **variable ambient light** (light *and* dark must both be excellent) and
**calm legibility under pressure** (the assistant is composed; the UI never adds stress).

## 1. Theme modes — both, dark is the signature

- **Dark + light, both first-class.** Dark carries the "tech-savvy robo-butler" identity
  (calm, low-glow, precise); light is its equally-crafted daylight sibling for the field.
- **System-preference by default, manual toggle.** `data-theme="dark|light"` stamped on
  the root element (the mechanism the prototypes already use); `@media (prefers-color-scheme)`
  as the default signal, the toggle wins when set.
- Not dark-only: bright field conditions demand a real light theme.

## 2. Token architecture — three tiers, OKLCH

Components consume **only semantic tokens**; a theme is just remapping semantics → primitives.

- **Primitives** — raw ramps in OKLCH (neutral, accent, spacing, radii). Never used directly.
- **Semantic** — role tokens: `--bg`, `--surface`, `--surface-raised`, `--overlay`,
  `--text`, `--text-muted`, `--border`, `--accent`, `--accent-fg`, and the full **state
  vocabulary** `--focus --hover --selected --danger --warn --ok --info`.
- **Component** — only where a component genuinely needs its own token.

Implemented as CSS custom properties on `:root` with `[data-theme="dark"]` /
`[data-theme="light"]` overrides.

## 3. Surface strategy — one language, two sign-posted rooms

Chat and Admin share the **entire** token system, typography, and motion — consistency is
trust. Admin is differentiated **systematically, never as a separate theme**:

- a distinct **operator accent hue** (Chat accent vs Admin accent),
- **denser** layout (more rows/labels per screen), and
- a persistent **operator chrome marker**.

Enough to *feel* the privileged/controlled surface (reinforcing the ADR-0013 security
boundary) without fragmenting the design language.

## 4. Elevation — the spatial-disclosure foundation

The entity-driven panel disclosure ("chat docks aside, panel opens") needs a real
elevation model. Dark UIs elevate with **lighter surfaces + hairline borders**, not heavy
shadows:

`--bg` (canvas) → `--surface` (cards, sidebars) → `--surface-raised` (the opened panel) →
`--overlay` (dialogs/menus). Each step is a small background lift + a 1px border; shadows
are used sparingly and softly, mostly in light mode.

A **glass frame** sits between the ambient canvas and the solid surfaces: the app chrome
(top bar, gutters, margins) is a translucent, refracting material, while every reading
surface stays solid so text never lands on glass. Full material tier list, tokens, and the
mandatory reduced-transparency fallback are in [Layer 5 — layout & material](layout.md#3-elevation--material-tiers).

## Density

Product-appropriate: comfortable-but-efficient for Chat (an FSE reads and acts), a notch
**denser** for Admin (operators scan many records). A shared spacing scale, applied at two
densities via a root modifier.

## Not in this layer

Actual color values → [palette](palette.md). Type families/scale → typography. Timings/curves
→ motion. This layer fixes only the *architecture, modes, surface strategy, and elevation*.

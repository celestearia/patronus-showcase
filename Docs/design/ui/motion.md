# UI Design System — Layer 4: Motion

**Status**: ACCEPTED (2026-07-25)
**Builds on**: [Layer 1 — Theming](theming.md), [Layer 2 — Palette](palette.md), [Layer 3 — Typography](typography.md)
**Realises**: [enrichment UI — spatial disclosure](../ux/enrichment-ui-interaction.md)
**Register**: product UI (motion serves the task — orient, never entertain)
**Prototype**: [`motion-prototype.html`](motion-prototype.html) — the interactive disclosure that was reviewed and approved.

## Principle — quick, precise, never glitchy

The butler moves like a technician's hands: fast, deliberate, done. Motion earns its place by
explaining *where things came from and went* (the panel was under the chat all along), never as
decoration. One easing curve, a small set of durations, no bounce.

## 1. Tokens

| Token | Value | Used for |
| :-- | :-- | :-- |
| `--ease-out` | `cubic-bezier(0.16, 1, 0.3, 1)` | **the only curve** — expo-out: quick start, soft settle, no overshoot |
| `--dur-quick` | `140ms` | hovers, chips, small state changes |
| `--dur-base` | `200ms` | most UI transitions (panel content, offer fade) |
| `--dur-panel` | `300ms` | the spatial-disclosure beat (chat dock, panel travel) |
| `--stagger` | `45ms` | per-item step in a staggered list |

No `ease-in-out`, no `linear` (except reduced-motion crossfade), no bounce/elastic. Easing-in
delays feedback; bounce reads as playful, wrong for an instrument.

## 2. Signature disclosure — three beats

Clicking an entity in the answer (a serial, case, part) discloses a supporting panel. Auxiliary
panes are **physically modelled as sitting under the chat**: they pre-exist under the chat's
left/right edges, clipped by the chat surface above them; disclosure moves the chat aside and
reveals the pane already waiting underneath.

| Beat | What moves | Timing |
| :-- | :-- | :-- |
| **1 — dock** | Chat moves away from the invoked edge; an edge shadow grows so it reads *above* the auxiliary pane | `--dur-panel`, `--ease-out`, t=0 |
| **2 — reveal** | The pane fades and settles from a small under-chat tuck (`±28px`) to a fully visible side position; it never enters from outside the frame | `--dur-panel` / opacity `--dur-base`, delay `110ms` |
| **3 — offers** | Enrichment offers stagger in (see §3) | delay `170ms + i·45ms` |

Close reverses the sequence: offers drop, panel tucks back under, chat expands to fill.

**Layout ratio is part of the motion — chat : panel = 65 : 35.** The chat is the main screen;
the panel is an *aside* carrying additional, supporting context. The chat must stay visibly
dominant as it docks; the panel never exceeds 35%. The auxiliary pane may begin under the
chat during motion, but must finish fully visible beside it with a small `10px` resting
gap between the two panel surfaces.

## 3. Offer entrance — staggered

Enrichment offers reveal with a **staggered rise**: each card `opacity 0→1`, `translateY(8px)→0`,
stepped `45ms` apart, beginning `170ms` after the panel starts (so content leads, offers follow).
The stagger says "here are a few things, in order of usefulness" — the ranked, offered-not-dumped
posture from the enrichment design. Cap the visible cascade at the ≤3 offers that design already
mandates, so the tail never drags.

Crossfade (uniform fade, no travel) is retained as the **reduced-motion** form of the same reveal,
not a general alternative.

## 4. Micro-interactions

- **Hover / press** (entity highlight, buttons, segmented controls, close): `--dur-quick`,
  `--ease-out`, opacity/background/color only.
- **Never** animate `width`/`height`/`top`/`left` for micro-interactions (layout thrash). The
  disclosure's column animation is the single, deliberate exception.
- Reveal animations **enhance an already-visible default** — content is never gated behind a
  transition class (transitions pause on hidden tabs/headless renders and would ship blank).

## 5. Reduced motion — required

Honoured two ways: the OS `@media (prefers-reduced-motion: reduce)` **and** an in-app toggle.
Both collapse every transform-based move to a **120ms linear crossfade**: the chat/panel swap
still happens (the information still discloses) but with no travel, no stagger, no shadow sweep.
Motion is an enhancement of a layout that already works without it.

## Not in this layer

Component-specific choreography (toasts, tooltips, loading/skeleton states) is declared with its
component, reusing these tokens — never a new curve or ad-hoc duration.

# UI Design System — Layer 5: Spacing, layout & material

**Status**: ACCEPTED (2026-07-25)
**Builds on**: [Layer 1 — Theming](theming.md), [Layer 2 — Palette](palette.md), [Layer 3 — Typography](typography.md), [Layer 4 — Motion](motion.md)
**Register**: product UI (structure serves the task — scannable, dense where it counts)
**Specimens**: [`layout-specimen.html`](layout-specimen.html) (tokens) · [`glass-prototype.html`](glass-prototype.html) (the glass frame)

The last token layer. Everything Layer 6 (components) is built from.

## 1. Spacing scale

4px base, geometric (not linear) so layouts have rhythm. **Layout spacing** (gaps between
components and sections) uses these steps; **component padding** may use the 2px sub-grid
(6, 10) for the tighter density.

| Token | px | | Token | px |
| :-- | --: | :-- | :-- | --: |
| `--sp-1` | 2 | | `--sp-6` | 20 |
| `--sp-2` | 4 | | `--sp-7` | 24 |
| `--sp-3` | 8 | | `--sp-8` | 32 |
| `--sp-4` | 12 | | `--sp-9` | 40 |
| `--sp-5` | 16 | | `--sp-10` | 48 |
| | | | `--sp-12` | 64 |

## 2. Radii

| Token | px | Used for |
| :-- | --: | :-- |
| `--radius-xs` | 6 | small chips |
| `--radius-sm` | 8 | buttons, inputs, controls |
| `--radius-md` | 10 | list / offer rows |
| `--radius-lg` | 12 | cards |
| `--radius-xl` | 14–16 | panes (chat, panel), stage |
| `--radius-pill` | 999 | chips, toggles |

## 3. Elevation & material tiers

Five tiers, back to front. The glass **frame** is the app chrome; every reading surface is
**solid** and sits above it (glass never carries text — see §4).

`canvas` (ambient gradient field) → **`glass frame`** (chrome: top bar, gutters,
margins) → `--surface` (solid panes: chat, cards, sidebars) → `--surface-raised` (the panel) →
`--overlay` (dialogs, menus). Each solid step is a small bg lift + 1px hairline; shadows stay
soft and sparing (mostly light mode). Panes float on the glass with a soft drop shadow.

## 4. The glass frame material

A committed signature material, used **only for chrome** — the frame around and between the
solid panes. It refracts a pure-palette ambient color field behind it.

| Token | Value | Note |
| :-- | :-- | :-- |
| `--glass-blur` | `26px` | backdrop blur |
| `--frame-tint` | `color-mix(in oklch, var(--bg) 62%, transparent)` | dark tint over the color field |
| `--glass-edge` | `color-mix(in oklch, white 14%, transparent)` | 1px hairline on glass |
| `--glass-specular` | `inset 0 1px 0 color-mix(in oklch, white 18%, transparent)` | top light lip |
| backdrop | `backdrop-filter: blur(var(--glass-blur)) saturate(1.6) brightness(1.06)` | frost |
| refraction | SVG `#glassRefract`: `feTurbulence` (fractalNoise, baseFrequency 0.006 0.011) → `feDisplacementMap` scale 16 | lensing distortion |
| ambient field | radial palette gradients (navy 263°, azure 242/250°, cyan 216°, indigo 285°), no text/grid | what the glass bends |

**Rules that keep it a signature, not slop:**
- **Glass never touches a reading surface.** Panes are solid `--surface`; text always sits on
  opaque color at the Layer 2 contrast floor (≥4.5:1). This is the whole reason the material is
  safe here.
- **`prefers-reduced-transparency: reduce` is mandatory** — frame goes solid `--bg`, blur and
  refraction off. Also exposed as a manual toggle (accessibility + bright GMP-lab legibility).
- **Refraction degrades gracefully** — the SVG displacement renders in Chromium; where `url()`
  in `backdrop-filter` is unsupported, the frost blur still carries the effect.

## 5. Z-index ladder

Semantic names, never arbitrary 999/9999.

`--z-panel 1` → `--z-chat 2` → `--z-sticky 100` → `--z-dropdown 200` → `--z-overlay 300` →
`--z-modal 400` → `--z-toast 500` → `--z-tooltip 600`.

## 6. Density — one scale, two rooms

Layer 1 promised two densities; these are the values (tuned tight per FSE feedback). Font sizes
follow Layer 3 (Chat 15 / Admin 14); only spacing shifts, via a `[data-density]` root modifier.

| Semantic token | Chat · comfortable | Admin · dense |
| :-- | --: | --: |
| `--pad-card` | 16 | 10 |
| `--pad-row` | 10 | 6 |
| `--gap-stack` | 10 | 6 |

## 7. Layout grid

- **Disclosure split — chat : panel = 65 : 35** (locked in Layer 4). Chat is the main screen;
  the panel is a supporting aside and never exceeds 35%. The panel starts from a slight
  under-chat tuck while moving, then rests fully visible beside the chat with a restrained
  `10px` gap between panel surfaces.
- **Screen gutter** — comfortable `24px`, dense `16px`.
- **Content max-width** — Chat stage `1120px`; Admin tables `1440px`.
- **Prose measure** — 65–75ch (Layer 3).

### Responsive — driven by the real device fleet

FSE devices: Windows laptops at roughly 1440p, Surface tablets in landscape and portrait,
and mobile phones. The app is professional work software: density is allowed, but the
panel model must never create two competing secondary contexts on narrow screens.

- **≥ 1360px** (full-width Windows laptop, wide Surface landscape) — history, chat, and
  disclosure may coexist. The chat stays dominant and the disclosure panel remains an aside.
- **768–1359px** (snapped / non-full-screen Windows window, compact Surface landscape,
  Surface portrait) — side reveal still comes from under the chat, but side panes are
  **mutually exclusive**: opening history closes disclosure, and opening disclosure closes
  history.
- **< 768px** (phone) — one full-screen sheet at a time, with a visible title, close action,
  and breadcrumb/back affordance. No side-by-side panels and no under-chat pile-up.
- **Touch / pen** (`pointer: coarse`) — interactive targets ≥ **44px** (Surface + phone).

## Not in this layer

Component structure and choreography (buttons, inputs, the answer card, offer rows, the panel,
the Admin table) → Layer 6, built from these tokens. No component invents a new spacing,
radius, or z value.

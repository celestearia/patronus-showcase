# UI Design System — Layer 2: Color palette

**Status**: ACCEPTED (2026-07-25)
**Builds on**: [Layer 1 — Theming](theming.md) (token architecture, surface strategy, elevation)
**Register**: product UI (design serves the task — calm legibility under pressure)
**Preview**: [`palette-preview.html`](palette-preview.html) — open locally to see every token in both themes.

Layer 1 fixed the *architecture*; this layer fixes the *values*. All color is OKLCH.

## 1. Grounding — a fixed set of named anchors, not a generic blue

The Chat surface is the FSE's daily first-party tool, so every hue derives from five named
anchors fixed here, never from a value invented per component:

| Anchor | Hex | OKLCH | Role here |
| :-- | :-- | :-- | :-- |
| Navy (primary) | `#021D66` | `oklch(0.273 0.132 263)` | Brand anchor; light-mode headings, deep chrome |
| Azure (mid) | `#1082C3` | `oklch(0.582 0.135 242)` | **Chat interactive accent** |
| Link blue | `#005FA3` | `oklch(0.477 0.132 249)` | Light-mode Chat accent (needs weight on white) |
| Cyan (pop) | `#54D7F5` | `oklch(0.819 0.120 216)` | Highlight / `info` state / entity pops |
| Pale blue | `#ECF1F4` | `oklch(0.955 0.007 234)` | Light-mode surface tint |

A burnt-orange secondary (`#C25400`) is **reserved** (not in the token set) —
the Admin accent is a cyan-steel operator hue instead (§4).

## 2. Strategy — Restrained

Per the product register: **tinted neutrals + one accent per surface, accent ≤ ~10% of
pixels.** The near-black canvas carries a whisper of the navy anchor hue (260°); color is
spent only where it means something (an action, a selection, a state, a live entity). The
UI is calm; the accent is the signal, not the wallpaper.

## 3. Semantic tokens

Components consume **only** these. A theme remaps semantics → the anchor-derived
primitives; a surface (Chat vs Admin) swaps only the accent trio.

### Dark — signature (neutral hue 260°)

| Token | OKLCH | Note |
| :-- | :-- | :-- |
| `--bg` | `oklch(0.150 0.010 260)` | canvas |
| `--surface` | `oklch(0.185 0.013 260)` | cards, sidebars |
| `--surface-raised` | `oklch(0.225 0.015 260)` | opened panel |
| `--overlay` | `oklch(0.255 0.016 260)` | dialogs, menus |
| `--border` | `oklch(0.320 0.017 260)` | hairline |
| `--text` | `oklch(0.950 0.006 260)` | body |
| `--text-strong` | `oklch(0.980 0.006 250)` | headings |
| `--text-muted` | `oklch(0.700 0.014 260)` | captions, meta |

### Light — field (pale-blue surfaces)

| Token | OKLCH | Note |
| :-- | :-- | :-- |
| `--bg` | `oklch(0.995 0.003 250)` | near-white, faint cool |
| `--surface` | `oklch(0.965 0.008 240)` | pale blue, echoes `#ECF1F4` |
| `--surface-raised` | `oklch(0.945 0.012 240)` | opened panel |
| `--overlay` | `oklch(0.925 0.014 240)` | dialogs, menus |
| `--border` | `oklch(0.880 0.013 240)` | hairline |
| `--text` | `oklch(0.280 0.030 260)` | body |
| `--text-strong` | `oklch(0.270 0.050 262)` | headings — navy anchor `#021D66` |
| `--text-muted` | `oklch(0.480 0.022 255)` | captions, meta |

## 4. Two surfaces, two accents — one language

Chat and Admin share every neutral, state, and elevation token. Only the **accent trio**
differs, marking the privileged operator room (reinforcing the ADR-0013 boundary) without a
second theme. `--accent` fills buttons/toggles; `--accent-fg` is text on that fill;
`--accent-text` is the accent used *as text/links* on a surface (lifted for contrast).

| Token | Chat (dark) | Chat (light) | Admin (dark) | Admin (light) |
| :-- | :-- | :-- | :-- | :-- |
| `--accent` | `oklch(0.640 0.140 245)` | `oklch(0.470 0.130 249)` | `oklch(0.700 0.085 200)` | `oklch(0.520 0.090 205)` |
| `--accent-fg` | `oklch(0.160 0.030 260)` | `oklch(0.990 0.010 250)` | `oklch(0.160 0.020 220)` | `oklch(0.990 0.010 205)` |
| `--accent-text` | `oklch(0.780 0.110 235)` | `oklch(0.450 0.130 250)` | `oklch(0.800 0.075 200)` | `oklch(0.460 0.090 205)` |

**Chat = azure (242–249°). Admin = cyan-steel (200–205°).** The two live in the same
cool-blue family by design (one brand), and are kept legibly apart by **chroma, not hue**:
the Admin steel is deliberately low-chroma (0.085–0.090) so it reads as muted control, while
the Chat azure and the vivid cyan highlight stay saturated. If the two ever blur in use, the
tuning lever is Admin chroma (↓ toward 0.06) or hue (→ 195°), never a new theme.

## 5. State vocabulary

Shared across both surfaces and themes. `info` **is** the cyan pop anchor — in a blue-brand
UI a separate info-blue would be redundant, so the brand highlight carries it.

| State | Dark | Light | Hue |
| :-- | :-- | :-- | :-- |
| `--danger` | `oklch(0.680 0.170 25)` | `oklch(0.530 0.200 25)` | red 25° |
| `--warn` | `oklch(0.800 0.130 80)` | `oklch(0.620 0.140 75)` | amber 75–80° |
| `--ok` | `oklch(0.740 0.130 150)` | `oklch(0.520 0.150 150)` | green 150° |
| `--info` | `oklch(0.800 0.110 216)` | `oklch(0.500 0.130 235)` | cyan 216° / blue 235° |

On light backgrounds, amber is used as a **chip fill with darker text** (`warn-text`
`oklch(0.50 0.13 70)`), never as body text — yellow can't hit 4.5:1 as text on white.

## 6. Contrast — verified WCAG AA

Every text/fill pair below was computed (OKLCH → sRGB → WCAG) for the §3–§5 token values; all
clear the 4.5:1 AA body-text bar (tightest 5.15:1).

> **Shipped light theme ("sunlight") — re-verified 2026-09-06.** The implemented light mode is a
> *glare-grade* re-tune of the §3 light column (a faint pale-blue canvas, near-white card
> surfaces, navy `--text-strong`, azure accent) with contrast **higher** than this table — measured
> live on the running app: body **18:1**, muted **~6:1**, accent-as-text **9:1**, states 5.7–6.9:1.
> The Admin operator trio (§4) is now overridden for light as well; before that it fell back to the
> dark cyan-steel and the always-visible Admin badge rendered at **~1.6:1** (fixed). The table below
> remains accurate for the dark column and for the §3 light *reference* values.

> **Dark theme re-verified 2026-10-03**, all eight text tokens × all four surfaces:
> `Docs/evidence/2026-10-03-dark-palette-contrast-audit.md`.
> The §6 table below is **confirmed** — "dark muted / surface 7.0" measured 6.98:1 — and nothing in the
> palette was changed. The audit exists because a separate harness reported `--text-muted` at 2.88:1 and
> recommended brightening it; that harness was double-linearising sRGB, and this table was the number it
> contradicted. **Check a new colour-math harness against this table before trusting it**, and anchor it on
> a mid grey: `oklch(0.5999 0 0)` must be `rgb(128,128,128)`.
>
> The audit did find one real failure, in a component rather than the palette: an element that tinted its own
> background with 10% of `--text-muted`, the colour of its own text, so the pair sat at 4.37:1 and no token
> value could rescue it. **Never tint a surface with the text colour that will sit on it.**

| Pair | Ratio | | Pair | Ratio |
| :-- | --: | :-- | :-- | --: |
| Dark body / surface | 16.1 | | Light body / surface | 13.2 |
| Dark muted / surface | 7.0 | | Light muted / surface | 5.9 |
| Dark Chat-text / surface | 9.5 | | Light Chat-text / surface | 6.7 |
| Dark Admin-text / surface | 10.3 | | Light Admin-text / surface | 6.1 |
| Dark Chat-btn fg / accent | 5.8 | | Light Chat-btn fg / accent | 6.6 |
| Dark Admin-btn fg / accent | 7.5 | | Light Admin-btn fg / accent | 5.2 |
| Dark info / surface | 10.3 | | Light info / surface | 5.2 |

## Not in this layer

Type families and scale → Layer 3 (typography). Timings and curves → Layer 4 (motion).
Component tokens (only where a component genuinely needs one) are declared with the component,
mapping to these semantics — never new raw values.

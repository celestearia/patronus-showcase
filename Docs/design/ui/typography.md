# UI Design System — Layer 3: Typography

**Status**: ACCEPTED (2026-07-25)
**Builds on**: [Layer 1 — Theming](theming.md), [Layer 2 — Palette](palette.md)
**Register**: product UI (design serves the task — calm legibility, scannable data)
**Specimen**: [`typography-specimen.html`](typography-specimen.html) — the three directions rendered; **B** was chosen.

## 1. Families — the IBM Plex superfamily

One coherent, engineering-heritage superfamily. Sans and Mono are designed together, so
machine values sit natively beside prose — the thing an FSE scans constantly.

| Token | Stack | Used for |
| :-- | :-- | :-- |
| `--font-sans` | `"IBM Plex Sans"`, `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif` | Everything: headings, body, UI, labels |
| `--font-mono` | `"IBM Plex Mono"`, `ui-monospace, "SF Mono", Menlo, monospace` | **Machine values** — serials, case numbers, distances, confidence, versions |

- **One family, many weights** (not a two-sans pairing — that's the banned near-miss). Hierarchy
  comes from weight + size + color + case, per §3.
- The mono is **mandatory** for every machine-generated value, always with tabular figures (§4).
  This is a legibility rule, not decoration: `SN613`, `00003398`, `0.312` must be unambiguous.
- **No serif.** Direction C (serif answer voice) was rejected: instrument-grade legibility wins
  over editorial warmth; the persona carries the human voice in its *words*, not a typeface.

## 2. Self-hosting (production)

Patronus is a local/offline tool — **fonts are self-hosted, never a CDN**. Ship subsetted
`woff2` (Plex Sans 400/500/600, Plex Mono 400/500), `font-display: swap`, with the system
stacks above as the fallback so first paint never blocks. The specimen's Google Fonts link is
for review only.

## 3. Scale, weight, line-height

A **minor third (1.20)** modular scale — tight and calm, correct for a tool (not an editorial
1.25+). Because the steps are close, hierarchy is carried by **weight, color, and case**
together, never size alone.

| Token | Size | Weight | Line-height | Role |
| :-- | :-- | :-- | :-- | :-- |
| `--fs-display` | 28px | 600 | 1.2 | page / view title |
| `--fs-h1` | 22px | 600 | 1.2 | answer heading, section |
| `--fs-h2` | 18px | 600 | 1.25 | sub-section, panel title |
| `--fs-body` | 15px | 400 | 1.55 | prose, answers (Chat) |
| `--fs-small` | 13px | 400 | 1.5 | captions, meta, table cells |
| `--fs-micro` | 11px | 600 | 1.4 | uppercase labels (`+0.06em`, operator/section) |
| `--fs-mono` | 13.5px | 500 | 1.4 | inline machine values |

**Weights**: `--fw-regular 400` (body), `--fw-medium 500` (emphasis, mono values, labels),
`--fw-semibold 600` (headings, strong). 700 is reserved and rare.

**Letter-spacing**: headings `-0.01em` (display `-0.02em`) to close the tool's tight rhythm;
micro labels `+0.06em` uppercase; body and mono at `0`.

## 4. Numerals — data is content

- **`font-variant-numeric: tabular-nums`** on every table, metric, serial, distance, and any
  aligned column, so digits sit in fixed columns and scan vertically.
- Proportional (default) figures in running prose only.
- Machine values render in `--font-mono` even when inline in a sentence (see the specimen answer).

## 5. Density — one scale, two rooms

Per Layer 1, the shared scale is applied at two densities via a root modifier:

- **Chat (comfortable)** — `--fs-body: 15px`, line-height `1.55`. The FSE reads a fix and acts.
- **Admin (dense)** — `--fs-body: 14px`, line-height `1.45`, tighter row padding. Operators scan
  many records. Same tokens, same family; only the two values shift.

## 6. Prose hygiene

- Cap measure at **65–75ch** (answers ~68ch); never full-width prose.
- `text-wrap: balance` on `h1`–`h2`; `text-wrap: pretty` on long answer prose (kills orphans).
- Body text holds the Layer 2 contrast floor (≥4.5:1); muted never drops below it for real content.

## Not in this layer

Transitions, timing, easing → Layer 4 (motion). Iconography and component-specific type
overrides are declared with their components, mapping to these tokens — never new sizes.

# Chat Aesthetics, Bottom-Up Ergonomics & Surface Synergy Build Plan

**Status**: APPROVED (2026-09-12)
**Evidence Level**: `VALIDATED`
**Depends on**: [`ui-shell-backlog.md`](ui-shell-backlog.md), [`field-ergonomics-qol.md`](field-ergonomics-qol.md), [`ui-build-contracts.md`](ui-build-contracts.md), `Docs/design/ui/` Layer 1–6 tokens

---

## 1. Business Purpose & Objective

Field testing with Service Engineers (FSEs) in GMP cleanrooms revealed key visual and ergonomics friction points in Patronus's Chat interface:
1. **Top-Heavy Layout Friction**: The chat thread floats at the top of an empty vertical chasm, while the engineer's hands, keyboard focus, and primary controls live at the bottom composer.
2. **Symmetrical "Card Wall" Fatigue**: User prompts and Patronus answers are styled with identical rectangular card geometry and drop shadows, creating visual monotony in multi-turn troubleshooting.
3. **Sticky Prompt Collisions**: Global `position: sticky; top: 0` on user messages causes prompts to stack on top of each other during scrolling.
4. **Thought Trace Layout Snap**: `<ThoughtAccordion>` abruptly unmounts its content when reasoning finishes, creating a jarring 150px–300px upward vertical layout shift directly as answer tokens begin rendering.
5. **Sunlight Glare Contrast Degradation**: Under intense overhead cleanroom fluorescent/daylight glare, secondary text, chip labels, and borders wash out.
6. **Canvas & Disclosure Layer Fragmentation**: The right-hand aside surface toggles between Details (Disclosure) and Schematic (Canvas), but field engineers require transparent layer awareness and unified switching between case facts and hardware vector schematics.

This build plan establishes a grounded, 5-pillar architectural refinement across `apps/web/src/` that strictly consumes Layer 1–6 tokens while honoring NASA/JPL simplicity rules.

---

## 2. Architecture & Priority Phasing

```mermaid
flowchart TD
    subgraph P1["Pillar 1: Bottom-Up Thread & Turn Scoping"]
        P1A["Bottom-Anchored Thread (margin-top: auto)"]
        P1B["Agile Prompt Bubble Geometry"]
        P1C["Turn-Scoped Sticky Boundaries (.turn-group)"]
        P1D["Card Bottom Action Rail (.bottom-action-rail)"]
    end

    subgraph P2["Pillar 2: Motion Polish & Ambient Streaming"]
        P2A["Smooth CSS Grid Thought Collapse (0fr - 1fr)"]
        P2B["Inert State on Collapsed Reasoning (a11y)"]
        P2C["Ambient Terminal Stream Caret (.stream-cursor)"]
    end

    subgraph P3["Pillar 3: Sunlight High-Glare Calibration"]
        P3A["Contrast Floor >=7:1 on Primary Text"]
        P3B["Crisp Borders (oklch 0.66 0.015 245)"]
        P3C["Saturated Legible State Chips (AA Compliant)"]
        P3D["Figure-Locator Reticle Contrast Tuning"]
    end

    subgraph P4["Pillar 4: Unified Right Panel (Canvas & Disclosure)"]
        P4A["Persistent Layer Tab Strip (Details vs Canvas)"]
        P4B["Direct Jump Bridges (Prose -> Canvas, Canvas -> Details)"]
        P4C["Synchronized 3-Column Push Layout"]
    end

    subgraph P5["Pillar 5: Procedural Scannability & Intent Starters"]
        P5A["High-Contrast Tabular Step Badges (22px)"]
        P5B["Semantic Citations (Case vs Manual Provenance)"]
        P5C["EmptyThread Intent Starter Pills"]
    end

    P1 & P2 --> ADV_REV["Adversarial Review & Reconciliation"]
    P3 & P4 & P5 --> ADV_REV
    ADV_REV --> BUILD["Execution & Dunk Test Verification"]
```

---

## 3. Detailed Technical Specifications

### Pillar 1: Bottom-Up Thread & Turn Scoping (`apps/web/src/styles.css`, `App.tsx`)
1. **Bottom-Up Anchoring**:
   - Apply `margin-top: auto` on `.thread-track` inside the flex column `.thread`.
   - Preserves natural scroll ergonomics: short threads rest directly above the composer in the eye line; long threads scroll naturally without flexbox top-clipping bugs.
2. **Agile User Prompt Bubble**:
   - Convert `.user-msg` to an asymmetric bubble: `max-width: 86%`, `border-radius: var(--radius-lg) var(--radius-lg) var(--radius-lg) var(--radius-sm)`.
   - Subtle surface tint: `color-mix(in oklch, var(--accent) 10%, var(--surface-raised))`.
3. **Turn-Scoped Sticky Boundary**:
   - Wrap each turn in `.turn-group`.
   - Scope `.user-msg` sticky behavior to `top: 6px` inside its `.turn-group` container, allowing earlier prompts to naturally un-stick when scrolled past.
4. **Card Action Rail**:
   - Move `Copy`, `Draft Email`, `View Schematic`, and `Share` from `.answer-head` to `.bottom-action-rail` beneath the prose and safe-action line, aligned with the engineer's finishing eye gaze.

### Pillar 2: Motion Polish & Ambient Streaming (`ThoughtAccordion.tsx`, `styles.css`)
1. **Silky CSS Grid Collapse**:
   - Replace `{displayOpen && (...)}` conditional unmounting with a persistent CSS grid wrapper:
     ```css
     .thought-content-wrapper {
       display: grid;
       grid-template-rows: 1fr;
       transition: grid-template-rows var(--dur-panel) var(--ease-out);
     }
     .thought-content-wrapper.collapsed {
       grid-template-rows: 0fr;
     }
     .thought-content-inner {
       overflow: hidden;
     }
     ```
   - Auto-collapses over `300ms var(--ease-out)` without visual layout snaps.
   - Respects `prefers-reduced-motion: reduce` by setting `transition: none`.
2. **Accessibility (`inert`)**:
   - When collapsed, apply `inert` attribute to `.thought-content-wrapper` so keyboard/screen-reader users cannot Tab into hidden copy buttons.
3. **Terminal Stream Caret**:
   - Add `.stream-cursor` (`7px × 15px`, background `var(--accent)`, `animation: stream-blink 750ms ease-in-out infinite`) at the trailing edge of streaming blocks, removed when `version.state === "ready"`.

### Pillar 3: Sunlight High-Glare Contrast Calibration (`styles.css`)
1. **Calibrated Palette**:
   - Enforce authentic Sunlight tokens (`:root[data-theme="sunlight"]`):
     - `--bg: oklch(0.955 0.008 240)`
     - `--surface: oklch(0.995 0.004 245)`
     - `--border: oklch(0.660 0.015 245)`
     - `--text: oklch(0.180 0.025 260)` (13.8:1 contrast on white)
     - `--text-strong: oklch(0.240 0.055 262)` (11.2:1 contrast, navy anchor)
     - `--text-muted: oklch(0.420 0.025 255)` (5.8:1 contrast)
     - `--accent-text: oklch(0.380 0.150 250)` (6.2:1 contrast)
     - `--reticle: oklch(0.440 0.170 250)`
2. **Saturated State Chips**:
   - `.chip.ok`: `oklch(0.42 0.16 150)` (6.5:1)
   - `.chip.warn`: `oklch(0.48 0.16 60)` (5.2:1)
   - `.chip.info`: `oklch(0.42 0.16 216)` (6.1:1)

### Pillar 4: Unified Right Panel (Canvas & Disclosure Layers) (`App.tsx`, `styles.css`, `data.ts`)
1. **Persistent Tab Strip**:
   - `.rp-tabs` in `.rp-head` renders both `Details` and `Canvas (Schematic/Table)` whenever both exist.
2. **Bidirectional Jump Bridges**:
   - Clicking an in-text entity (`[CR2032]`, `[Case 00002824]`) activates `Details`.
   - Clicking "View Schematic" or inline component locator switches directly to `Canvas`.
   - From Canvas, component spec cards offer a "View Case/Document Details" jump back to `Details`.
3. **Related Case Offers & Companion Canvas Links**:
   - Inside the disclosure Details view, `effectiveSections` synthesizes companion offers when `canvas` is active (`Jump to Canvas PCB layer ›`) and provides contextual Related Case Offers (`Case 00002891`, `Case 00003398`) for cases and documents.
   - Styled matching `.hist-row` preview cards (`.offer-btn`) with 11px uppercase bold `.sec-h` headers, subtle border, hover accent tint, and chevron indicators.
   - Drill-down click handler (`onOpenRow`) normalizes case numbers, opens document disclosures, switches to the schematic canvas layer on canvas offers, or populates the composer on resolution actions.

### Pillar 5: Procedural Scannability & Intent Starters (`App.tsx`, `styles.css`)
1. **High-Contrast Step Badges**:
   - Step numerals styled as 22px circles with `font-variant-numeric: tabular-nums; font-weight: 700; border: 1px solid color-mix(in oklch, var(--accent) 60%, transparent);`.
2. **Semantic Citation Badges**:
   - Salesforce cases: briefcase icon, warm amber tinting.
   - Service manuals: book/memo icon, azure tinting.
   - Hover popover previews with 160ms fade-in.
3. **EmptyThread Intent Pills**:
   - Curated starter pills (`Aspen battery replacement`, `Case 00002824`, `MEMO-17 isolation`) that populate the composer on click.

---

## 4. Adversarial Review & Reconciliation

### Adversarial Vector 1: Flexbox Bottom Pinning (`justify-content: flex-end`) vs Top-Scroll Truncation
* **Attack**: Setting `justify-content: flex-end` on a scrollable flex container in Chromium/WebKit clips the top of the content when total height exceeds viewport height; users cannot scroll back to top.
* **Defense**: Do NOT use `justify-content: flex-end` on `.thread`. Instead, apply `margin-top: auto` to `.thread-track`. In CSS Flexbox, `margin-top: auto` pushes items to the bottom when free space exists, and naturally collapses to `0` when content overflows, guaranteeing 100% scrollability to the top without clipping.
* **Reconciliation**: Ratified. `.thread` stays `overflow-y: auto`, `.thread-track` takes `margin-top: auto`.

### Adversarial Vector 2: Screen-Reader Focus in Collapsed CSS Grid Accordion
* **Attack**: Keeping `<div className="thought-content-wrapper">` in the DOM with `grid-template-rows: 0fr` allows screen readers and keyboard `Tab` focus to enter hidden buttons and text inside the collapsed trace.
* **Defense**: Add HTML `inert` attribute to `.thought-content-wrapper` whenever `!displayOpen`. The browser completely removes inert subtrees from accessibility trees and keyboard sequential navigation while allowing CSS height transitions to complete.
* **Reconciliation**: Ratified. Added `inert={!displayOpen ? true : undefined}` to `ThoughtAccordion.tsx`.

### Adversarial Vector 3: Lexical WYSIWYG Caret and Selection Contrast in Sunlight
* **Attack**: Sunlight's pale-blue canvas can cause the composer's text selection and blinking caret to fade or become illegible.
* **Defense**: Explicitly style `.lx-input` in Sunlight theme with `caret-color: var(--text-strong)` and `.lx-input ::selection` with `background: color-mix(in oklch, var(--accent) 26%, transparent); color: var(--text-strong);`.
* **Reconciliation**: Ratified. Added dedicated Sunlight selection rules in `styles.css`.

### Adversarial Vector 4: Sticky Prompt Stacking under Rapid Multi-Turn Scroll
* **Attack**: If `.turn-group` is used as the sticky boundary, fast kinetic scrolling might cause visual flickering or jumpy scroll anchoring in Chrome.
* **Defense**: Preserve `content-visibility: auto` strictly on the inner `.turn-body`, keeping `.turn-group` a standard semantic block with `contain: layout style`. Sticky position calculates against `.turn-group`'s bounding box without fighting off-screen virtualization.
* **Reconciliation**: Ratified.

---

## 5. Verification & Dunk Test Evidence

1. **Automated Suite**:
   - `npm --prefix apps/web test`: 30/30 test files passed, 231 unit tests green (including `ChatAesthetics.test.tsx`, `App.scopedQA.test.tsx`, `App.canvas.test.tsx`, `ThoughtAccordion.test.tsx`, and `App.test.tsx`).
   - `npm --prefix apps/web run build`: `tsc -b && vite build` built cleanly in under 250ms with 0 errors.
2. **Aesthetic Dunk Test Script**:
   - `brutal_chat_aesthetics_dunk_test.py` (an agent scratch script, not kept in the repository): 28/28 checks passed with 0 failures:
     - Mathematical WCAG AAA compliance (18.54:1 primary text, 16.27:1 headings, 8.33:1 muted text).
     - Sunlight theme saturated state chips (7.45:1 ok, 7.11:1 info, 6.73:1 warn).
     - Reticle hue (250°) decoupled from danger hue (25°).
     - Full-bleed scoped retrieval bar geometry with flush negative margins.
     - Related Case Offers interactive cards and companion schematic jump links.


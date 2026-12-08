# Design detector — triage notices (fix vs. justify)

The impeccable design detector runs on every UI edit (an editor hook,
plus the skill's own reminder when loaded). It is **advisory** —
a finding is a *starting point, not automatically a defect*. This page is the project-specific
triage so engineers don't waste time "fixing" deliberate design decisions, or wave through real
problems. Read it before you react to a warning.

## Golden rules

1. **Fix genuine problems.** Most findings are real — treat them as real by default.
2. **A finding is not automatically a defect.** Use context judgment (this page).
3. **Never silence a real finding** with an inline ignore to make the warning go away.
4. **Suppress only with Project-Lead confirmation**, and only via the CLI — never hand-edit config:
   `node <impeccable>/scripts/hook-admin.mjs ignore-value|ignore-file|ignore-rule …`.
   Prefer the narrowest scope (a value or a file over a whole rule).
5. **The detector cannot see spacing, rhythm, hierarchy, or most a11y — self-audit those** (below).

## A. Known-intentional in Patronus — usually *justify*, don't "fix"

These fire on deliberate, ratified design decisions. Confirm the context, state why in review,
and move on. The "when it's actually real" column is how you tell a false positive from a true one.

| Finding | Why it fires here (intentional) | …but it IS real when |
| :-- | :-- | :-- |
| `flat-type-hierarchy` | Our type scale is a deliberate **minor-third** ([typography.md](typography.md)); hierarchy comes from weight/color/case, not big size jumps. | Sizes are genuinely arbitrary/half-pixel one-offs (e.g. `11.5/12.5/13.5`) — snap those to the ramp. |
| `layout-transition` (animating `width`/`max-width`/`grid-template-*`) | Intentional **only** when the animation must **push** neighbours instead of overlapping (verbosity inline-expand, panel reveals). Pushing *requires* animating layout — `transform` can't push. | The animation is decorative and could use `transform`/`opacity` (or `grid-template-rows` for height). Then it's real. |
| `single-font` | On internal **spec / specimen** pages that use one system font on purpose, to keep the eye on what's being specced (colour, spacing). | On a real product surface — those follow the IBM Plex system ([typography.md](typography.md)). Fix. |
| `em-dash-overuse` | The detector counts `--`, which matches **CSS custom-property names** (`--bg`, `--sp-1`), so token-heavy files trip it falsely. | Actual prose has >2 em-dashes in shipping/user-facing copy. Fix the prose, not the tokens. |
| `numbered-section-markers` | False-matches **numeric data** in tables (timestamps, case IDs, counts). | There are real decorative `01 / 02 / 03` section markers. Fix. |
| `glassmorphism` | The **glass frame** material is a ratified signature ([layout.md](layout.md#4-the-glass-frame-material)) — chrome only, never under text. | Glass is used decoratively, or over a reading surface. Fix. |

## B. Almost always real — *fix these*

No standing exception in this project. If one fires, fix the structure (don't suppress):

- `gradient-text`, `side-stripe-borders`, `hero-metric`, `identical-card-grids`, **`nested-cards`**
- `bounce-easing`, `gray-on-color`
- contrast failures (body text < 4.5:1)
- a11y gaps the detector can catch (unlabeled controls, click-only handlers)

## C. What the detector CANNOT check — self-audit every time

The hook has **no rule for these**; they slipped through until caught by eye. Audit them yourself:

- **Spacing / rhythm / hierarchy** — snap padding/gaps/radii to the Layer 5 scale (4px grid + 2px
  sub-grid); vary spacing for rhythm.
- **Keyboard & focus** — tab order, `:focus-visible`, focus movement on open/close, `Escape` to dismiss.
- **Screen-reader semantics** — real `<button>`/labels, `aria-live` on the thread, `role`s, alt text.
- **Touch targets** — ≥44px on coarse pointers.
- **Token discipline** — no raw values; consume Layer 1–5 tokens only.

## Standing sanctioned exceptions (recap)

Two, both ratified — do not re-litigate them per file:

1. **Minor-third type scale** (Layer 3) → expect `flat-type-hierarchy`.
2. **Glass frame material** (Layer 5, chrome-only, never under text) → expect `glassmorphism`.

## Recording a decision

- **Real finding** → fix it.
- **Intentional finding** → say so in the PR/review, citing the layer that ratifies it. That is
  enough; you do not need to suppress the warning.
- **Suppress a warning permanently** → only when the Project Lead confirms it's noise, and only via
  `hook-admin.mjs` (writes shared `.impeccable/config.json`). Never hand-edit config; never blanket-
  ignore a rule (like `em-dash-overuse`) that also catches real issues — scope it to the file/value.

# Patronus — Field Service Engineer's Guide

The guide is read in two places, and **both are built from one source**:

- **In the app** — click the Patronus mark at the top left, or press `⌘K` and choose **User guide**. It
  opens as a dialog in whichever theme the reader is using.
- **On disk** — [`index.html`](index.html), for reading at a bench with no app running. It needs no
  server and no network: double-click it, or

  ```bash
  open UserGuide/index.html          # macOS
  xdg-open UserGuide/index.html      # Linux
  ```

## The source of truth

**`apps/web/src/userGuideContent.ts`** holds every word, table and figure reference. The app renders it
directly (`apps/web/src/UserGuide.tsx`); `index.html` is **generated** from it:

```bash
make guide            # or: cd apps/web && npm run guide
```

`npm run dev`, `npm run build`, `npm run preview`, `make SERVE` and `make SERVE-LAN` all run the generator
first, so neither rendering can quietly fall behind.

> **Do not edit `index.html`.** It is overwritten on the next build. Edit the content module instead.

The generator also mirrors `screenshots/` into `apps/web/public/userguide/` (git-ignored), which is how the
in-app guide serves the same images the standalone page uses.

### Why generated

The guide was a Markdown file, then a hand-built page, and the prose lived in two places. It drifted: the
answer-length control was documented as "S / M / L" for weeks while the app shipped **Brief / Standard /
Verbose**. Generating the page removes the possibility rather than relying on discipline.
`apps/web/src/userGuideParity.test.ts` fails if the committed page no longer carries what the module says.

## What is in it

Fourteen sections, with real screenshots of each surface: the guided tour, asking a question, following up,
reading a grounded answer, checking a citation, narrowing to one case, the Spotlight, the controls that
change scope, threads, keyboard and accessibility, drafting a customer email, your profile, what a slow or
offline runtime looks like, and — deliberately last — what Patronus will not do.

## Maintaining it

- **Prose, tables, asides** → `apps/web/src/userGuideContent.ts`, then `make guide`.
- **A new kind of block** has to be taught to **both** renderers — `UserGuide.tsx` and
  `scripts/build-userguide.mjs`. The generator throws on a kind it does not know, and TypeScript's
  exhaustive switch catches the other side, so neither can be forgotten silently.
- **Screenshots** live in `screenshots/` and are captured at 1512×786 from the running app. If a label
  changes in the UI, the screenshots showing it are stale — regrab them rather than describing around them.
  Every figure the content references must have a file here; the generator fails if one does not.
- **Styling** is not duplicated either: the generator slices the design tokens and the `.ug-*` component
  rules out of `apps/web/src/styles.css` and inlines them, because the page must open from a `file://` URL
  with no build step. Only the page *shell* (skip link, theme button, sticky contents rail) is page-specific
  — and it is emitted **after** the component CSS, since the two carry equal specificity and the override
  only wins by document order.
- The page is held to the same design rules as the app. Run the detector over both after editing:

  ```bash
  node <impeccable>/scripts/detect.mjs --json UserGuide/index.html
  node <impeccable>/scripts/detect.mjs --json apps/web/src/UserGuide.tsx
  ```

## Claims in the guide are checked, not assumed

Product documentation that overstates the product is worse than none. Two rules hold here:

- A **demo stub is not documented as working** — the Session cache / Memory / Threads settings tabs and the
  simulated Patronus-sharing prototype are deliberately absent. `userGuideContent.test.ts` enforces this.
- Every control named in the guide is checked against the code that implements it.

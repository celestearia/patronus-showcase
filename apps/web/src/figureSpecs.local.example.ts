// TEMPLATE for the local, git-ignored figure-spec map. COPY this file to `figureSpecs.local.ts` (which is
// git-ignored) and fill in GROUNDED values read from the local manuals. The real file is never committed, so a
// part number / rating from an Acme service manual stays local — exactly like the corpus itself.
//
// Rules (see figureSpecs.ts + figureRegions.ts):
//   - Key = the FigureRegion `spec` alias (a stable, non-sensitive slug, e.g. "current-sensor").
//   - `value` = the GROUNDED spec, quoted from the cited manual. Never guess a part number/torque.
//   - `source` = the manual it is cited from.
// A region whose alias has no entry here simply renders no spec (its label still shows).

import type { FigureSpec } from "./figureSpecs";

export const FIGURE_SPECS: Record<string, FigureSpec> = {
  // "current-sensor": {
  //   value: "<the grounded manufacturer / part number, quoted from the manual>",
  //   source: "Arbor Current Sensor Replacement (Rev A)",
  // },
};

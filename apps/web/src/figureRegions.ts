// Curated component regions overlaid on REAL manual figures (spike 18 Stage 1 — "make the board real").
//
// A region is a normalized (0..1) box + label, keyed by the figure's image filename. Regions are
// HUMAN-CURATED and grounded — never VLM-predicted: spike 18 Phase 2 measured a chat VLM's boxes at ~0/12
// reticle-usable (canned/oversized/plain-wrong), so the reticle must not depend on model coordinates.
//
// Which figures get curated is driven by the TOP RECURRING SF-case themes (display, board/SBC, CMOS/battery,
// pump, barcode, power, connectors, clock) crossed with the ~227 real repair/troubleshooting figures. The
// lightbox draws a reticle for any figure present here and nothing for the rest, so coverage grows purely by
// adding entries — no runtime/gateway change.
//
// A region carries a grounded component identity (`label`) + its normalized box, and optionally a `spec` ALIAS.
// The alias is a stable key (e.g. "current-sensor") — NEVER a verbatim value. The value + citation resolve from
// a git-ignored local map (figureSpecs.local.ts), the same way a document is referenced by id and its content
// stays in the local corpus. So a part number from an Acme manual is surfaced to the FSE but never committed,
// and it is never fabricated: an alias with no local entry simply renders no spec (the label still shows).
export interface FigureRegion {
  label: string;
  x: number; // left, 0..1 of the figure width
  y: number; // top, 0..1 of the figure height
  w: number; // 0..1
  h: number; // 0..1
  spec?: string; // alias into figureSpecs (value/citation live in the git-ignored local map, never here)
}

export const FIGURE_REGIONS: Record<string, FigureRegion[]> = {
  // Ginkgo System Administration screen — the Time tile (the #1 clock/time-setting target from the SF cases).
  "Attachment_60068_REV11_-_Arbor_Ginkgo_Flow_Electroporation_System_Operating_Manual-pdfimg-046-264.png": [
    { label: "Time", x: 0.72, y: 0.5, w: 0.18, h: 0.27 },
  ],
  // REMOVED 2026-09-19 — a "CMOS battery" box on an SBC-board photo from the Barcode Reader document. Its own
  // note already flagged it UNVERIFIED (the figure's grounded caption describes a heatsink, USB ports and
  // capacitors, never a coin cell), and the vision pass has since classified that image as an SBC board while
  // choosing a real coin-cell photograph — SW3.1_Upgrade_Instructions-pdfimg-007-028.jpg — as the CMOS
  // Battery figure. The box coordinates were drawn for THIS image and cannot be transplanted to that one, so
  // the honest state is no reticle: the lightbox simply draws nothing, and missing beats wrong. A guard in
  // pkg/gorag/schematics_test.go now fails if a label here names a part whose taxonomy figure is elsewhere.
  // Pump assembly — the pump rotor head (SF-case theme "pump/fluidics").
  "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-001-004.jpg": [
    { label: "Pump", x: 0.16, y: 0.23, w: 0.34, h: 0.43 },
  ],
  // Current sensor replacement — the Tamura current-sensor module (SF-case theme "calibration/sensor"). The
  // "current-sensor" spec alias resolves to the grounded manufacturer (figureSpecs.local.ts), cited to the manual.
  "Arbor_Current_Sensor_Replacement_Rev_A-pdfimg-002-025.jpg": [
    { label: "Current sensor", x: 0.37, y: 0.53, w: 0.21, h: 0.34, spec: "current-sensor" },
  ],
};

// A real deployment's regions are keyed by ITS corpus filenames, which name its organisation and products — so
// they live in a git-ignored figureRegions.local.ts (same shape) and are merged over the tracked placeholder
// map above. import.meta.glob returns {} when the file is absent (fresh clone / CI), exactly as figureSpecs.ts
// loads its local map.
const localRegionModules = import.meta.glob<{ FIGURE_REGIONS?: Record<string, FigureRegion[]> }>(
  "./figureRegions.local.ts",
  { eager: true },
);
const LOADED_REGIONS: Record<string, FigureRegion[]> = {
  ...FIGURE_REGIONS,
  ...(Object.values(localRegionModules)[0]?.FIGURE_REGIONS ?? {}),
};

// regionsForFigure returns the curated regions for a figure image, or an empty list when none are curated yet.
export function regionsForFigure(image: string): FigureRegion[] {
  return LOADED_REGIONS[image] ?? [];
}

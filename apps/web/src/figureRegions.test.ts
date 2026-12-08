import { describe, expect, it } from "vitest";
import { FIGURE_REGIONS, regionsForFigure } from "./figureRegions";

describe("figureRegions", () => {
  it("every curated region is labelled, normalized, non-degenerate and in-bounds", () => {
    const entries = Object.entries(FIGURE_REGIONS);
    expect(entries.length).toBeGreaterThan(0);
    for (const [image, regions] of entries) {
      expect(regionsForFigure(image)).toBe(regions);
      expect(regions.length).toBeGreaterThan(0);
      for (const r of regions) {
        // an overlay can't be stranded off the figure or collapse to nothing
        expect(r.label.trim(), image).not.toBe("");
        expect(r.x, image).toBeGreaterThanOrEqual(0);
        expect(r.y, image).toBeGreaterThanOrEqual(0);
        expect(r.w, image).toBeGreaterThan(0);
        expect(r.h, image).toBeGreaterThan(0);
        expect(r.x + r.w, image).toBeLessThanOrEqual(1);
        expect(r.y + r.h, image).toBeLessThanOrEqual(1);
      }
    }
  });

  it("returns an empty list for an uncurated figure (lightbox stays a plain zoomable figure)", () => {
    expect(regionsForFigure("no-such-figure-xyz.png")).toEqual([]);
  });
});

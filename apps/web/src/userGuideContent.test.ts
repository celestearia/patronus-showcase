// Invariants on the guide's single source. These are the things that, if broken, ship a visibly wrong page
// in BOTH renderings — so they are checked once, here, rather than in each renderer's tests.
import { describe, expect, it } from "vitest";
import { guideSections, guideStandfirst, guideTitle, type GuideBlock } from "./userGuideContent";

const allBlocks: GuideBlock[] = guideSections.flatMap((section) => section.blocks);

describe("the guide's content", () => {
  it("has a title and a standfirst", () => {
    expect(guideTitle.trim().length).toBeGreaterThan(10);
    expect(guideStandfirst.trim().length).toBeGreaterThan(80);
  });

  it("gives every section a unique, anchor-safe id", () => {
    const ids = guideSections.map((section) => section.id);
    expect(new Set(ids).size).toBe(ids.length);
    for (const id of ids) {
      // The id is an API: it is a URL fragment on the standalone page and a querySelector target in the
      // app. Anything outside this set breaks one or the other.
      expect(id).toMatch(/^[a-z][a-z0-9-]*$/);
    }
  });

  it("gives every section a nav label, a title and at least one block", () => {
    for (const section of guideSections) {
      expect(section.nav.trim(), section.id).not.toBe("");
      expect(section.title.trim(), section.id).not.toBe("");
      expect(section.blocks.length, section.id).toBeGreaterThan(0);
    }
  });

  it("keeps nav labels short enough for the rail", () => {
    for (const section of guideSections) {
      // The rail is 232px wide at a number plus a label; past ~22 characters it wraps to three lines and
      // the rail stops being scannable.
      expect(section.nav.length, `${section.id}: "${section.nav}"`).toBeLessThanOrEqual(22);
    }
  });

  it("never ships an empty string anywhere a reader would see one", () => {
    for (const block of allBlocks) {
      switch (block.kind) {
        case "prose":
        case "subheading":
          expect(block.text.trim()).not.toBe("");
          break;
        case "list":
        case "examples":
          expect(block.items.length).toBeGreaterThan(0);
          block.items.forEach((item) => expect(item.trim()).not.toBe(""));
          break;
        case "figure":
          expect(block.src.trim()).not.toBe("");
          expect(block.alt.trim()).not.toBe("");
          break;
        case "table":
          expect(block.columns.length).toBeGreaterThan(1);
          expect(block.rows.length).toBeGreaterThan(0);
          break;
        case "aside":
          expect(block.title.trim()).not.toBe("");
          expect(block.text.trim()).not.toBe("");
          break;
        case "keys":
          expect(block.rows.length).toBeGreaterThan(0);
          block.rows.forEach((row) => {
            expect(row.keys.trim()).not.toBe("");
            expect(row.does.trim()).not.toBe("");
          });
          break;
      }
    }
  });

  it("gives every table row exactly as many cells as it has columns", () => {
    // A ragged row does not fail to render — it renders a table with a hole in it, which is worse.
    const tables = allBlocks.filter((block): block is Extract<GuideBlock, { kind: "table" }> => block.kind === "table");
    expect(tables.length).toBeGreaterThan(0);
    for (const table of tables) {
      for (const row of table.rows) {
        expect(row.length, `row "${row[0]}" under columns ${JSON.stringify(table.columns)}`).toBe(
          table.columns.length
        );
      }
    }
  });

  it("describes every figure for a reader who cannot see it", () => {
    const figures = allBlocks.filter((block): block is Extract<GuideBlock, { kind: "figure" }> => block.kind === "figure");
    expect(figures.length).toBeGreaterThan(0);
    for (const figure of figures) {
      expect(figure.src).toMatch(/^screenshots\/[\w.-]+\.(jpg|png)$/);
      // Alt text is the only description a screen reader gets; a caption is rendered for everyone and is
      // not a substitute. Something as short as "A screenshot" is not a description either.
      expect(figure.alt.length, figure.src).toBeGreaterThan(24);
    }
  });

  it("exercises every block kind, so neither renderer has an untested branch", () => {
    const kinds = new Set(allBlocks.map((block) => block.kind));
    expect([...kinds].sort()).toEqual(
      ["aside", "examples", "figure", "keys", "list", "prose", "subheading", "table"]
    );
  });

  it("documents the answer-length control as the app actually labels it", () => {
    // REGRESSION: the guide said "S / M / L" for weeks while the app shipped Brief / Standard / Verbose.
    // That drift is the reason this module exists, so it is pinned here.
    const text = JSON.stringify(guideSections);
    expect(text).toContain("B / S / V");
    expect(text).not.toMatch(/S\s*\/\s*M\s*\/\s*L/);
  });

  it("does not document a demo stub as a working feature", () => {
    // The Session cache / Memory / Threads settings tabs are demo stubs, and Patronus sharing is a
    // simulated prototype. Promising any of them in the guide would be an overclaim.
    const text = JSON.stringify(guideSections).toLowerCase();
    for (const forbidden of ["session cache", "semantic memory", "send a patronus", "share this answer"]) {
      expect(text, `the guide must not promise "${forbidden}"`).not.toContain(forbidden);
    }
  });

  it("keeps 'what it will not do' last", () => {
    // Deliberate ordering: the limits are read after the features, not instead of them.
    expect(guideSections[guideSections.length - 1].id).toBe("limits");
  });
});

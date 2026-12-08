import { describe, expect, it } from "vitest";

import { normalizeStructuredAnswer, normalizeFigures } from "./envelope";
import { serverFigureAnchors } from "./ThreadView";
import type { Figure } from "./types";

function fig(label: string, block?: number): Figure {
  return { label, image: `${label}.jpg`, caption: `caption for ${label}`, ...(block !== undefined ? { block } : {}) };
}

describe("serverFigureAnchors", () => {
  it("places each figure at the block index the gateway chose", () => {
    const anchored = serverFigureAnchors(3, [fig("Figure 1", 0), fig("Figure 2", 2)]);
    expect(anchored.get(0)?.map((f) => f.label)).toEqual(["Figure 1"]);
    expect(anchored.get(2)?.map((f) => f.label)).toEqual(["Figure 2"]);
    expect(anchored.has(1)).toBe(false);
  });

  it("leaves a figure the gateway declined to place in the gallery", () => {
    const anchored = serverFigureAnchors(3, [fig("Figure 1"), fig("Figure 2", 1)]);
    expect([...anchored.values()].flat().map((f) => f.label)).toEqual(["Figure 2"]);
  });

  // A stale or mismatched index must NOT be clamped onto the nearest block: that asserts a placement
  // neither side computed, and a misplaced figure reads as part of the instruction.
  it("drops an out-of-range index rather than clamping it", () => {
    const anchored = serverFigureAnchors(2, [fig("Figure 1", 2), fig("Figure 2", 99), fig("Figure 3", -1)]);
    expect(anchored.size).toBe(0);
  });

  it("accepts the last valid index and rejects the first invalid one", () => {
    expect(serverFigureAnchors(2, [fig("Figure 1", 1)]).has(1)).toBe(true);
    expect(serverFigureAnchors(2, [fig("Figure 1", 2)]).size).toBe(0);
  });

  it("survives a zero-block answer without throwing", () => {
    expect(serverFigureAnchors(0, [fig("Figure 1", 0)]).size).toBe(0);
  });

  it("returns an empty map for no figures", () => {
    expect(serverFigureAnchors(3, []).size).toBe(0);
  });

  // The gateway assigns exclusively, but the client must not corrupt its output if that ever changes —
  // two figures on one block are both kept, in order, rather than one silently overwriting the other.
  it("keeps both figures if the gateway ever sends two for one block", () => {
    const anchored = serverFigureAnchors(2, [fig("Figure 1", 0), fig("Figure 2", 0)]);
    expect(anchored.get(0)?.map((f) => f.label)).toEqual(["Figure 1", "Figure 2"]);
  });
});

describe("normalizeFigures: the block field", () => {
  const base = { label: "Figure 1", image: "a.jpg", caption: "c" };

  it("carries a valid non-negative integer through", () => {
    expect(normalizeFigures([{ ...base, block: 0 }])[0].block).toBe(0);
    expect(normalizeFigures([{ ...base, block: 4 }])[0].block).toBe(4);
  });

  it("omits the field entirely when the gateway sends none", () => {
    expect(normalizeFigures([base])[0].block).toBeUndefined();
    expect("block" in normalizeFigures([base])[0]).toBe(false);
  });

  // Each of these would index nothing or compare false against every block, orphaning the figure in a way
  // that looks like a deliberate withhold. Rejecting them at the boundary keeps that ambiguity out.
  it.each([
    ["negative", -1],
    ["float", 1.5],
    ["NaN", Number.NaN],
    ["Infinity", Number.POSITIVE_INFINITY],
    ["string", "2"],
    ["null", null],
    ["boolean", true],
    ["object", { index: 1 }],
  ])("rejects a %s block", (_name, block) => {
    expect(normalizeFigures([{ ...base, block }])[0].block).toBeUndefined();
  });

  it("still drops a malformed figure regardless of its block", () => {
    expect(normalizeFigures([{ label: "", image: "a.jpg", block: 0 }])).toEqual([]);
    expect(normalizeFigures([{ label: "Figure 1", image: "", block: 0 }])).toEqual([]);
  });
});

// The flag exists because "no figure carries a block" is produced by BOTH a successful withhold and a dead
// embedder, which need OPPOSITE handling. These pin the two apart at the envelope boundary.
describe("figures_anchored: the explicit success signal", () => {
  const envelope = (extra: Record<string, unknown>) => ({
    type: "patronus_answer",
    confidence: "high",
    blocks: [{ type: "step", text: "Unplug the cord." }, { type: "step", text: "Remove the battery." }],
    citations: [],
    ...extra
  });

  it("is true only when the gateway says so", () => {
    expect(normalizeStructuredAnswer(envelope({ figures_anchored: true }))?.figuresAnchored).toBe(true);
  });

  it("defaults to false when the gateway omits it (older gateway, or the Python worker)", () => {
    expect(normalizeStructuredAnswer(envelope({}))?.figuresAnchored).toBe(false);
  });

  // A truthy non-boolean must NOT be read as success: trusting a malformed envelope would suppress the
  // lexical fallback and silently drop every figure to the gallery.
  it.each([["string", "true"], ["number", 1], ["object", {}], ["null", null], ["false", false]])(
    "rejects a %s",
    (_name, value) => {
      expect(normalizeStructuredAnswer(envelope({ figures_anchored: value }))?.figuresAnchored).toBe(false);
    }
  );

  it("is independent of whether any figure actually carries a block", () => {
    // Ran and withheld everything: flag true, no blocks. This is the case the old inference got wrong.
    const withheld = normalizeStructuredAnswer(
      envelope({ figures_anchored: true, figures: [{ label: "Figure 1", image: "a.jpg", caption: "c" }] })
    );
    expect(withheld?.figuresAnchored).toBe(true);
    expect(withheld?.figures?.[0].block).toBeUndefined();

    // Failed: flag false, also no blocks. Identical figures, opposite meaning.
    const failed = normalizeStructuredAnswer(
      envelope({ figures: [{ label: "Figure 1", image: "a.jpg", caption: "c" }] })
    );
    expect(failed?.figuresAnchored).toBe(false);
    expect(failed?.figures?.[0].block).toBeUndefined();
  });
});

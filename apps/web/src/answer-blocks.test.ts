import { describe, expect, it } from "vitest";

import { parseAnswerBlocks } from "./envelope";

describe("parseAnswerBlocks", () => {
  it("splits a bottom-line + numbered procedure into summary + steps", () => {
    const md = [
      "The SBC board is likely not seated after the CMOS swap (Case 00003398).",
      "",
      "1. Power down and reseat the SBC board.",
      "2. Connect an external monitor via HDMI.",
      "3. If the external monitor is also black, replace the electronic board."
    ].join("\n");
    const blocks = parseAnswerBlocks(md);
    expect(blocks[0].type).toBe("summary");
    expect(blocks[0].text).toContain("SBC board");
    const steps = blocks.filter((b) => b.type === "step");
    expect(steps).toHaveLength(3);
    expect(steps[1].text).toBe("Connect an external monitor via HDMI.");
  });

  it("maps a 'Worth checking' callout to a note block", () => {
    const blocks = parseAnswerBlocks("Cause is X.\n\nWorth checking: the HV capacitor bank.");
    const note = blocks.find((b) => b.type === "note");
    expect(note?.title).toBe("Worth checking");
    expect(note?.text).toContain("HV capacitor");
  });

  it("maps a Safety/Warning callout to an escalation block", () => {
    const blocks = parseAnswerBlocks("Do the fix.\n\nSafety: discharge the HV bank before touching it.");
    const esc = blocks.find((b) => b.type === "escalation");
    expect(esc).toBeTruthy();
    expect(esc?.text).toContain("discharge");
  });

  it("strips inline markdown markers but keeps the text (never rendered as HTML)", () => {
    const blocks = parseAnswerBlocks("**Bottom line:** reseat the board and reflash the SSD.");
    expect(blocks[0].text).not.toContain("**");
    expect(blocks[0].text).toContain("reseat the board");
  });

  it("handles bullet lists as steps", () => {
    const blocks = parseAnswerBlocks("Checks:\n\n- Inspect the ribbon cable.\n- Recalibrate the digitizer.");
    expect(blocks.filter((b) => b.type === "step")).toHaveLength(2);
  });

  it("tolerates partial markdown mid-stream (a single growing summary)", () => {
    expect(parseAnswerBlocks("The caus")).toEqual([{ type: "summary", text: "The caus" }]);
    // A half-typed numbered marker doesn't crash and yields a step once the text arrives.
    const partial = parseAnswerBlocks("Cause is X.\n\n1. Reseat the");
    expect(partial.some((b) => b.type === "step" && b.text === "Reseat the")).toBe(true);
  });

  it("returns nothing for empty/whitespace input", () => {
    expect(parseAnswerBlocks("")).toEqual([]);
    expect(parseAnswerBlocks("   \n\n  ")).toEqual([]);
  });

  it("drops horizontal rules instead of rendering a stray '---' block", () => {
    const blocks = parseAnswerBlocks("Bottom line here.\n\n---\n\nWorth checking: SN587.");
    expect(blocks.some((b) => b.text.trim() === "---")).toBe(false);
    expect(blocks.some((b) => b.text.includes("SN587"))).toBe(true);
    // Same for *** and ___.
    expect(parseAnswerBlocks("A.\n\n***\n\nB.").some((b) => b.text.includes("*"))).toBe(false);
  });

  it("strips italic *…* and stray/unpaired ** (from a truncated answer)", () => {
    expect(parseAnswerBlocks('He asked *"do you hear the fan?"*')[0].text).toBe('He asked "do you hear the fan?"');
    // A step cut off mid-bold must not show a literal ** marker.
    const cut = parseAnswerBlocks("Do X.\n\n1. **If you have access to a");
    const step = cut.find((b) => b.type === "step");
    expect(step?.text).toBe("If you have access to a");
  });

  it("is bounded: a huge answer does not blow up the block count", () => {
    const many = Array.from({ length: 500 }, (_, i) => `${i + 1}. step ${i}`).join("\n");
    const blocks = parseAnswerBlocks(many);
    expect(blocks.length).toBeLessThanOrEqual(40);
  });
});

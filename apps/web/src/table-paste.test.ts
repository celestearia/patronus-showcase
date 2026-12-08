import { describe, expect, it } from "vitest";

import { tsvToMarkdownTable, parseAnswerBlocks } from "./envelope";

describe("tsvToMarkdownTable", () => {
  it("converts an Excel/TSV paste into a markdown table", () => {
    const tsv = "Part\tQty\nSBC board\t1\nCMOS battery\t2";
    expect(tsvToMarkdownTable(tsv)).toBe(
      "| Part | Qty |\n| --- | --- |\n| SBC board | 1 |\n| CMOS battery | 2 |"
    );
  });

  it("handles trailing newline and CRLF", () => {
    const tsv = "A\tB\r\n1\t2\r\n";
    expect(tsvToMarkdownTable(tsv)).toBe("| A | B |\n| --- | --- |\n| 1 | 2 |");
  });

  it("escapes pipe characters in cells", () => {
    expect(tsvToMarkdownTable("x\ty\na|b\tc")).toContain("a\\|b");
  });

  it("returns null for non-tabular pastes (single column, one row, or ragged)", () => {
    expect(tsvToMarkdownTable("just some pasted prose")).toBeNull();      // no tabs
    expect(tsvToMarkdownTable("only\tone\trow")).toBeNull();             // 1 row
    expect(tsvToMarkdownTable("a\tb\nc")).toBeNull();                     // ragged
    expect(tsvToMarkdownTable("")).toBeNull();
  });
});

describe("parseAnswerBlocks reminders", () => {
  it("renders a Reminder line as a note block, not a step", () => {
    const blocks = parseAnswerBlocks("Reseat the board.\n\n1. Do X.\n\nReminder: instrument is out of warranty.");
    expect(blocks.some((b) => b.type === "step")).toBe(true);
    const note = blocks.find((b) => b.type === "note" && b.title === "Reminder");
    expect(note?.text).toContain("out of warranty");
    // The warranty line must NOT have become a numbered step.
    expect(blocks.filter((b) => b.type === "step")).toHaveLength(1);
  });

  it("routes Safety to an escalation block", () => {
    const blocks = parseAnswerBlocks("Do the fix.\n\nSafety: discharge the HV bank first.");
    expect(blocks.some((b) => b.type === "escalation")).toBe(true);
  });
});

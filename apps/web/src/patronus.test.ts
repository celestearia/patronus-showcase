import { describe, expect, it } from "vitest";

import { COLLEAGUES, patronusTitle, patronusToConversation, seedIncomingPatronus } from "./patronus";

describe("patronusTitle", () => {
  it("keeps a short prompt whole (trimmed)", () => {
    expect(patronusTitle("  reseat the SBC  ")).toBe("reseat the SBC");
  });

  it("collapses internal whitespace/newlines", () => {
    expect(patronusTitle("line one\n\n  line two")).toBe("line one line two");
  });

  it("truncates a long prompt to <=48 chars with an ellipsis", () => {
    const title = patronusTitle("x".repeat(80));
    expect(title.length).toBeLessThanOrEqual(48);
    expect(title.endsWith("…")).toBe(true);
  });

  it("handles empty / whitespace-only input", () => {
    expect(patronusTitle("")).toBe("");
    expect(patronusTitle("   \n ")).toBe("");
  });
});

describe("patronusToConversation", () => {
  it("carries the prompt + cited answer as a provenance-tagged, read-through thread", () => {
    const patronus = seedIncomingPatronus("09:00");
    const conversation = patronusToConversation(patronus, "10:00");

    expect(conversation.receivedFrom).toBe(patronus.from);
    expect(conversation.messages).toHaveLength(2);

    const [prompt, answer] = conversation.messages;
    expect(prompt.role).toBe("user");
    expect(prompt.text).toBe(patronus.prompt);
    expect(answer.role).toBe("assistant");
    // The carried answer keeps its structure + citations (the point of sharing over copy-paste).
    expect(answer.versions?.[0].state).toBe("ready");
    expect(answer.versions?.[0].structured?.blocks.length).toBeGreaterThan(0);
    expect(answer.versions?.[0].citations.length).toBeGreaterThan(0);
  });
});

describe("COLLEAGUES directory", () => {
  it("seeds distinct colleagues, each with a name and role", () => {
    expect(COLLEAGUES.length).toBeGreaterThanOrEqual(3);
    expect(new Set(COLLEAGUES.map((colleague) => colleague.id)).size).toBe(COLLEAGUES.length);
    for (const colleague of COLLEAGUES) {
      expect(colleague.name.trim()).not.toBe("");
      expect(colleague.role.trim()).not.toBe("");
    }
  });
});

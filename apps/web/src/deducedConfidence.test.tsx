import { describe, it, expect } from "vitest";
import { normalizeStructuredAnswer } from "./envelope";

// The gateway maps a grounded DEDUCTION to confidence "medium" + a "Deduced from the retrieved context" note.
// The client must ACCEPT "medium" (an unknown confidence is dropped to null, which would silently discard a
// perfectly good deduced answer) and carry the note through — this guards the enum/allowlist wiring for it.
describe("normalizeStructuredAnswer — deduced/medium confidence", () => {
  const base = { type: "patronus_answer", blocks: [{ type: "summary", text: "An answer." }], citations: [] };

  it("accepts medium confidence so a deduced answer is not dropped", () => {
    const got = normalizeStructuredAnswer({ ...base, confidence: "medium" });
    expect(got).not.toBeNull();
    expect(got?.confidence).toBe("medium");
  });

  it("still accepts every prior confidence level", () => {
    for (const c of ["high", "low", "model_only", "refusal"]) {
      expect(normalizeStructuredAnswer({ ...base, confidence: c })).not.toBeNull();
    }
  });

  it("rejects an unknown confidence value (no silent pass-through)", () => {
    expect(normalizeStructuredAnswer({ ...base, confidence: "bogus" })).toBeNull();
  });

  it("preserves the deduced verify-note on a medium answer", () => {
    const got = normalizeStructuredAnswer({
      type: "patronus_answer",
      confidence: "medium",
      citations: [],
      blocks: [
        { type: "note", text: "Deduced from the retrieved context — verify before acting." },
        { type: "summary", text: "A processing assembly must be imported to run." }
      ]
    });
    expect(got).not.toBeNull();
    expect(got?.blocks.some((b) => b.type === "note" && b.text.includes("Deduced from the retrieved context"))).toBe(true);
  });
});

import { describe, expect, it } from "vitest";

import { disclosures } from "./data";
import { seedIncomingPatronus } from "./patronus";

// A received Patronus carries case entities + citations; clicking one opens the disclosure panel, which
// falls back to the seeded `disclosures` map when the recipient's corpus has no live case. Every case the
// seed references MUST have a fallback, or the panel can't render — the "case info lost" bug.
describe("received Patronus case links resolve to a disclosure", () => {
  const patronus = seedIncomingPatronus("2026-08-17T12:00:00Z");

  it("every case entity the Patronus carries has a disclosure fallback", () => {
    const caseEntities = patronus.answer.entities.filter((entity) => entity.kind === "case");
    expect(caseEntities.length).toBeGreaterThan(0);
    for (const entity of caseEntities) {
      expect(disclosures[entity.id], `no disclosure fallback for entity ${entity.id}`).toBeDefined();
      expect(disclosures[entity.id].kind).toBe("case");
    }
  });

  it("every salesforce citation the Patronus carries has a disclosure fallback", () => {
    const cases = patronus.answer.citations.filter((citation) => citation.sourceType === "salesforce");
    for (const citation of cases) {
      expect(disclosures[citation.id], `no disclosure fallback for citation ${citation.id}`).toBeDefined();
    }
  });
});

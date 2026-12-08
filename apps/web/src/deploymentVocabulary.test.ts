// deploymentVocabulary.ts is GENERATED from pkg/deployment/data/vocabulary{,.local}.json and
// pkg/taxonomy/data/instruments{,.local}.json — the tracked neutral placeholder, or the git-ignored local overlay
// when PATRONUS_DEPLOYMENT=local. Drift between the generated file and its source is the only failure mode this
// design has, which is what these tests exist for; they compare against whichever source it names.
import { describe, expect, it } from "vitest";
import { deployment } from "./deploymentVocabulary";
import { guideSections, guideStandfirst, type GuideBlock } from "./userGuideContent";

// The AUTHORED sources, imported rather than read with node:fs — the web package carries no @types/node
// and `npm run build` typechecks this file (the same reason userGuideParity.test.ts uses ?raw). A glob, so
// the git-ignored overlay is picked up when present and simply absent from a clean checkout. Reading above
// Vite's root is permitted under VITEST only; see guideFsAllow.ts.
type VocabularyJSON = {
  organisation: { name: string; possessive: string };
  engineer_role: { long: string; short: string };
  product_family: { name: string; descriptor: string };
  consumable: { name: string };
  ticket_system: { record_noun: string };
  examples?: { starters?: { label: string; prompt: string }[]; plain_words?: string[] };
};
type InstrumentsJSON = {
  families: { name: string; members: string[] }[];
  instruments: { id: string; name: string; flow_line: boolean }[];
};
const vocabularies = import.meta.glob<VocabularyJSON>("../../../pkg/deployment/data/vocabulary*.json", {
  eager: true,
  import: "default"
});
const taxonomies = import.meta.glob<InstrumentsJSON>("../../../pkg/taxonomy/data/instruments*.json", {
  eager: true,
  import: "default"
});
function sourceOf<T>(files: Record<string, T>, stem: string): T {
  const name = `${stem}${deployment.source === "local" ? ".local" : ""}.json`;
  const hit = Object.entries(files).find(([path]) => path.endsWith("/" + name));
  if (!hit) throw new Error(`the generated vocabulary names ${name}, which is not on disk`);
  return hit[1];
}
const vocabularyJSON = sourceOf(vocabularies, "vocabulary");
const instrumentsJSON = sourceOf(taxonomies, "instruments");
// The guide's own SOURCE, because an interpolated name and a typed-in literal are indistinguishable
// once rendered — only the source can say which it was.
import guideSource from "./userGuideContent.ts?raw";

describe("deploymentVocabulary (generated)", () => {
  it("matches the authored JSON word for word", () => {
    expect(deployment.organisation.name).toBe(vocabularyJSON.organisation.name);
    expect(deployment.organisation.possessive).toBe(vocabularyJSON.organisation.possessive);
    expect(deployment.engineerRole.long).toBe(vocabularyJSON.engineer_role.long);
    expect(deployment.engineerRole.short).toBe(vocabularyJSON.engineer_role.short);
    expect(deployment.productFamily.name).toBe(vocabularyJSON.product_family.name);
    expect(deployment.productFamily.descriptor).toBe(vocabularyJSON.product_family.descriptor);
    expect(deployment.consumable.name).toBe(vocabularyJSON.consumable.name);
    expect(deployment.ticketSystem.recordNoun).toBe(vocabularyJSON.ticket_system.record_noun);
  });

  // The instruments are NOT authored here — they come from the taxonomy, in its declared order, filtered
  // to the family's shared-UI members. A second copy of the list is the drift the whole design prevents.
  it("takes its example instruments from the taxonomy, not from a second list", () => {
    const family = instrumentsJSON.families.find((f) => f.name === vocabularyJSON.product_family.name);
    if (!family) {
      throw new Error(`the declared family ${vocabularyJSON.product_family.name} is not in the taxonomy`);
    }
    const byId = new Map(instrumentsJSON.instruments.map((i) => [i.id, i]));
    const members = family.members.map((id) => {
      const instrument = byId.get(id);
      if (!instrument) throw new Error(`family ${family.name} lists unknown member ${id}`);
      return instrument;
    });
    // MIRROR THE GENERATOR'S FALLBACK. Shared-UI members make the better example (they are what makes
    // "and on a Ginkgo?" meaningful), but a family may have none — the Standalone line has none at all —
    // and the generator then falls back to every member. This assertion originally omitted the fallback
    // and so only agreed with the generator for families that happened to have flow-line members; it
    // failed the moment a second deployment was tried. Caught by exercising one.
    const flowLine = members.filter((i) => i.flow_line);
    const expected = (flowLine.length > 0 ? flowLine : members).map((i) => i.name);
    expect(deployment.exampleInstruments).toEqual(expected);
  });

  // The suggested questions are domain content: declared by the deployment and carried over verbatim, or built
  // from its instruments when it declares none. Either way no chip or hint may be blank.
  it("carries the declared starters and plain-words examples, or builds them from the instruments", () => {
    const declared = vocabularyJSON.examples;
    if (declared?.starters) {
      expect(deployment.starters).toEqual(declared.starters);
    } else {
      expect(deployment.starters).toHaveLength(3);
      expect(deployment.starters[0].label).toContain(deployment.exampleInstruments[0]);
    }
    if (declared?.plain_words) {
      expect(deployment.plainWords).toEqual(declared.plain_words);
    }
    expect(deployment.plainWords).toHaveLength(2);
    for (const text of [...deployment.starters.flatMap((s) => [s.label, s.prompt]), ...deployment.plainWords]) {
      expect(text.trim()).not.toBe("");
    }
  });

  it("offers at least two instruments, which the follow-up example needs", () => {
    expect(deployment.exampleInstruments.length).toBeGreaterThanOrEqual(2);
  });
});

// Flatten every word the guide renders, so a literal cannot hide in a nested block.
function guideText(): string {
  const out: string[] = [guideStandfirst];
  const walk = (blocks: GuideBlock[]) => {
    for (const b of blocks) {
      if ("text" in b && b.text) out.push(b.text);
      if ("title" in b && b.title) out.push(b.title);
      if ("items" in b) out.push(...b.items);
      if ("caption" in b && b.caption) out.push(b.caption);
      if ("alt" in b && b.alt) out.push(b.alt);
      if ("columns" in b) out.push(...b.columns, ...b.rows.flat());
      if ("rows" in b && Array.isArray(b.rows) && b.rows.length > 0 && !("columns" in b)) {
        for (const r of b.rows as Array<{ keys: string; does: string }>) out.push(r.keys, r.does);
      }
    }
  };
  for (const s of guideSections) {
    out.push(s.title, s.nav);
    walk(s.blocks);
  }
  return out.join("\n");
}

describe("the user guide is driven by the vocabulary, not by literals", () => {
  // THE POINT OF PHASE 2. The guide named one customer's organisation and instruments in its own prose —
  // in the document whose entire purpose is to be the single source. Every such word now comes from the
  // generated module, so a second deployment is a data change.
  it("still says what the deployment actually is", () => {
    const text = guideText();
    expect(text).toContain(deployment.organisation.name);
    expect(text).toContain(deployment.organisation.possessive);
    for (const instrument of deployment.exampleInstruments.slice(0, 2)) {
      expect(text).toContain(instrument);
    }
  });

  // A hardcoded literal returning is the regression. Asserted on the SOURCE, because interpolated prose
  // and a typed-in literal are indistinguishable once rendered.
  it("holds no hardcoded organisation or instrument literal in its source", () => {
    // Strip comments: the module's own notes explain the history and may name things the prose may not.
    const prose = guideSource
      .replace(/\/\*[\s\S]*?\*\//g, "")
      .split("\n")
      .filter((line: string) => !line.trim().startsWith("//"))
      .join("\n");
    const forbidden = [
      vocabularyJSON.organisation.name,
      ...instrumentsJSON.instruments.map((i) => i.name)
    ];
    for (const word of forbidden) {
      expect(prose, `"${word}" is typed into the guide instead of coming from the vocabulary`)
        .not.toContain(word);
    }
  });
});

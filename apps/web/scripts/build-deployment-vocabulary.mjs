// Generate apps/web/src/deploymentVocabulary.ts from the Go-side authored data.
//
// BUSINESS PURPOSE: the deployment's domain language is authored once, in pkg/deployment/data (the words)
// and pkg/taxonomy/data (the instruments). The web needs those words too — the user guide's prose and its
// example queries name the organisation and its instruments — but it cannot READ them at runtime: the
// guide also ships as UserGuide/index.html, opened from a file:// URL at a bench with no server. So the
// values are resolved at BUILD time into a committed TypeScript module, exactly as the guide page itself
// is a build artefact rather than hand-written.
//
// The generated file is committed so a clone builds without running Go, and a test (deploymentVocabulary
// .test.ts) fails if it drifts from the JSON — the drift being the only failure mode this design has.
//
// CRITICALITY: LOW at runtime (nothing imports it), HIGH for correctness of what the guide CLAIMS.
// Run: node apps/web/scripts/build-deployment-vocabulary.mjs
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, "..", "..", "..");
const out = join(here, "..", "src", "deploymentVocabulary.ts");

// WHICH DEPLOYMENT: the tracked JSON is a neutral placeholder (Acme / Arbor). A real deployment's words live
// beside it as *.local.json (git-ignored) and are selected with PATRONUS_DEPLOYMENT=local — the same opt-in the
// Python worker reads and the twin of Go's `-tags deployment_local`; the Makefile sets all three together. The
// generated module is git-ignored for the same reason: a tracked copy would carry the local words into a commit.
const source = process.env.PATRONUS_DEPLOYMENT === "local" ? "local" : "neutral";
const suffix = source === "local" ? ".local.json" : ".json";
const vocabulary = JSON.parse(
  readFileSync(join(repoRoot, "pkg", "deployment", "data", "vocabulary" + suffix), "utf8")
);
const taxonomy = JSON.parse(
  readFileSync(join(repoRoot, "pkg", "taxonomy", "data", "instruments" + suffix), "utf8")
);

// Assert rather than degrade: a missing field here becomes a sentence in the guide with a hole in it.
for (const path of [
  "organisation.name", "organisation.possessive",
  "engineer_role.long", "engineer_role.long_plural", "engineer_role.short", "engineer_role.short_plural",
  "product_family.name", "product_family.descriptor",
  "consumable.name", "ticket_system.name", "ticket_system.record_noun", "ticket_system.record_noun_plural"
]) {
  const value = path.split(".").reduce((o, k) => (o ?? {})[k], vocabulary);
  if (typeof value !== "string" || value.trim() === "") {
    throw new Error(`vocabulary.json: ${path} is missing or empty — the guide would render a hole`);
  }
}

// The family's members, in the order the taxonomy declares them, resolved to their display names. The
// guide needs real instrument names for its example queries; it must NEVER hold a second copy of the list.
const family = taxonomy.families.find((f) => f.name === vocabulary.product_family.name);
if (!family) {
  throw new Error(
    `vocabulary.json declares product_family "${vocabulary.product_family.name}", which instruments.json ` +
      `does not know (it has ${taxonomy.families.map((f) => f.name).join(", ")})`
  );
}
const byId = new Map(taxonomy.instruments.map((i) => [i.id, i]));
const members = family.members.map((id) => {
  const instrument = byId.get(id);
  if (!instrument) {
    throw new Error(`instruments.json: family "${family.name}" lists unknown member "${id}"`);
  }
  return instrument;
});
// Flow-line instruments are the ones that share a UI, which is what makes them interchangeable in an
// example ("and on a Ginkgo?"). A deployment with none falls back to every member.
const flowLine = members.filter((i) => i.flow_line);
const examples = (flowLine.length > 0 ? flowLine : members).map((i) => i.name);

// What the empty thread and the tour SUGGEST asking. The questions are domain content, like the instrument names:
// a deployment may declare them (vocabulary.examples); otherwise they are built from the instruments with the
// instrument-service questions Patronus has always shown, so an existing deployment's UI is unchanged.
const declared = vocabulary.examples ?? {};
const first = examples[0];
const second = examples[1] ?? examples[0];
const last = examples[examples.length - 1];
const starters = declared.starters ?? [
  { label: `${first} battery replacement`, prompt: `What is the procedure for swapping the CMOS battery on the ${first}?` },
  { label: `${second} display boot failure`, prompt: `Diagnose ${second} no display output after cold boot.` },
  {
    label: `${last} pump calibration`,
    prompt: `What is the calibration procedure for the peristaltic pump on the ${vocabulary.product_family.name} ${last}?`
  }
];
const plainWords = declared.plain_words ?? [`no display on the ${first} after a CMOS swap`, `change the clock on the ${second}`];
// Assert rather than degrade: a blank chip or a hint with a hole is what this module exists to prevent.
if (!Array.isArray(starters) || starters.length < 1 || starters.length > 3) {
  throw new Error(`vocabulary.json: examples.starters must hold 1 to 3 entries`);
}
for (const [i, s] of starters.entries()) {
  if (typeof s?.label !== "string" || !s.label.trim() || typeof s?.prompt !== "string" || !s.prompt.trim()) {
    throw new Error(`vocabulary.json: examples.starters[${i}] needs a non-empty label and prompt`);
  }
}
if (!Array.isArray(plainWords) || plainWords.length !== 2 || plainWords.some((w) => typeof w !== "string" || !w.trim())) {
  throw new Error(`vocabulary.json: examples.plain_words must be exactly two non-empty phrases`);
}
if (examples.length < 2) {
  throw new Error(`the guide's example queries need at least two instruments; got ${examples.length}`);
}

const file = `// GENERATED by apps/web/scripts/build-deployment-vocabulary.mjs — DO NOT EDIT.
//
// Source of truth: pkg/deployment/data/vocabulary${suffix} (the words) and pkg/taxonomy/data/instruments${suffix}
// (the instruments). Regenerated by \`make vocabulary\` (and before every dev/build/test); git-ignored, because
// it carries whichever deployment was active — a drift test fails if it and its source JSON disagree.
//
// It exists because the user guide must name the deployment's organisation and instruments while also
// opening from a file:// URL with no server — so the values are resolved at build time, not fetched.

export interface DeploymentVocabulary {
  /** Which JSON this was generated from: the tracked placeholder, or the git-ignored local overlay. */
  readonly source: "neutral" | "local";
  readonly organisation: { readonly name: string; readonly possessive: string };
  readonly engineerRole: {
    readonly long: string;
    readonly longPlural: string;
    readonly short: string;
    readonly shortPlural: string;
  };
  readonly productFamily: { readonly name: string; readonly descriptor: string };
  readonly consumable: { readonly name: string };
  readonly ticketSystem: {
    readonly name: string;
    readonly recordNoun: string;
    readonly recordNounPlural: string;
  };
  /** Display names of the family's shared-UI instruments, for example queries. Never a second source. */
  readonly exampleInstruments: readonly string[];
  /** Starter questions offered on an empty thread (declared by the deployment, or built from its instruments). */
  readonly starters: readonly { readonly label: string; readonly prompt: string }[];
  /** Two phrases showing "plain words" questions, for the empty-thread hint and the tour. */
  readonly plainWords: readonly [string, string];
}

export const deployment: DeploymentVocabulary = {
  source: ${JSON.stringify(source)},
  organisation: {
    name: ${JSON.stringify(vocabulary.organisation.name)},
    possessive: ${JSON.stringify(vocabulary.organisation.possessive)}
  },
  engineerRole: {
    long: ${JSON.stringify(vocabulary.engineer_role.long)},
    longPlural: ${JSON.stringify(vocabulary.engineer_role.long_plural)},
    short: ${JSON.stringify(vocabulary.engineer_role.short)},
    shortPlural: ${JSON.stringify(vocabulary.engineer_role.short_plural)}
  },
  productFamily: {
    name: ${JSON.stringify(vocabulary.product_family.name)},
    descriptor: ${JSON.stringify(vocabulary.product_family.descriptor)}
  },
  consumable: { name: ${JSON.stringify(vocabulary.consumable.name)} },
  ticketSystem: {
    name: ${JSON.stringify(vocabulary.ticket_system.name)},
    recordNoun: ${JSON.stringify(vocabulary.ticket_system.record_noun)},
    recordNounPlural: ${JSON.stringify(vocabulary.ticket_system.record_noun_plural)}
  },
  exampleInstruments: ${JSON.stringify(examples)},
  starters: ${JSON.stringify(starters, null, 2).replace(/\n/g, "\n  ")},
  plainWords: ${JSON.stringify(plainWords)}
};
`;

writeFileSync(out, file, "utf8");
console.log(`wrote ${out} (${source} deployment)`);
console.log(`  organisation: ${vocabulary.organisation.name}`);
console.log(`  family:       ${vocabulary.product_family.name} (${examples.join(", ")})`);

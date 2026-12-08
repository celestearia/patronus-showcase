# Deployment Vocabulary — decoupling Patronus from any one vendor

**Status**: BUILT — Phases 0–6 done (§4, §5); the tracked tree is vendor-neutral since 2026-12-08 (§8).
**Date**: 2026-10-05; updated 2026-12-08.
**Relates to**: [`instrument-part-taxonomy.md`](instrument-part-taxonomy.md) (the instrument/part data
already lives in `pkg/taxonomy/data/*.json` — this extends that pattern) ·
`apps/web/scripts/build-userguide.mjs` (the guide page is a build artefact of one content module) ·
`services/ingest/src/patronus_ingest/guardrails.toml` (the precedent for policy data shared across Go
and Python).

## 1. Objective

Patronus hard-codes one customer's domain in its source: the organisation's name, its product family,
its instruments, its consumable terminology, and its ticketing system. Serving a second organisation
today means editing prompts, a classifier, a taxonomy and the user guide by hand, which is exactly the
kind of change that silently alters what the assistant refuses to promise.

The objective is **one authored vocabulary**, consumed by every surface, such that a second deployment
is a data change and **the deployment already in service behaves byte-identically to before**.

The second half is the hard requirement, not a nicety. The prompts decide whether an answer is
grounded, who it is addressed to, and what it will not commit to on the customer's behalf. A refactor
that "probably" preserves them is not acceptable.

## 2. What is actually coupled

Measured 2026-10-05 across non-test, non-docs source. Raw grep counts overstate it badly — most hits in
`clarify.go` and `guardrails.go` are *comments* explaining the domain, which cost nothing to leave:

| Surface | File(s) | Live coupling |
| :-- | :-- | :-- |
| Answer personas | `pkg/rag/ollama.go` | 13 live strings: org name in 6 personas, `CommitmentRule`, `customerAudienceRule`, `terminologyRule` ("Processing Assembly", "electroporation") |
| Clarify router | `pkg/rag/clarify.go` | 1 prompt (`clarifyClassifierSystem`) that names the whole product line — 16 of its 18 hits are comments |
| Reflex ward | `pkg/reflex/reflex.go` | 2 (prompt is security-frozen; treat as a separate, later step) |
| Python persona | `services/ingest/.../persona.md` | 5 (a markdown file read at runtime) |
| Instrument data | `pkg/taxonomy/data/instruments.json` | Already externalised — the model to extend |
| Surface classifier | `pkg/ingest/classify.go` | Keywords are mostly vendor-neutral ("touchscreen", "service mode"); the `hardware_physical` list is tuned to this product |
| User guide | `apps/web/src/userGuideContent.ts` | 4 org + 8 instrument references, in prose and example queries. **The only vendor wording a user reads** — everything else in the web app is fixture data or comments |
| Ticket vocabulary | `sourceInScope`, `sfcase:` ids, 119 `salesforce` refs | Largely already abstracted: `rag.sourceInScope` documents that a case scope means "the ticketing systems, not Salesforce" and resolves any `KindCase` source |

So the work is **~20 live strings plus one data file**, not 400 references.

## 3. The vocabulary

One JSON file, authored in Git, is the single source. JSON rather than TOML or Go because three
languages must read it, and `pkg/taxonomy/data/*.json` already proves the pattern here.

```jsonc
{
  "organisation":   { "name": "Acme", "possessive": "Acme's", "article": "an" },
  "engineer_role":  "field service engineer",          // and its "FSE" short form
  "product_family": { "name": "Arbor", "descriptor": "flow-electroporation instruments" },
  "consumable":     { "name": "Processing Assembly", "wrong_terms": ["cuvette", "tube"] },
  "ticket_system":  { "name": "Salesforce", "generic": "case" }
  // instruments stay in pkg/taxonomy/data/instruments.json — this references, never duplicates
}
```

`possessive` is a field rather than a computed `name + "'s"`: an organisation ending in *s* breaks that
rule, and a prompt is the wrong place to discover it.

Consumption, each following an existing precedent in this repo:

- **Go** — `embed` + parse at init, exactly as `pkg/taxonomy` does.
- **Python** — `json.load`, as `guardrails.toml` is loaded, with a parity test against the Go side.
- **TypeScript** — a **generated, committed** `.ts` module. Not a runtime fetch: `UserGuide/index.html`
  must open from a `file://` URL on a bench laptop with no server, so the vocabulary has to be resolved
  at build time. Same posture as the guide page itself being a build artefact.

## 4. The byte-identity guarantee — Phase 0, BUILT

`pkg/rag/persona_golden_test.go` + `pkg/rag/testdata/persona_golden/*.txt` freeze the **exact bytes** of
every prompt the original deployment sent: all six personas, the `""` and unrecognised styles that
must fall back to procedural, and the user-message context fence. Eight files, 3.7–7.6 KB each.

- There is **no update flag and no write path** in the test. A golden you can refresh is a golden that
  gets absorbed instead of defended; these were captured once by a throwaway program and are a fixture,
  never regenerated.
- A failure reports the **first differing byte** with a window of both texts, because "strings differ"
  on a 7 KB prompt tells whoever broke it nothing about which rule moved.
- Verified by mutation: adding one space inside the procedural persona fails with
  `first difference at byte 1567`; renaming the organisation fails all eight styles plus the vocabulary check.

**Every later phase must leave this test green.** That is what makes the refactor a provable no-op for
the original deployment rather than a hopeful one.

`clarifyClassifierSystem` is now frozen as well (995 bytes) — before Phase 4 touches it, which is the only
moment a freeze is worth having. Still unfrozen: the reflex ward prompt. `persona.md` needs no golden of
its own: it is a tracked markdown FILE, so `git diff` already is one, and `test_persona.py` pins its rules.

**Phases 1–2 left it untouched, as required**: nothing in `pkg/rag` was edited, so the golden is green by
construction rather than by adjustment. The decoupling was then demonstrated end to end by swapping the
vocabulary to a hypothetical second deployment (`Helios Bio` / the `Standalone` family / `Zendesk`
tickets) and rebuilding: the guide named the new organisation and its instruments throughout, with no
residue of the original organisation or product family, and the vocabulary was restored byte-identically afterwards.

That exercise paid for itself immediately — it exposed a real defect in the new drift test, which
replicated the generator's instrument filter without its fallback and so only agreed with the generator
for a family that happens to have shared-UI members. A family with none (Standalone) failed it. Fixed,
with the reason recorded at the assertion.

**Phase 3 then did the same thing twice more.** Interpolating the personas found, first, that Phase 1 had
filed "cuvette" under `consumable.wrong_terms` when `terminologyRule` has always listed it as an ACCEPTED
name beside "cassette" — telling the model never to say a word its corpus uses. The schema now separates
`also_called` from `wrong_terms` and REFUSES a word appearing in both. Second, assembling the rule by
concatenation produced `"a Reagent Cartridge (RC),  — or its part code"` for a deployment with no alias
and `"never genericize it to ."` for one banning no generic; neither hole was reachable from the original deployment's
data, which declares both lists. `buildTerminologyRule` now tests each clause's length, with a regression
test over all four combinations.

Both were found by running a second deployment through the real code rather than by reading the diff —
which is the argument for Phase 2 preceding Phase 3, and for trying an alternate vocabulary at each step.

## 5. Sequencing

Each phase is independently shippable and ends green.

| Phase | Scope | Risk |
| :-- | :-- | :-- |
| **0 — Freeze** ✅ | Golden-lock every answer prompt (§4) | none |
| **1 — Declare** ✅ | `pkg/deployment` — vocabulary JSON, validating loader, `Default` parsed at init. Validation refuses every empty field and a duplicated/blank wrong-term; a test refuses a family the taxonomy does not know, and refuses any instrument name appearing in the vocabulary file (no second list) | none |
| **2 — Guide** ✅ | `apps/web/src/deploymentVocabulary.ts` generated from both JSONs and committed; `userGuideContent.ts` interpolates it and holds **no** org/instrument literal (asserted on its source). `make vocabulary`, and `make guide`/`dev`/`build` regenerate first so it cannot go stale | low — no generation path |
| **3 — Personas** ✅ | The persona block is `var`, built from the vocabulary: 13 literals gone from `pkg/rag/ollama.go`. All 8 frozen prompts still byte-identical. `clarifyClassifierSystem` frozen too, before Phase 4 touches it | was high; the golden made it mechanical |
| **4 — Clarify + Python** ✅ | Clarify router (portfolio sentence now authored in `instruments.json`), jailbreak filter, condense rewrite, out-of-domain refusal, commitment pattern + advisory, multi-path prompt; Python `persona.md` / fallback / preamble / `guardrails.toml` via `deployment.py`. Each frozen per deployment | was medium |
| **5 — Taxonomy** ✅ | Taxonomy overlay (§8), primer family match, figure-reticle regions overlay, starter chips + tour copy from the generated vocabulary | was medium |
| **6 — Reflex ward** ✅ | Frozen (`pkg/reflex/prompt_golden_test.go`) BEFORE the move; byte-identical after | was **high** |

Phase 3 is where the value is and where the danger is. It should not start until Phase 1's loader has
tests and Phase 2 has demonstrated the pattern on a surface where a mistake costs nobody an answer.

## 6. What this does not do

- **It does not make the corpus vendor-neutral.** The documents, cases and figures belong to the deployment; this
  is about the code's vocabulary, not the content it retrieves.
- **It does not translate.** One organisation, one language per deployment.
- **It does not touch `apps/web/src/data.ts`** — fixture data for tests and demos, not product copy.

## 7. Open questions

1. ~~**Where does the file live?**~~ **SETTLED, and not by taste.** The lean was a root-level
   `deployment/` directory, but Go's `//go:embed` cannot reach above its own package, and a vocabulary
   read from disk at runtime would break the single-binary story the taxonomy deliberately protects
   ("no file to ship, no migration to run, no seeder to forget"). It therefore lives at
   `pkg/deployment/data/vocabulary.json`, in the package that owns it, exactly as `pkg/taxonomy/data/`
   does. The web gets it through a committed generated module (§3), not by reaching into `pkg/`.
2. **Is the organisation name also an operator setting?** The standalone guide needs a build-time value
   regardless, so a runtime setting would be a *second* source. Leaning: build-time only, which keeps
   one source and matches how the guide already works.
3. **Does `terminologyRule` survive genericisation?** It exists because the model called the consumable a
   "tube" (zero corpus occurrences). The *rule* generalises; the word list is per-deployment, and a
   deployment that declares none should get no rule rather than an empty one.

## 8. Vendor-neutral tree — 2026-12-08

**Decision**: the tracked repository names no real organisation and no real product. The tracked
vocabulary and taxonomy describe a **fictional placeholder** — *Acme* (article "an") and its *Arbor*
family (Aspen, Spruce, Ginkgo, Vine, plus Dogwood and the standalone Maple) — chosen to keep the shape of
the original data, so every test kept its meaning when its fixtures were remapped token for token. The names
also keep the original sort order, which tests on ordered lists depend on.

**The overlay.** A real deployment keeps its data beside the placeholder, git-ignored:

| Tracked (placeholder) | Local overlay (git-ignored) | Selected by |
| :-- | :-- | :-- |
| `pkg/deployment/data/vocabulary.json` | `vocabulary.local.json` | Go `-tags deployment_local`; `PATRONUS_DEPLOYMENT=local` (Python, web build) |
| `pkg/taxonomy/data/{instruments,parts,part_figures}.json` | `*.local.json` | same |
| `*/testdata/*golden/`, `services/ingest/tests/prompt_golden/` | `*golden.local/` | `deployment.Local` / the env var |
| `apps/web/src/figureRegions.ts` | `figureRegions.local.ts` | merged whenever present (like `figureSpecs.local.ts`) |
| `UserGuide/screenshots/` (placeholders) | `UserGuide/screenshots.local/` | `PATRONUS_DEPLOYMENT=local`, per file |

A build tag rather than "use the file if present" keeps `go test ./...` deterministic: tests always run on
the placeholder, exactly as CI, and a missing overlay under the tag is a **compile error**, never a silent
fallback. The Makefile sets the tag and the env var together when `vocabulary.local.json` exists, on every
target that runs or builds a deployment; the gateway logs at boot which deployment it serves.
`apps/web/src/deploymentVocabulary.ts` and `UserGuide/index.html` became git-ignored build artefacts — a
tracked copy would flip between deployments and carry the local words into a commit.

**The proof.** Every prompt that named the vendor was frozen from the live code BEFORE it moved (personas,
clarify router, jailbreak filter, condense, out-of-domain refusal, commitment advisory, reflex ward + scrub,
multi-path, both vision prompts, and the Python persona / fallback / preamble / refusal). The local goldens
hold the original bytes; the tracked ones hold the placeholder's. `make deployment-check` runs the local set
across Go, Python and the web. One deliberate, reviewed change: the condense rewrite listed its example
instruments out of family order; it now uses the declared order (`deployment.FlowInstruments`).

**Defects the exercise surfaced**, each with a regression test: the personas built `"a " + organisation`,
so a vowel-initial name read "a Acme field service engineer" — now an authored `organisation.article`; the
commitment pattern interpolated the name unquoted (now `regexp.QuoteMeta`); the vocabulary validation tests
would have passed vacuously once a new required field existed, because every fixture lacked it; and boundary
fixtures ("the alias must not fire inside a longer word") silently stopped testing anything once the alias
changed, until they were remapped too.

**The guard.** `pkg/deployment/neutrality_test.go` fails CI if the original organisation's name appears
anywhere in the tree, or its product names outside `Docs/` (the records keep product names, with the
organisation redacted to `[vendor]`). It stores FNV-64 hashes, not the names, so the guard does not itself
reintroduce them.

**What this does not do.**
- **Git history** still contains the original names (≈112 commits on the remote). Removing them means a
  history rewrite and force-push — a separate, irreversible decision.
- **Catalogue codes** in the placeholder parts list and the terminology rule's examples (`CL-2`, `OC-400`,
  `R-50x8`, `TM-2`, …) and the consumable name *Processing Assembly* were kept: they name no organisation,
  and replacing them would have broken the token-for-token remap the tests rely on. A deployment declares
  its own in its overlay; the placeholder could neutralise them in a follow-up.
- **The domain** (electroporation, transfection, a Windows-based instrument UI) is still built into routing
  keywords and examples. That is science several manufacturers share, not vendor identity; a deployment in
  another domain would revisit `pkg/retrieval/gating.go`, `pkg/rag/primer.go` and the clarify rules.

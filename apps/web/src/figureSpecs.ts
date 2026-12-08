// Aliased, grounded specs for curated figure regions — resolved, never hardcoded (see figureRegions.ts).
//
// BUSINESS PURPOSE: a FigureRegion may carry a `spec` ALIAS (a stable key like "current-sensor"), never a
// verbatim value. The value + citation live in a LOCAL, git-ignored map (figureSpecs.local.ts), the same way a
// document's content lives in the local corpus and is referenced by id — so a part number lifted from an Acme
// service manual is NEVER committed to the repo, and a missing value simply renders no spec (labels still show).
// This file is committed; it holds only the resolver + the OPTIONAL loader. The values are the operator's, local.
// CRITICALITY: MED — no secrets here, but it is the seam that keeps corpus content out of version control.
// DEPENDENCIES: figureSpecs.local.ts (git-ignored, optional; see figureSpecs.local.example.ts for the shape).

// A grounded spec surfaced for a reticled component: the value the FSE reads, plus the manual it is cited from.
export interface FigureSpec {
  value: string; // e.g. a part number / rating / manufacturer — GROUNDED, quoted from the cited manual
  source: string; // the manual the value is cited from (its citation)
}

// resolveSpec is the pure lookup (unit-tested): an alias + a spec map → the spec, or undefined when the alias is
// absent/unset. Kept separate from the loader below so it can be tested without the git-ignored local file.
export function resolveSpec(
  specs: Record<string, FigureSpec>,
  alias: string | undefined,
): FigureSpec | undefined {
  return alias ? specs[alias] : undefined;
}

// Load the OPTIONAL local map if the operator has created it. import.meta.glob returns {} when the file is
// absent (fresh clone / CI), so this never breaks the build — the app just renders labels without specs.
const localModules = import.meta.glob<{ FIGURE_SPECS?: Record<string, FigureSpec> }>(
  "./figureSpecs.local.ts",
  { eager: true },
);
const LOADED_SPECS: Record<string, FigureSpec> =
  Object.values(localModules)[0]?.FIGURE_SPECS ?? {};

// specForAlias resolves against the loaded local map — undefined when there is no local file or no such alias.
export function specForAlias(alias: string | undefined): FigureSpec | undefined {
  return resolveSpec(LOADED_SPECS, alias);
}

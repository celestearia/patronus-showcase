# Docs — taxonomy & discipline

Single source of truth for **where every document lives** and the rules that keep it
tidy. Every non-source, non-code artifact belongs in exactly one category below, and
every category folder carries its own catalog (`README.md`).

> [!IMPORTANT]
> This taxonomy is **enforced** — by the doc-discipline rules in
> [`conventions.md`](conventions.md) §3, by the development
> tooling, and by
> a git hook that blocks docs written outside the taxonomy. Do not add loose `.md` files
> to `Docs/` root or to `services/`, `prototype/`, etc.

## Categories

| Folder | What lives here | Catalog |
| :-- | :-- | :-- |
| [`adr/`](adr/README.md) | **Keystone** architecture decisions only (foundational, expensive to reverse) | ✓ |
| [`design/`](design/README.md) | Design docs — split into `ux/`, `ui/`, `architecture/` | ✓ |
| [`infrastructure/`](infrastructure/README.md) | Inventory of methods, dependencies, schema, contracts | ✓ |
| [`security/`](security/README.md) | Security design — prompt injection, trust boundaries, security contracts | ✓ |
| `evidence/` | Evidence of build slices (proof a slice works) | ✓ |
| [`plans/`](plans/README.md) | Proposals & plans — split into `design/`, `infra/`, `security/` | ✓ |
| `spikes/` | Timeboxed technical investigations (harness + fixtures + report) | ✓ |
| [`templates/`](templates/README.md) | Canonical doc templates | ✓ |
| `archive/` | Superseded / withdrawn documents (kept for history) | ✓ |


> **User documentation is not in this taxonomy.** Everything under `Docs/` is an engineering record,
> written for whoever builds and maintains Patronus. The guide written for the Field Service Engineer
> who *uses* it ships with the product and lives at [`UserGuide/`](../UserGuide/README.md). Do not file
> product documentation here, and do not file engineering records there.
`conventions.md` stays at `Docs/` root as the cross-cutting engineering standard.

## Where does a document go? (classification guide)

- A **keystone** decision (shapes the whole system, costly to reverse) → `adr/`.
  A technology pick, feature, or process decision is **not** keystone → file it by
  domain (`infrastructure/`, `design/…`, `plans/…`), not in `adr/`.
- **UX / interaction** → `design/ux/`; **visual / component** → `design/ui/`;
  **system/architecture** design → `design/architecture/`.
- **Methods, dependencies, schema, API/data contracts** → `infrastructure/`.
- **Security** design, threat models, prompt-injection defenses, security contracts → `security/`.
- A **proposal or plan** → `plans/{design,infra,security}/`.
- **Proof a build slice works** (logs, measurements, screenshots) → `evidence/`.
- A **spike** (timeboxed investigation with a harness) → `spikes/`.
- Something **superseded** → `archive/` (never delete history; move it).

## Discipline (prevents drift)

1. **One home.** Every doc lives in exactly one category; nothing loose in `Docs/` root
   (except `conventions.md` and this file).
2. **Catalogued.** When you add/move a doc, update that folder's `README.md` catalog.
3. **Templated.** Start every doc from its template in [`templates/`](templates/README.md).
4. **Named** in kebab-case; **status** declared (frontmatter for ADRs/plans, a Status line otherwise).
5. **Reclassify, don't delete.** If an `adr/` entry turns out not to be keystone, move it
   to its domain folder and leave a tombstone row in [`adr/README.md`](adr/README.md).

# An instrument/part schema — four related tables instead of five scattered lists

**Status**: SHIPPED (2026-09-18). Built as §12 revised it; the deltas from this document are recorded in §13.
**Date**: 2026-09-18.
**Relates to**: [`canonical-part-locators.md`](canonical-part-locators.md) (a different axis — where a
thing sits in a DOCUMENT, not what it is) · commit `395b8c4` (the 73-part registry this turns into rows).

## 1. The problem: the taxonomy exists, scattered

Patronus already "knows" that Arbor is a line containing Aspen/Spruce/Ginkgo/Vine, and that a CMOS battery is a
part. That knowledge lives in five unrelated places, with no ids and nothing keeping them consistent:

| where | what it encodes |
| :-- | :-- |
| `pkg/rag/clarify.go:92` | `discriminatingInstruments = [Ginkgo Spruce Vine Aspen Dogwood Maple Bioanalyzer]` |
| `pkg/rag/clarify.go:98` | `expertFlow = [Aspen Spruce Ginkgo Vine]` — the family, as a second overlapping slice |
| `pkg/rag/condense.go:166` | casing rules as string surgery (`aspen` → `Aspen`) |
| `pkg/gorag/schematics.go` | **73 parts + aliases + figures, generated into Go source** |
| `apps/web/src/figureRegions.ts` | part labels again (`"CMOS battery"`, `"Pump"`, `"Current sensor"`) — keyed by image filename, no id linking them to the 73 above |

Adding an instrument today means finding all five. `expertFlow ⊂ discriminatingInstruments` is the family
relationship, written twice as slices that can silently diverge.

## 2. The shape — relational, not one nested table

Four tables. The hierarchy survives where it is real (a family contains instruments), but parts are their
own table and an instrument references them **by id**:

```text
families ──< instruments ──< instrument_parts >── parts
  Arbor         Vine                                CMOS Battery
                 Ginkgo                                Pump Assembly
```

`instrument_parts` is a join table because the relationship is many-to-many: a CMOS battery is fitted in
several instruments, and each instrument has many parts. Modelling it as a column on either side would
force a duplicate row for every instrument that shares a part.

## 3. Schema

```sql
CREATE TABLE families (                   -- Arbor, Standalone
  id    TEXT PRIMARY KEY,                 -- "arbor"
  name  TEXT NOT NULL                     -- "Arbor"
);

CREATE TABLE instruments (
  id         TEXT PRIMARY KEY,            -- "vine"
  name       TEXT NOT NULL,               -- "Vine"
  family_id  TEXT NOT NULL REFERENCES families(id),
  aliases    TEXT NOT NULL DEFAULT '[]'   -- JSON, lowercase: ["vine"]
);

CREATE TABLE parts (
  id       TEXT PRIMARY KEY,              -- "cmos-battery"
  name     TEXT NOT NULL,                 -- "CMOS Battery"
  aliases  TEXT NOT NULL DEFAULT '[]'     -- ["cmos battery", "cmos"]
);

-- A figure belongs to a (part, instrument) PAIR, not to a part. Measured: 8 of the 73 parts are
-- photographed in more than one instrument's manual, and the registry stores ONE image for each — so a
-- Vine backup-power-supply question is answered today with the Aspen manual's photograph. A NULL
-- instrument_id means "this figure depicts the part generally" and is the fallback, which is what the
-- 42 unattributed parts get.  (See §12, review Flaw 1 — confirmed with evidence.)
CREATE TABLE part_figures (
  part_id       TEXT NOT NULL REFERENCES parts(id) ON DELETE CASCADE,
  instrument_id TEXT REFERENCES instruments(id),   -- NULL = generic
  image         TEXT NOT NULL,             -- figure filename; must exist in the corpus
  kind          TEXT NOT NULL DEFAULT 'photo',     -- 'drawing' | 'photo'
  evidence      TEXT NOT NULL,             -- 'document_provenance' | 'curated'
  PRIMARY KEY (part_id, instrument_id, image)
);

CREATE TABLE instrument_parts (
  instrument_id TEXT NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
  part_id       TEXT NOT NULL REFERENCES parts(id)       ON DELETE CASCADE,
  evidence      TEXT NOT NULL,            -- 'document_provenance' | 'curated'
  PRIMARY KEY (instrument_id, part_id)
);
CREATE INDEX idx_instrument_parts_part ON instrument_parts(part_id);
```

`evidence` records HOW the link is known. A part photographed in a Vine manual is evidence it is fitted to
the Vine — not a statement that it is fitted nowhere else. Without that column a derived link reads as an
asserted fact, which is how the wrong "CMOS battery" row survived in the old registry.

## 4. Where the rows come from

Nothing here needs a new model pass — every value already exists:

| table | rows | source |
| :-- | --: | :-- |
| `families` | 2 | Arbor (from `expertFlow`) + Standalone (the remainder) |
| `instruments` | 7 | the two `clarify.go` slices, merged |
| `parts` | 73 | `schematics.go`, itself derived from the vision pass |
| `part_figures` | 117 (73 generic + 44 instrument-scoped) | the source document of each figure |

**`instrument_parts` starts sparse and that is correct.** Measured by the generator that emits the data
(`build_taxonomy.py`, which attributes a figure only when the SOURCE DOCUMENT's filename or title names an
instrument): of the 73 parts, 22 are tied to exactly one instrument, **8 appear across several**, and 43
have no instrument derivable at all
— a part photographed in a generic repair sheet names no instrument. Leaving those unlinked is the honest
state; inventing the link is the failure this schema exists to prevent. Links can be added later, by
evidence, without touching the shape.

## 5. What it retires, in order

1. **Create and populate.** No behaviour change; the tables simply exist and are verifiable.
2. **`schematics.go` reads the table** instead of being generated Go. Its tests become data assertions.
3. **`clarify.go` and `condense.go` read the table** instead of their literals — the actual drift fix.
4. Anything further (scoping retrieval by instrument, a browse UI) is a separate decision.

Step 3 carries the most risk: those literals are load-bearing for the clarify gate, so it ships only with
a parity assertion that the table returns byte-identical lists before either literal is deleted.

## 6. Invariants to test

- every `instruments.family_id` resolves; every `instrument_parts` pair resolves on both sides
- no alias is shared by two instruments, or by two parts (a collision is a silent wrong answer — the
  schematic pass hit this once, when a garbled "processory assembly" normalised onto the real
  "Processing Assembly")
- every `part_figures.image` names a figure that exists in the corpus; every part has at least one row
  (a part with no figure at all is a registry bug, not a sparse link)
- `instrument_parts` may be sparse, but never links an id that is absent from its table
- **parity**: the table reproduces `discriminatingInstruments`, `expertFlow` and `SchematicForQuery`
  exactly, before any literal is removed

## 7. Where it lives — Git, not a database (REVISED after §12)

The original §7 answered "which of our two databases?" and picked the gateway DB. That was the wrong
question. The taxonomy is not *derived* from anything: we author it. Authored data belongs in version
control, where a change is a reviewable diff — the same reason `schematics.go` is a committed Go literal
today and not a generated artifact.

So: **the source of truth is a JSON file in the repo, embedded into the binary and loaded into memory once.**

| | |
| :-- | :-- |
| source of truth | `pkg/gorag/taxonomy/*.json` — committed, `//go:embed`ed, reviewable as a diff |
| runtime access | parsed once into a `TaxonomyRegistry` struct; every lookup is an in-memory map hit |
| the corpus snapshot | gets a **mirror**, written by `snapshot-refresh` from the same JSON — derived, disposable, for offline joins against `chunks` and `doc_tables` only |

Three things this settles that a database home does not:

- **No rebuild can lose it.** A wiped snapshot re-seeds from the embedded JSON. A wiped gateway DB is
  irrelevant. There is no seeder to forget to run.
- **No package inversion.** `pkg/rag` imports no storage layer and needs no file present at runtime, so
  `cmd/rag`, `cmd/reembed`, `cmd/tables`, `clarify_test.go` and the spike harnesses keep working
  unchanged. (Verified: nothing under `cmd/` imports `pkg/storage` today.)
- **It cannot live under `data/`.** `.gitignore:23` ignores `/data/` wholesale, so
  `data/taxonomy/*.json` — the review's proposed path — would not be version-controlled at all.

One boundary the seeder must respect: part **names and aliases** are already public in `schematics.go`
and are fine to commit; part **numbers and vendor specs** are not. `figureSpecs.local.ts` is git-ignored
for exactly that reason, and the taxonomy keeps the same split — a `spec` alias in Git, its value local.

## 8. Open questions

- **Is step 3 worth the risk now?** A safer variant ships 1–2 and leaves the clarify literals alone until
  there is a second consumer. This is the only genuinely open call in the plan.
- **Do parts need an instrument at all for the Canvas?** Today `SchematicForQuery` matches on part alias
  alone and ignores the instrument. `instrument_parts` only earns its place when something reads it —
  scoping a Vine question away from a Ginkgo figure is the obvious first consumer, but it is step 4, not now.

## 9. What it looks like populated

```sql
-- families
('arbor','Arbor')  ('standalone','Standalone')

-- instruments
('vine','Vine','arbor','["vine"]')   ('ginkgo','Ginkgo','arbor','["ginkgo"]')  …  ('maple','Maple','standalone',…)

-- parts
('cmos-battery','CMOS Battery','["cmos battery","cmos"]')
('pump-assembly','Pump Assembly','["pump assembly","pump"]')

-- part_figures (instrument_id NULL = the generic figure, used when nothing better is scoped)
('cmos-battery', NULL,  'SW3.1_Upgrade_Instructions-…-007-028.jpg', 'photo', 'curated')
('pump-assembly','spruce', 'Arbor_Pump_Assembly_…-001-004.jpg',       'photo', 'document_provenance')
('pump-assembly','vine', 'MAN_60016_VINE_Operation_Manual_…jpg',     'photo', 'document_provenance')

-- instrument_parts (sparse by design)
('vine','pinch-valve','document_provenance')
('spruce','processing-assembly','document_provenance')
```

The queries this makes possible, none of which are expressible against five Go slices:

```sql
-- the figure for this part on THIS instrument, falling back to the generic one (never to another
-- instrument's photo, and never to nothing) — the 3-level resolution the review asked for, without
-- inventing a family-common claim for the 42 unattributed parts:
SELECT image FROM part_figures
  WHERE part_id = 'backup-power-supply' AND instrument_id IN ('vine', NULL)
  ORDER BY instrument_id IS NULL      -- exact instrument first, generic second
  LIMIT 1;

-- which instruments share this part?  (7 parts do)
SELECT i.name FROM instruments i
  JOIN instrument_parts ip ON ip.instrument_id = i.id
  WHERE ip.part_id = 'processing-assembly';

-- the Arbor line, without a second hand-maintained slice
SELECT name FROM instruments WHERE family_id = 'arbor';
```

## 10. Out of scope

The corpus does contain genuine graph structure — wire run lists transcribe connector-to-connector edges
(`AC_OK+ · J3_RGB-1 · VIOLET · JDIO1_SBC-6`), about 4 lists across 12 figures. **That is left exactly as
it is.** It lives inside figures and tables, it is small, and it is unrelated to the problem here, which is
that the encompassing structure is scattered. Arranging the taxonomy neither needs nor disturbs it.

---

## 11. Architectural Review & Counter-Proposal (2026-09-18)

### 11.1 Executive Assessment & Foundational Re-Alignment

The proposal correctly identifies a real maintenance problem in Patronus: domain knowledge about [vendor] hardware is currently duplicated across five decoupled locations:
1. Module discrimination in `pkg/rag/clarify.go:92` (`discriminatingInstruments`)
2. Family groupings in `pkg/rag/clarify.go:98` (`expertFlow`)
3. Ad-hoc regex string surgery in `pkg/rag/condense.go:166` (`instrumentModelRe`, `soleInstrument`)
4. Static Go slice generation in `pkg/gorag/schematics.go:50` (73 hardware parts)
5. Frontend coordinate reticles in `apps/web/src/figureRegions.ts`

*(Note: The proposal's citation of `pkg/rag/entity.go` as a "third taxonomy registry" is a slight misclassification; `entity.go` builds a dynamic runtime index of case numbers and document codes from ingested text chunks, rather than encoding static hardware taxonomy).*

#### Re-Evaluating `instrument_parts` Under the User Directive
A previous review suggested shelving `instrument_parts` as YAGNI under the assumption that the UI only needed flat query-to-part matching (`SchematicForQuery`). **That assumption was overturned by the user's directive:**
> *"there is a real need for it, because we will be sooon building the vector schematics for the instruments. The data needs a home"*

When building vector schematics for physical instruments (such as Arbor Aspen, Spruce, Ginkgo, and Vine), `instrument_parts` is **not dead weight**—it is the foundational relational spine. An interactive vector schematic requires knowing which physical parts belong to which specific instrument chassis, boards, or fluidics lines, what their spatial coordinates are, and how they map to service procedures.

However, while the proposal's premise to unify hardware taxonomy is justified, **its architectural execution contains fatal design choices**—chief among them the decision in Section 7 to place authoritative domain taxonomy into `data/patronus-gateway.sqlite3`.

### 11.2 Fatal Architectural Flaw: Where the Data Lives (Section 7)

Section 7 makes the following claim:
> *"The corpus snapshot is rebuilt from scratch by `snapshot-refresh`... The moment `clarify.go` stops carrying `discriminatingInstruments`, the table becomes the source of truth for which instruments exist — and a source of truth that a routine rebuild deletes is a data-loss bug... So the taxonomy belongs in the gateway database (`data/patronus-gateway.sqlite3`)."*

This conclusion represents a critical architectural inversion that violates NASA/JPL reliability rules, breaks clean package decoupling, and contradicts ADR-0005.

```mermaid
flowchart TD
    subgraph Proposed_Architecture["Proposed (Flawed)"]
        GW_DB[("patronus-gateway.sqlite3\n(User Sessions, FSE Profiles)")]
        RAG_PKG["pkg/rag & pkg/gorag\n(Pure Compute Engines)"]
        OFFLINE["Offline CLIs & Tests\n(cmd/rag, cmd/reembed, go test)"]

        GW_DB -->|Forces Dependency & I/O| RAG_PKG
        GW_DB -.->|Breaks without Gateway DB| OFFLINE
    end

    subgraph Recommended_Architecture["Recommended (Clean Separation)"]
        GIT_SRC["Git Source Artifacts\n(data/taxonomy/*.json)"]
        INGEST["services/ingest & SnapshotWriter\n(Deterministic Build)"]
        CORPUS_DB[("data/patronus_corpus.db\n(Read-Only Snapshot)")]
        STORE["rag.Store\n(In-Memory Taxonomy & Vectors)"]
        SESS_DB[("patronus-gateway.sqlite3\n(Mutable Sessions Only)")]

        GIT_SRC -->|Compile & Seed| INGEST
        INGEST -->|Write Snapshot| CORPUS_DB
        CORPUS_DB -->|Load Once at Boot| STORE
        STORE -->|Zero-Alloc Lookups| RAG_PKG
        SESS_DB -->|ADR-0005 Boundary| GW_SESS["User Session State Only"]
    end
```

#### Why Storing Hardware Taxonomy in `patronus-gateway.sqlite3` Fails

1. **Violation of ADR-0005 & Storage Domain Boundaries**:
   ADR-0005 explicitly partitions system storage:
   - `patronus-gateway.sqlite3` is Go-owned, mutable, transactional storage for **ephemeral user session state**: `chat_sessions`, `chat_messages`, `chat_archives`, `fse_profiles`, and `user_settings`.
   - Medical device hardware specifications, instrument models, and vector schematics are **authoritative engineering domain knowledge**, not user session state.
   - If an engineer wipes the gateway database to clear chat histories, resets a testing environment, or deploys to a new machine, the entire instrument taxonomy and schematic definitions would be wiped out.

2. **Package Dependency Inversion & Test Crippling**:
   - Currently, `pkg/rag` is a pure, self-contained computational engine. It performs exact cosine similarity, entity resolution, and clarify gating with zero dependencies on `pkg/storage`.
   - Moving taxonomy into `patronus-gateway.sqlite3` forces `pkg/rag` to import `pkg/storage` (or pass open SQL handles through all constructor chains).
   - Every offline CLI tool (`cmd/rag`, `cmd/reembed`, `cmd/tables`), benchmark harness (`spike_16`, `spike_19`, `spike_20`, `spike_24`), and unit test (`clarify_test.go`) would now fail unless a gateway SQLite database with applied migrations is mounted. Unit tests that currently run in 50µs would require disk I/O, SQLite schema setup, and migration overhead.

3. **The "Data-Loss" Fallacy**:
   - The author argues that keeping taxonomy in `patronus_corpus.db` causes data loss because `snapshot-refresh` rebuilds the file from scratch.
   - **This is backwards**: Storing authoritative domain knowledge *only* inside a live SQLite database file via an ad-hoc migration or seeder is where real data loss happens. It cannot be reviewed in pull requests, cannot be diffed across Git branches, cannot be rolled back safely, and is vulnerable to DB file corruption.
   - **The true single source of truth belongs in version control**: Declarative source files (e.g. `data/taxonomy/instruments.json`, `data/taxonomy/parts.json`) committed to Git.
   - During `snapshot-refresh` or `cmd/ingest`, the seeder compiles these versioned JSON files directly into `data/patronus_corpus.db`, exactly how `doc_tables` is handled.
   - Rebuilding the snapshot is then **100% deterministic and reproducible** from Git. No data is ever lost.

### 11.3 Schema Critique: Adapting for Vector Schematics & Resolving Sparsity

The proposal defines four tables:
```sql
CREATE TABLE families ( id TEXT PRIMARY KEY, name TEXT NOT NULL );
CREATE TABLE instruments ( id TEXT PRIMARY KEY, name TEXT NOT NULL, family_id TEXT NOT NULL REFERENCES families(id), aliases TEXT NOT NULL DEFAULT '[]' );
CREATE TABLE parts ( id TEXT PRIMARY KEY, name TEXT NOT NULL, aliases TEXT NOT NULL DEFAULT '[]', image TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL DEFAULT 'photo' );
CREATE TABLE instrument_parts ( instrument_id TEXT NOT NULL, part_id TEXT NOT NULL, evidence TEXT NOT NULL, PRIMARY KEY (instrument_id, part_id) );
```

#### Flaw 1: Raster Image Coupled Directly to `parts`
In the proposed schema:
```sql
image TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL DEFAULT 'photo'
```
This is directly copied from the existing `schematics.go` struct. It makes the assumption that a physical part (e.g. `cmos-battery`, `pump-assembly`) has **one single global photograph or drawing** across all instruments.
- In reality, an Aspen power supply or door microswitch does not have the same image or vector placement as an Spruce or Vine power supply.
- Placing `image` on `parts` makes it impossible to link instrument-specific visuals to parts.

#### Flaw 2: Missing the Structure for Vector Schematics
To accommodate vector schematics, the schema must represent:
1. **Schematics / Diagrams**: An instrument has multiple schematic views (e.g., *Chassis Exterior*, *Main PCB & DAQ Board*, *Fluidics & Tubing Path*). Each schematic has an SVG vector asset or canvas template and a `viewBox`.
2. **Schematic Component Placements**: A part placed on a schematic view has coordinates (`x`, `y`, `width`, `height`), a visual `layer` (e.g. `chassis`, `board`, `fluidics`), a schematic callout label (e.g. `J3`, `BAT1`, `PUMP`), and optional pin/port connections.

#### Flaw 3: The 57% Sparsity Trap (42 Unlinked Parts)
The proposal explicitly states:
> *"42 have no instrument derivable at all — a part photographed in a generic repair sheet names no instrument. Leaving those unlinked is the honest state..."*

Then in Section 9, it showcases queries like:
```sql
SELECT p.name, p.image FROM parts p
  JOIN instrument_parts ip ON ip.part_id = p.id
  WHERE ip.instrument_id = 'vine';
```
**The Failure**: If an FSE asks *"How do I replace the microswitch on the Vine?"*, and retrieval uses the above query to locate schematic visuals for the Vine, **the microswitch will NOT be returned**. Because its figure came from a generic repair document, it has no entry in `instrument_parts`.
Strict relational joining causes **57% of our hardware parts to become invisible ghosts** when querying an instrument.

**The Solution**: Hierarchical fallback semantics must be formalized in the data model:
1. Level 1: `instrument_parts` (exact instrument-specific component, part number, and vector placement).
2. Level 2: `family_parts` or `is_family_common` (shared across the family, e.g. Arbor Flow line).
3. Level 3: `unscoped / generic` (corpus-wide fallback to service bulletin figures).

### 11.4 Proposed Extended Schema for Vector Schematics

The schema below satisfies both the unifying taxonomy requirement and the user's vector schematic foundation:

```mermaid
erDiagram
    FAMILIES ||--o{ INSTRUMENTS : contains
    INSTRUMENTS ||--o{ SCHEMATICS : has
    INSTRUMENTS ||--o{ INSTRUMENT_PARTS : specifies
    PARTS ||--o{ INSTRUMENT_PARTS : bound_to
    SCHEMATICS ||--o{ SCHEMATIC_COMPONENTS : locates
    PARTS ||--o{ SCHEMATIC_COMPONENTS : visually_grounded_by

    FAMILIES {
        string id PK "e.g. arbor, standalone"
        string name "e.g. Arbor"
    }

    INSTRUMENTS {
        string id PK "e.g. vine, ginkgo, spruce, aspen"
        string name "e.g. Vine"
        string family_id FK
        string aliases_json "['vine', 'arbor vine']"
    }

    PARTS {
        string id PK "e.g. cmos-battery, microswitch"
        string name "e.g. CMOS Battery"
        string aliases_json "['cmos battery', 'cmos']"
        string default_image "Fallback corpus figure filename"
        string default_kind "photo | drawing"
        boolean is_family_common "True if applies across family"
    }

    INSTRUMENT_PARTS {
        string instrument_id PK, FK
        string part_id PK, FK
        string part_number "Grounded OEM part # (if known)"
        string evidence "document_provenance | curated | cad_spec"
        string notes "Service notes"
    }

    SCHEMATICS {
        string id PK "e.g. vine-main-board, aspen-fluidics"
        string instrument_id FK
        string name "e.g. Vine Processing Board & Power"
        string kind "vector_svg | grounded_composite"
        string asset_uri "Path to SVG or canvas asset"
        string viewbox "0 0 1000 800"
        string layer_names_json "['board', 'wiring', 'fluidics']"
    }

    SCHEMATIC_COMPONENTS {
        string id PK "UUID or schematic_id:callout"
        string schematic_id FK
        string part_id FK
        string callout_label "e.g. BAT1, J3, P1"
        float x "Normalized or SVG coordinate"
        float y "Normalized or SVG coordinate"
        float width "Bounding width"
        float height "Bounding height"
        string layer "Target SVG layer"
        string spec_alias "Alias into figureSpecs"
    }
```

#### SQL DDL Specification

```sql
-- 1. Hardware families
CREATE TABLE families (
  id          TEXT PRIMARY KEY,               -- 'arbor', 'standalone'
  name        TEXT NOT NULL                   -- 'Arbor', 'Standalone'
);

-- 2. Physical instruments
CREATE TABLE instruments (
  id          TEXT PRIMARY KEY,               -- 'vine', 'ginkgo', 'spruce', 'aspen'
  name        TEXT NOT NULL,                  -- 'Vine'
  family_id   TEXT NOT NULL REFERENCES families(id),
  aliases     TEXT NOT NULL DEFAULT '[]'      -- JSON lowercase array: '["vine"]'
);

-- 3. Canonical part definitions
CREATE TABLE parts (
  id                TEXT PRIMARY KEY,         -- 'cmos-battery', 'microswitch'
  name              TEXT NOT NULL,            -- 'CMOS Battery'
  aliases           TEXT NOT NULL DEFAULT '[]',-- JSON lowercase: '["cmos battery", "cmos"]'
  default_image     TEXT NOT NULL DEFAULT '', -- Fallback figure for general answers
  default_kind      TEXT NOT NULL DEFAULT 'photo', -- 'drawing' | 'photo'
  is_family_common  INTEGER NOT NULL DEFAULT 0 -- 1 if shared across family without distinction
);

-- 4. Instrument-Part relationship (The relational spine for vector schematics)
CREATE TABLE instrument_parts (
  instrument_id TEXT NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
  part_id       TEXT NOT NULL REFERENCES parts(id)       ON DELETE CASCADE,
  part_number   TEXT NOT NULL DEFAULT '',     -- Grounded OEM/service part #
  evidence      TEXT NOT NULL,                -- 'document_provenance' | 'curated' | 'cad'
  PRIMARY KEY (instrument_id, part_id)
);
CREATE INDEX idx_instrument_parts_part ON instrument_parts(part_id);

-- 5. Vector schematics container (The home for instrument vector layouts)
CREATE TABLE schematics (
  id             TEXT PRIMARY KEY,            -- 'vine-system-board', 'aspen-fluidics'
  instrument_id  TEXT NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
  title          TEXT NOT NULL,               -- 'Vine System Board 2 Layout'
  kind           TEXT NOT NULL DEFAULT 'vector_svg', -- 'vector_svg' | 'composite_figure'
  asset_uri      TEXT NOT NULL,               -- 'schematics/vine_system_board.svg'
  viewbox        TEXT NOT NULL DEFAULT '0 0 1000 800', -- SVG coordinate space
  layers         TEXT NOT NULL DEFAULT '["default"]'  -- JSON array of layer IDs
);
CREATE INDEX idx_schematics_instrument ON schematics(instrument_id);

-- 6. Spatial components placed within vector schematics
CREATE TABLE schematic_components (
  id             TEXT PRIMARY KEY,            -- 'vine-system-board:cmos-battery'
  schematic_id   TEXT NOT NULL REFERENCES schematics(id) ON DELETE CASCADE,
  part_id        TEXT NOT NULL REFERENCES parts(id)       ON DELETE CASCADE,
  callout_label  TEXT NOT NULL DEFAULT '',    -- 'BT1', 'J3', 'PUMP-1'
  x              REAL NOT NULL,               -- Vector X coordinate
  y              REAL NOT NULL,               -- Vector Y coordinate
  width          REAL NOT NULL,               -- Vector width
  height         REAL NOT NULL,               -- Vector height
  layer          TEXT NOT NULL DEFAULT 'default',
  spec_alias     TEXT NOT NULL DEFAULT ''     -- Cross-ref to figureSpecs
);
CREATE INDEX idx_schematic_components_part ON schematic_components(part_id);
```

### 11.5 Runtime Performance & Rollout Analysis (Section 5 Critique)

Section 5 proposes:
> 1. *Create and populate.*
> 2. *`schematics.go` reads the table instead of being generated Go.*
> 3. *`clarify.go` and `condense.go` read the table instead of their literals.*

#### The Danger in Step 3: SQL in the Fast Query Path
In `pkg/rag/clarify.go`:
```go
func instrumentsIn(text string) []string {
    low := strings.ToLower(text)
    var found []string
    for _, inst := range discriminatingInstruments {
        if strings.Contains(low, strings.ToLower(inst)) {
            found = append(found, inst)
        }
    }
    return found
}
```
`instrumentsIn` is called **repeatedly** on the query string and across all candidate chunk texts during retrieval.
In `pkg/rag/condense.go`:
`soleInstrument` runs on every follow-up query to check for instrument mentions across historical turns.

If Step 3 introduces SQLite queries to evaluate `instrumentsIn` or `soleInstrument` on each turn or chunk:
- It introduces database connection contention, locks, and query serialization into what is currently an in-memory, sub-millisecond function.
- It violates NASA/JPL Rule 3 (Target <60 lines per function, simple control flow) by replacing a simple 5-line string loop with error-checked SQL queries, row scanners, and connection life-cycle handlers.

#### The Zero-Cost Clean In-Memory Pattern
The taxonomy should not be queried from SQLite per-request. Instead:
1. The snapshot database `patronus_corpus.db` stores the tables.
2. When `pkg/rag.LoadSnapshot` runs at startup, it loads the taxonomy tables into an in-memory `TaxonomyRegistry` attached to `rag.Store` (identical to how `EntityRegistry` is built).
3. `clarify.go` and `condense.go` read from the fast in-memory slices/maps on `Store`.
4. Standalone unit tests continue to pass with a zero-allocation mock or default struct, without needing SQLite files.

### 11.6 Detailed Comparison Matrix

| Evaluation Dimension | Proposal (`instrument-part-taxonomy.md`) | In-Memory / Snapshot Seeder (Counter-Proposal) | Verdict & Rationale |
| :--- | :--- | :--- | :--- |
| **Storage Location** | `patronus-gateway.sqlite3` (mutable session store) | `data/patronus_corpus.db` (seeded from Git source files) | **Counter-Proposal**. Conforming with ADR-0005. Domain data does not belong in user session storage. |
| **Data Durability & Rebuilds** | Vulnerable if user session DB is cleared; seeder is run once out-of-band | 100% reproducible; rebuilds compile from Git source directly into snapshot | **Counter-Proposal**. Single source of truth in Git prevents any data-loss during re-ingest. |
| **Vector Schematic Support** | ❌ None. Hardcodes single raster `image` on `parts` | ✅ Fully modeled via `schematics` and `schematic_components` | **Counter-Proposal**. Directly fulfills the user's vector schematic roadmap. |
| **57% Sparsity Handling** | ❌ None. 42 parts become unreachable under instrument joins | ✅ 3-tier fallback (Instrument Placement → Family Common → Generic Fallback) | **Counter-Proposal**. Prevents FSE false negatives on service bulletin parts. |
| **Package Decoupling** | ❌ Inverted. `pkg/rag` depends on `pkg/storage` & active SQLite | ✅ Pure. `pkg/rag` loads in-memory struct from snapshot at boot | **Counter-Proposal**. Keeps offline CLIs (`cmd/rag`), spike harnesses, and unit tests fast and isolated. |
| **Runtime Latency** | Potential SQL queries on text matching paths | Zero-alloc in-memory slice/regex scans (sub-microsecond) | **Counter-Proposal**. Follows NASA/JPL simplicity and performance constraints. |

### 11.7 Concrete Implementation Roadmap

```mermaid
flowchart LR
    Phase1["Phase 1: Declarative Spec in Git\n(data/taxonomy/*.json)"]
    Phase2["Phase 2: Snapshot Ingest & Seeder\n(patronus_corpus.db DDL & Tables)"]
    Phase3["Phase 3: In-Memory Store Integration\n(rag.TaxonomyRegistry)"]
    Phase4["Phase 4: Vector Schematic Canvas\n(SVG + Reticle Rendering)"]

    Phase1 --> Phase2 --> Phase3 --> Phase4
```

#### Phase 1: Declarative Source in Git
1. Create `data/taxonomy/instruments.json` and `data/taxonomy/parts.json`.
2. Populate the 7 instruments, 2 families, and 73 parts extracted from `schematics.go`.
3. Mark the 25 verified instrument parts, 7 multi-instrument parts, and flag the remaining 42 as `is_family_common = true`.

#### Phase 2: Snapshot Ingest & Seeding
1. Add taxonomy tables (`families`, `instruments`, `parts`, `instrument_parts`, `schematics`, `schematic_components`) to `pkg/ingest/store.go`.
2. Update the snapshot writer (`cmd/ingest` and `tables --sync`) to parse `data/taxonomy/*.json` and seed them into `data/patronus_corpus.db`.
3. Verify that running a full re-ingest or snapshot refresh preserves 100% of taxonomy rows deterministically.

#### Phase 3: In-Memory Store Integration & Parity Verification
1. Add `TaxonomyRegistry` to `pkg/rag/corpus.go`:
   ```go
   type TaxonomyRegistry struct {
       Families            []Family
       Instruments         []Instrument
       Parts               map[string]Part
       InstrumentParts     map[string][]string // instrument_id -> []part_id
       SchematicComponents map[string][]SchematicComponent
   }
   ```
2. Run a strict parity test: assert that `TaxonomyRegistry` produces byte-identical results to `discriminatingInstruments`, `expertFlow`, and `SchematicForQuery` before any legacy literal is removed.
3. Migrate `clarify.go`, `condense.go`, and `gorag/schematics.go` to consume `store.Taxonomy()`.

#### Phase 4: Vector Schematic Integration (Canvas & Frontend)
1. Add SVG layout assets for the instruments under `assets/schematics/` (e.g. `vine_chassis.svg`, `aspen_pcb.svg`).
2. Populate `schematics` and `schematic_components` with component bounding coordinates and callout IDs.
3. Extend `CanvasDirective` in `apps/web/src/types.ts` to support vector schematics:
   ```typescript
   export type CanvasDirective =
     | { kind: "schematic"; figure: Figure; part: string }
     | { kind: "vector_schematic"; schematicId: string; activePartId: string; svgAsset: string; callout: string }
     | { kind: "table"; table: CanvasTable };
   ```
4. Render the vector canvas in `apps/web/src/Canvas.tsx` with interactive layer toggling and component highlighting.

### 11.8 Summary Prognosis

- **Intent**: Approved. Consolidating the five scattered hardware representations is essential.
- **Mandate**: Accommodated. `instrument_parts` is preserved and extended to become the relational foundation for the upcoming instrument vector schematics.
- **Storage Location**: **Reject `patronus-gateway.sqlite3`**. Authoritative hardware ground truth must live in version-controlled declarative source files in Git, compiled into the read-only `data/patronus_corpus.db` snapshot during ingest.
- **Runtime Access**: **Reject runtime SQLite queries in `pkg/rag`**. Load the taxonomy once at startup into `rag.Store` for zero-allocation, sub-microsecond in-memory lookups.
- **Sparsity**: **Add 3-tier fallback**. Ensure unlinked service bulletin parts remain retrievable through family/generic inheritance rather than being dropped by strict instrument joins.


---

## 12. Verdict on the review in §11

Every claim was checked against the code and the data before being answered. Four of eight hold; one holds
harder than the review argued; three do not.

| # | Claim | Verdict |
| :-- | :-- | :-- |
| 1 | `entity.go` is not a taxonomy registry | **Conceded** |
| 2 | Don't run SQL in the retrieval path — load in memory | **Conceded** (premise overstated, conclusion right) |
| 3 | Flaw 1: one global image per part is wrong | **Conceded, and it is worse than stated** |
| 4 | Flaw 3: strict joins hide the 42 unattributed parts | **Mechanism conceded, remedy rejected** |
| 5 | §7 violates ADR-0005 | **Rejected as stated**; right conclusion, wrong reason |
| 6 | `data/taxonomy/*.json` = "version-controlled in Git" | **Rejected — that path is git-ignored** |
| 7 | "exactly as `doc_tables` is handled" | **Rejected — no such precedent exists** |
| 8 | Flaw 2: needs `schematics` + `schematic_components` | **Rejected as drawn**; the coordinate model already exists |

### 12.1 Conceded

**1 — `entity.go`.** Correct, and it was a sloppy citation. `NewEntityRegistry` (`entity.go:53`) indexes
case numbers and document codes *found in the loaded corpus rows* — a dynamic index rebuilt from data,
with no hardware in it. It is not a fifth hand-maintained list and listing it padded the argument.
§1 now names the real fifth place: `apps/web/src/figureRegions.ts`, which carries part labels
(`"CMOS battery"`, `"Pump"`, `"Current sensor"`) keyed by image filename, with nothing tying them to the
73 parts in `schematics.go`. Still five; a different five.

**2 — no SQL in the query path.** Adopted, and §7 now goes further than the review asked. But the premise
is wrong on two counts, and it matters because it was the argument's weight-bearing beam:

- `instrumentsIn` is **not** "called repeatedly across all candidate chunk texts". There is exactly one
  call site (`rag.go:458` → `clarifyDecision`), once per answer, and it scans the *titles* of the final
  hits — tens of short strings, once a turn, against a 7-element slice.
- `soleInstrument` runs once per follow-up condensation, not per chunk.

The honest case for in-memory is not that SQL would be slow here — at this volume it would not be
measurable next to a 6-second generation. It is that a database read introduces a *failure* mode (file
missing, container empty after a refresh) into a function that currently cannot fail. That is the real
argument, and it is sufficient on its own.

**3 — Flaw 1, and it is a live defect rather than a forecast.** The review reasoned hypothetically ("an
Aspen power supply differs from an Spruce one"). Measured: **8 of the 73 parts are photographed in more than
one instrument's manual** — `backup power supply` (Aspen, Spruce, Vine), `processing assembly` (Aspen, Spruce, Vine),
`flow processing assembly` (Ginkgo, Spruce, Vine), `cl-1.1 processing assembly` (all four), `pump assembly`,
`pinch valve`, `uninterruptible power supply` (Spruce + Vine), `cover panel` (Aspen, Ginkgo, Spruce). The registry
stores exactly one image for each. **So a Vine backup-power-supply question is answered today with a
photograph from the Aspen manual.** That is a wrong-schematic bug shipping now, and it is the registry's
own stated worst case ("a wrong entry surfaces a wrong schematic").

Fixed in §3, but not the way the review drew it: the figure moves off `parts` onto a `part_figures`
table keyed by (part, instrument), with `instrument_id` nullable — NULL meaning "depicts the part
generally". Putting the image on `instrument_parts` instead would have stranded the 42 unattributed
parts with no figure at all.

**4 — the sparsity mechanism, but not the flag.** The fallback is right and §9 now implements it as a
single ordered query (exact instrument → generic). The remedy is not: Phase 1 of the review would
"flag the remaining 42 as `is_family_common = true`". Those 42 include `cannula`, `collection bag`,
`air bag` and `15-pin serial cable` — consumables and cables, not family-common hardware. Writing
`is_family_common = true` across them asserts a fact nobody established, which is precisely what the
`evidence` column in §3 exists to prevent and precisely how the wrong "CMOS battery" row survived the
old registry. Unattributed must stay unattributed and resolve through the NULL-instrument fallback,
which reaches the same parts without claiming anything false about them.

### 12.2 Rejected

**5 — ADR-0005.** The ADR does not say what the review says. It splits *the corpus* from *chat state*
and names two tables (`chat_sessions`, `chat_messages`); it says nothing about "ephemeral user session
state" as a boundary, and the gateway DB has since grown `roles`, `user_settings` and `fse_profiles`
(`chat_sessions.go:392–443`) — authored, durable, non-session data. So the gateway DB is not the
volatile scratch store the review describes, and "conforming with ADR-0005" is not an argument either
side can claim.

§7 was still wrong, for a different reason: it treated "which database" as the question. Nothing needs
a database. See 12.3.

**6 — the proposed path is git-ignored.** The counter-proposal's foundation is "version-controlled
declarative source files in Git", at `data/taxonomy/*.json`. `.gitignore:23` ignores `/data/` wholesale:

```
$ git check-ignore -v data/taxonomy/instruments.json
.gitignore:23:/data/   data/taxonomy/instruments.json
```

Files there are invisible to Git, so the rebuild would not be reproducible, the PR diff would not exist,
and the single source of truth would be one untracked file on one laptop — every property the
counter-proposal was built to guarantee, inverted. The ignore rule is deliberate (it is what keeps
customer data out of the repo), so the fix is a different location, not an exception: §7 uses
`pkg/gorag/taxonomy/`.

**7 — there is no `doc_tables` precedent to follow.** "Seeded into `data/patronus_corpus.db` during
`snapshot-refresh`, exactly as `doc_tables` is handled" describes something that does not happen.
`doc_tables` is rebuilt by `go run ./cmd/tables --sync services/mika_cleaner/artifacts`
(`Makefile:191`) from the **cleaned customer sidecars** — git-ignored, machine-local, derived. No
version-controlled file seeds anything in this repo today. The pattern is new, which is fine; citing it
as established precedent is what is not.

**8 — Flaw 2 re-specifies a thing that exists, and presumes assets that do not.** `schematic_components`
(x, y, width, height, callout_label, spec_alias) is a relational restatement of `FIGURE_REGIONS` in
`apps/web/src/figureRegions.ts`, which already stores normalized 0..1 boxes with a `label` and an
optional `spec` alias, keyed by figure filename. What the review adds beyond that is SVG machinery —
`asset_uri`, `viewbox`, `layers` — and that is where it breaks from the source material. Two constraints
it did not account for:

- **We have photographs, not vector art.** The stated raw material is "photos of the schematics in the
  documentation". `viewbox` and `layers` describe hand-authored SVGs for seven instruments that nobody
  has drawn; a reticle over a real manual figure needs none of it, which is why the existing model is a
  normalized box over a filename.
- **Coordinates cannot come from a model.** `figureRegions.ts:4` records spike 18 Phase 2 measuring a
  VLM's boxes at ~0/12 reticle-usable, which is why every region is hand-curated. Four figures are
  curated so far. A schema sized for layered vector components is not the bottleneck; drawing boxes is.

If vector schematics do get authored, the table that earns its place is a `part_figures` row pointing at
an SVG asset plus the regions already modelled — an extension of §3, not a parallel subsystem. Until an
asset exists, it would be an empty table with a migration attached.

### 12.3 What the review's own argument implies, taken one step further

§11.5 concludes the taxonomy must never be queried with SQL at runtime — load it into memory at boot and
read from structs. §11.8 concludes the source of truth must be a version-controlled file in Git.

Both are right, and together they remove the reason for the database in the middle. If the data is
authored in Git and consumed from memory, then `JSON → SQLite → in-memory struct` differs from
`JSON → in-memory struct` only by a build step that can be skipped and a table that can arrive empty.
That is a way to lose rows, not a way to protect them. Seven instruments, 73 parts and ~32 links do not
need a query planner.

The snapshot still gets a mirror — but as what it honestly is: a **derived** copy, rebuilt by
`snapshot-refresh`, for joining taxonomy against `chunks` and `doc_tables` during offline curation. If it
is stale or missing, nothing at runtime notices. That is the distinction §7 originally failed to draw,
and the review, by arguing the runtime case correctly, is what made it visible.

### 12.4 Net change to the plan

| | |
| :-- | :-- |
| §1 | `entity.go` row replaced with `figureRegions.ts` |
| §3 | `image`/`kind` removed from `parts`; new `part_figures` table keyed by (part, instrument), nullable |
| §4 | split corrected to 24 single / 8 multi / 42 unattributed |
| §6 | figure-existence invariant follows the column |
| §7 | rewritten — Git + `go:embed`, snapshot mirror derived; no gateway-DB migration, no seeder to forget |
| §9 | instrument-then-generic figure resolution replaces the strict join |
| §5 | unchanged: four steps, parity-asserted before any literal is deleted |

The intent the review approved is unchanged, and one of its findings (Flaw 1) turns out to describe a bug
that is live in production rather than a risk in a proposal. That alone earns the pass.

---

## 13. What was actually built, and where it differs from §§1–12

Shipped 2026-09-18. `go test -race ./...`, `go vet`, `ruff` + `mypy` + `pytest` (209) all green.

### 13.1 The shape

| | |
| :-- | :-- |
| **`pkg/taxonomy/`** | the source of truth: `data/{instruments,parts,part_figures}.json`, `//go:embed`ed, parsed and **validated** once at init. `Default` panics on malformed data rather than degrading to an empty registry. |
| **`Docs/spikes/spike_32_schematic_curation/harness/build_taxonomy.py`** | regenerates `parts.json` + `part_figures.json` from the spike-32 classification. `make taxonomy-build`. |
| **`pkg/gorag/schematics.go`** | 188 lines of generated rows → 70 lines that resolve through the registry. |
| **`pkg/rag/clarify.go`, `condense.go`** | the four literals are gone; both read the registry. |
| **`pkg/ingest/taxonomy_store.go`** | the derived snapshot mirror. `make taxonomy` / `--sync-taxonomy`, chained into `snapshot-refresh` (now 5 steps) and asserted by `snapshot-verify`. |

### 13.2 Three deliberate deviations

**`pkg/taxonomy/`, not `pkg/gorag/taxonomy/`.** Both `pkg/rag` and `pkg/gorag` consume it, and `pkg/gorag`
imports `pkg/rag`. Nesting it under `gorag` would have implied an ownership that does not exist. This is the
`pkg/mdtable` precedent — a leaf package importing nothing local, imported by both.

**`instrument_parts` is derived, not authored.** It exists in the SQL mirror, so §9's queries work, but it
is computed at seed time as the distinct `(instrument, part)` pairs of the scoped figures. Every link is
currently known exactly one way — a figure of this part appears in this instrument's manual — so a second
hand-maintained file would have been a drift generator, which is the disease this change treats. When a
link is known some *other* way, that is when the file earns its place.

**One matcher, and `_` is a separator.** `clarify.go` used an unbounded `strings.Contains`; the taxonomy
uses whole-word matching. Measured across all 422 distinct corpus titles, the switch loses nothing — but
only because `isWordByte` excludes `_`. 101 of those titles carry underscores, and a title derived from
`MAN_60043_ASPEN_2nd_Gen_Operation_Manual` must still register as naming the Aspen or the clarify gate stops
seeing that the hits span instruments. A test pins both halves.

### 13.3 Two defects the build surfaced and fixed

**A Vine question was answered with the Aspen manual's photograph.** The measured case from §12, now closed:
`FigureFor(part, instrument)` returns the instrument's own figure, else the generic one — never a sibling's,
never nothing. Verified for all 73 parts × 7 instruments.

**Alias resolution was decided by alphabetical accident.** The old registry returned the first alias match
in a list ordered by part label, so `"replace the pump key"` selected **Pump Assembly** via its shorter
`"pump"` alias. Aliases are now matched longest-first: `"pump key"` → Pump Key, `"pump key microswitch"` →
Pump Key Microswitch, `"replace the pump"` → Pump Assembly.

### 13.4 How the migration is held honest

The risk of reading a load-bearing list from data is that it silently changes shape, so three things are
frozen rather than computed:

- `pkg/taxonomy/legacy_golden_test.go` — the 73 rows exactly as `schematics.go` shipped them (part, aliases,
  image, kind). Every part's **generic** figure, kind, label and aliases must still match it, and every alias
  the old registry answered must still resolve. It is a fixture, never regenerated.
- `pkg/taxonomy/taxonomy_test.go` — frozen copies of `discriminatingInstruments`, `expertFlow` and the
  `(?i)\b(aspen|ginkgo|spruce|vine)\b` pattern, asserted against what the registry produces.
- `pkg/rag/clarify_test.go` — a local `expertFlow` literal. Comparing against
  `taxonomy.Default.FlowLineNames()` would have asserted that the code equals itself.

`New()` refuses 23 malformed shapes (dangling family members, a family claiming another's instrument, alias
collisions, figures naming absent parts or instruments, two parts claiming one image, a part with no generic
figure, an entirely empty taxonomy), and the mirror re-checks the same invariants on the copy.

### 13.5 Not built

Step 4 of §5 — scoping *retrieval* by instrument, and a browse UI — is untouched, as §5 said. `Dogwood` is
modelled as an Arbor instrument that is **not** on the flow line (it runs Dogwood Designer, not the shared
Windows UI), which is why `expertFlow` never contained it; §4's "Standalone = the remainder" would have
misfiled it.

---

## 14. "Is it fully wired?" — the answer was no. Three gaps, now closed

Asked on 2026-09-19, and worth recording because the honest answer was no and two of the three gaps were
**places §1 never listed**. The §1 table claimed five sites. There were seven.

### 14.1 The two matchers §1 missed — both in `pkg/rag`, both duplicating what had just been fixed

- `primer.go` declared its own `instrumentNameRe = (?i)\b(aspen|spruce|ginkgo|vine)\b`. `condense.go`'s taxonomy-built
  pattern is `aspen|ginkgo|spruce|vine`. Behaviourally identical, already spelled differently — drift caught mid-drift.
- `decompose.go` still carried `strings.ToUpper(m[:2]) + "x"`, under a comment claiming it used "the same
  canonicalisation as condense.go", which had stopped being true an hour earlier.

Fixed: one `instrumentNameRe` for the package, one `canonicalInstrument(alias)` helper, both taxonomy-built.
`primer.go`'s copy is gone. A test asserts the package has exactly one matcher and that an unknown alias
yields `""` rather than a guess — the retired surgery would have turned `"maple"` into `"MXx"`.

### 14.2 Prompts enumerate instruments in prose — guarded, not generated

Three prompts name instruments. Generating that prose would mean putting `"Maple qPCR"` and `"shares the
Windows UI"` into the data model to serve one string, so instead the enumerating prompt is **guarded**:
adding an instrument to the JSON now fails `TestPromptsThatEnumerateInstrumentsStayComplete`, forcing
whoever added it to decide what the router should be told. Illustrative lists (`"e.g. Ginkgo, Aspen, Spruce, Vine"`
inside an instruction to preserve whatever model is present) stay correct when a fifth model exists and are
deliberately not guarded.

**The guard failed on its first run, on a pre-existing bug.** `clarifyClassifierSystem` never named the
**Dogwood**, although `discriminatingInstruments` has contained it since it was written — so every Dogwood question
has been routed by a classifier that was not told the model exists. The prompt now names it, and the GENERAL
rule is narrowed to the flow line, since "the same across the Arbor instruments" was only ever true of the
four that share a UI.

Re-validated against spike 21's 25 labelled cases (`ornith:latest`, temperature 0, two runs, identical):

| | correct | dangerous (specific→general) | friction (general→specific) |
| :-- | --: | --: | --: |
| prompt as it shipped | 22/25 (88%) | 2 | 1 |
| amended | **23/25 (92%)** | **1** | **0** |

Not a regression. The 96% / 0-dangerous figure in the source comment is `qwen2.5:3b`, a different model from
this bench, so these numbers replace nothing — they establish that naming the Dogwood costs nothing.

### 14.3 The frontend reticle map had already drifted

`apps/web/src/figureRegions.ts` is the fifth site §1 *did* list, and the only one not unified — it is keyed
by image with hand-drawn boxes, and a box is a judgement about pixels that cannot be generated. It can be
checked, and the check found it wrong:

> it drew a **"CMOS battery"** reticle on `Arbor_Barcode_Reader_Troubleshooting…-002-010.jpg` — the SBC-board
> photograph. That is the same wrong mapping spike 32 removed from the backend registry, still live in the
> browser.

The entry's own note already flagged it UNVERIFIED. The vision pass has since classified that image as an SBC
board and chosen a real coin-cell photograph as the CMOS Battery figure; the coordinates were drawn for the
wrong image and cannot be transplanted. So it is removed — the lightbox draws nothing, and missing beats
wrong — and `TestFigureReticleLabelsAgreeWithTheTaxonomy` now fails if a label here names a part whose
taxonomy figure is elsewhere. Labels naming no part (the `"Time"` software tile) are exempt by construction.

### 14.4 The third gap: the running gateway

The live process was started before any of this existed, and `go run` compiles once at launch. **It must be
restarted to pick the taxonomy up.** Nothing else is needed — the taxonomy is embedded in the binary, so
there is no snapshot to swap and no migration to run; the corpus mirror is derived and unread at runtime.

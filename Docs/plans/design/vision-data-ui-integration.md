# Integrating the vision data into answers and the UI

**Status**: PROPOSED (design; nothing built yet beyond the data itself).
**Date**: 2026-09-18.
**Relates to**: spike_31 (the passes that
produced this data) · spike_30 §11 (the defect that
started it) · [`figure-grounded-answers.md`](../../design/architecture/figure-grounded-answers.md) ·
[`canonical-part-locators.md`](canonical-part-locators.md).

## 1. What now exists, and why none of it reaches the user

Three passes completed on 2026-09-17/18 and are committed to the corpus:

| artifact | where it lives | size |
| :-- | :-- | --: |
| `doc_tables` + `doc_table_rows` | `data/patronus_corpus.db` | **243 tables / 4 043 rows** |
| re-described figures (gemma4) | sidecar `ollama_analysis` | 138 images, 30.7× more numeric tokens |
| OCR transcriptions (glm-ocr) | sidecar `ocr_text` | 3 220 records, +16 475 numeric values |

**An FSE cannot reach any of it.** Asked *"what users are configured on the Ginkgo"*, the gateway answers
*"I do not have that information"* — while `tables --lookup maxsuper2` returns the exact row, from two
pages, with provenance. Three independent blockers, in the order they bite:

### 1.1 The snapshot's chunks predate the passes — the prerequisite

The table container reads the **sidecars**; chat retrieval reads the **embedded chunks**. The snapshot's
2 778 figure chunks were embedded *before* the vision work, so they still carry the old prose. Measured:
**0 chunks contain the OCR section marker.** For the same asset:

```
CHUNK (what chat retrieves today):
  "A screenshot of the Users screen … showing a table with c…"
SIDECAR (what the container reads):
  | User Name | Role | Name |
  | vendor | Supervisor | Supervisor User | …
```

**Nothing else in this document matters until a re-ingest closes that gap.** It is incremental — the OCR
text was folded into `figures_fingerprint_text`, so **189 of 293 documents** re-embed and the rest skip.

### 1.2 The Canvas is structurally blind to 63 % of the tables

`pkg/rag/tables.go` `FirstUsefulTableForDoc` skips figure chunks:

```go
if r.DocID != docID || r.Source == "document.figure" { continue }
```

That was right when figure chunks held 2–4 sentence descriptions. Every **vision-derived table now lives
in a figure chunk**, so the Canvas cannot see them:

| class | tables | reachable by the Canvas today |
| :-- | --: | :-- |
| `vision_image` / ok | **130** | ✗ blocked (figure chunk) |
| `docx` / ok | 53 | ✓ |
| everything else (event_log, signature, revision, positional) | 60 | ✗ hidden by the boilerplate filter |
| **total** | **243** | **53 (22 %)** |

### 1.3 The answer path re-parses Markdown instead of reading the container

`extractGroundedTable` parses pipe tables out of chunk text at query time and keeps the **first useful**
one from the **top hit's document**. The container already holds every table, parsed once, with a header,
a quality label, page provenance and the source asset. The container is **0.35 MB** — 5 % of the chunk
data already loaded at boot — so there is no reason to re-derive it per request.

## 2. Proposed integration

### 2.1 Sequence (each step is independently verifiable)

1. **Re-ingest** (prerequisite). Incremental; 189 docs. Afterwards the transcriptions are in the embedded
   chunks and chat retrieval improves with **no code change at all**. Verify by re-asking the three
   queries in §1 that currently fail.
2. **Load `doc_tables` into `Store` at boot**, beside `Rows` — same one-shot pattern as chunks, 0.35 MB.
3. **Source the Canvas table from the container**, replacing the query-time Markdown re-parse. This
   removes the figure-chunk blindness as a side effect, because the container never cared where a table
   lived.
4. **Only then** consider a new UI surface (§2.3).

### 2.2 What changes in the answer path

- `extractGroundedTable(store, hits)` keeps its signature and its grounding rule (top hit's document
  only) but reads `store.Tables` instead of re-parsing chunk text.
- The **quality label becomes the filter**, replacing `isBoilerplateTable`. This is a real behaviour
  question, not a rename: the Canvas currently hides event logs, and an events register is exactly where
  an FSE looks up an alert code. Proposal: keep hiding `signature` / `revision_history` / `positional`,
  but **show `event_log`** — with its heading, so the user sees what it is.
- A document can now yield **several** tables. Today the Canvas shows one. Showing the best one is the
  smaller change; a picker is §2.3.

### 2.3 UI surfaces, cheapest first

**(a) The existing Canvas table — no new component.** Steps 1–3 make 130 blocked tables appear in a
renderer that already exists. This is the entire near-term win and it costs no frontend work.

**(b) A value lookup.** `tables --lookup 4001` already answers "what is this code" with page-level
provenance, and nothing in the UI exposes it. The natural home is the existing right-hand panel as a
second mode, reusing the table renderer. Blocked on nothing but §2.1.

**(c) Answer-time table grounding.** Feeding a matched ROW into the prompt (not just the Canvas) would
let the model answer *"Buffer Lot Number Required is False"* directly. This is the largest change — it
touches context assembly and citation — and should wait until (a) shows how often a table is the answer.

## 3. What the frontend already has — and one risk the re-ingest creates

### 3.1 The renderer exists and is good

`apps/web/src/Canvas.tsx:36` `CanvasTableBody` already renders a grounded table properly: a scrollable
region with `role="region"` and a focus ring, **sticky headers**, zebra striping, a source line, and the
"verify against the controlled document" note. `styles.css:4990-5037` styles it. **Steps 1–3 need no new
frontend component** — they light up a renderer that has been waiting for data.

Supporting plumbing, all present: the directive rides inside the `answer` SSE envelope as `payload.canvas`
(there is no separate event), `App.tsx:3486` `normalizeCanvasTable` validates it fail-closed, and the
answer card already has a "View table" button (`App.tsx:2677`).

### 3.2 THE RISK: after the re-ingest, the model can quote a table into the answer body

`parseAnswerBlocks` (`App.tsx:3619`) has **no Markdown-table branch**. Paragraph lines are joined with a
space and stripped by `cleanInline`, so a pipe table pasted into prose renders as a **single run-on
paragraph**, not a table.

This does not happen today, because the context holds only prose descriptions. **The re-ingest changes
that**: every figure chunk will contain a Markdown table, the model will see them, and it will sometimes
reproduce one in its answer. The fix is a choice, and it should be made before step 1 ships:

- **(a) Render it** — add a table branch to `parseAnswerBlocks` plus a `.answer-block` table style (none
  exists; the only table CSS is Canvas-scoped).
- **(b) Suppress it** — instruct the persona not to reproduce tables inline, and let the Canvas be the
  only place a table appears.

(b) is smaller and matches the existing architecture — the Canvas exists precisely so tables are shown
verbatim and grounded rather than retyped by a model. (a) is better if tables turn out to be the answer
often. Either way, **doing nothing ships mangled output**.

### 3.3 Smaller frontend facts that shape the work

- `normalizeCanvasTable` **drops any table with fewer than 2 headers or 0 rows** (`App.tsx:3498`). That
  silently covers the container's 6 single-column and 7 header-less tables — a safe default, already
  correct, no change needed.
- **`CanvasTable` carries no provenance**: `{title?, headers, rows, source?}` (`types.ts:57`). No
  `doc_id`, `uri`, `page`, or `quality`. §4's "show the page so a value can be checked" therefore needs a
  type change on both sides, not just a UI tweak.
- **One canvas per conversation.** `activeCanvasInfo` (`App.tsx:710`) binds to the latest assistant
  message's active version, so an older answer's table becomes unreachable. If a document yields several
  tables, a picker is a real feature, not a nicety.
- **There is no corpus browser.** `CorpusCard` (`AdminSurface.tsx:344`) shows counts only —
  `docs / chunks / figures / cases`. A table or lookup surface (§2.3b) would be the first UI that
  enumerates corpus contents.
- The command palette (`CommandPalette.tsx`) searches **threads, actions and settings only** — never
  documents. It is not a shortcut to a lookup surface.

## 4. Data-quality caveats the UI must handle

Measured on the shipped data, not assumed:

- **45 duplicate tables** (18 %) — the same screenshot extracted into several manuals. `tables --lookup
  "Buffer Lot Number Required"` returns two identical rows from the Spruce and Aspen manuals. The UI must
  dedup by `content_hash` and show the sources together, or the same fact reads as two findings.
- **Headings are weak.** The vision fallback yields `"screenshot"` for many tables, because it uses the
  prompt's `FORMAT:` line when no caption exists. Usable as a type badge, not as a title.
- **28 tables (11.5 %) have ragged rows** and **7 have no usable header.** Rows are stored verbatim by
  design, so the renderer must tolerate a row wider than its header rather than assume a rectangle.
- **Column alignment is the known unfixed defect** (spike_31 §4): where a source prints a 5-column header
  over a 6-column grid, values shift one column left. The raggedness metric scores those clean. A table
  shown to an FSE should carry its page link so a value can be checked against the source.
- **Blank cells are faithful** — verified against pixels: the 7 % empty cells are genuinely empty fields
  (`Default Export Path`, `Lab Address Line 1/2`), not dropped data.

## 5. Verification

- **Before step 1**: decide §3.2 (render or suppress an inline table), or the re-ingest ships mangled
  answer bodies the moment the model quotes a table.
- **After step 1**: the three §1 queries return the data; `chunks LIKE '%Text in image:%'` is non-zero;
  chunk count and the gateway's ability to boot are unchanged.
- **After step 3**: a query whose answer is a vision table produces a Canvas table (today: none can);
  `go test -race ./...`; the Canvas still refuses signature/revision blocks.
- **Regression to pin**: a `vision_image` table must reach the Canvas — named for the figure-chunk skip
  that blocked it.
- **Fidelity**: spot-check each newly surfaced table class against its source PNG, as in spike_31 §4.
  Aggregate scores did not catch the column-shift defect; reading the pixels did.

## 6. Out of scope

Re-running any vision pass; changing the vision models; the `vision_page` tier for text-layer PDF tables
(spike_30 §10.3). None is needed for this integration.


---

## 7. Adversarial review — what survived verification

An external review raised eight hazards. Each was checked against the code and the shipped data rather
than accepted; five are real and are adopted, two are false, and one is a real hazard with a prescribed
fix that would cause the damage it aims to prevent.

### 7.1 Confirmed — adopted

**(a) The dual-annihilation hazard.** Both re-ingest routes destroy data, in opposite directions:

| route | destroys |
| :-- | :-- |
| Python `ingest-docs` + `export-snapshot` | `doc_tables` — the export builds a fresh DB with an empty container |
| Go `cmd/ingest` | the **315 `salesforce.case` chunks** — it ingests only Markdown docs |

Verified: `chunks` holds `document` 2 882, `document.figure` 2 778, `salesforce.case` **315**. Neither
path alone is safe. **Fix adopted**: one atomic `make snapshot-refresh` that runs ingest → export →
`tables --sync`, so cases survive and the container is repopulated in the same operation.

**(b) Prompt-context inflation at the tail.** `buildContext` (`rag.go:558`) appends the **full** figure
hit text under `## Figures available`, with no truncation, and up to `hierMaxFigures = 4` figures attach.
Measured growth of figure chunk text: median 654 → 722, p90 787 → **1 405**, max 4 266 → **10 367**. Four
worst-case figures is **~10 367 tokens against `num_ctx = 8192`** — genuine overflow. Fix adopted, but
see §7.3 for the dose.

**(c) Table density defeats "first useful table".** Bioanalyzer holds **20** tables, Maple 18, Ginkgo 15,
Aspen 14. Returning the first, or the one whose asset happens to be the top figure hit, will usually be
wrong. **Fix adopted**: score candidate tables in the top document by lexical overlap of the question
against header and heading.

**(d) "View table" is dead on every earlier turn.** `App.tsx:2016` — `onViewSchematic` is passed only
when `index === activeConversation.messages.length - 1`, alongside the same gate on deep-search, draft
and clarify. Adopted: pass it for any message whose version carries a canvas.

**(e) `parseAnswerBlocks` mashes an inline table.** Independently found and already recorded in §3.2.

### 7.2 Not confirmed — rejected

**(f) "`page` is stored with quotes (`'3'`) and needs cleansing."** False. Checked all 243 rows: **zero**
contain a quote character; values are clean strings (`""`, `"1"`, `"10"`, `"101"`…). The `strings.Trim`
step would be dead code. Adding `page`/`doc_id`/`uri` to the contract is still right (§4) — the sanitising
is not.

**(g) The "citation catch-22" — that a table canvas is lost when the model omits `[Figure N]`.** False on
two counts. `referencedFigures` (`rag.go:657`) already has an explicit all-or-nothing fallback returning
**every** retrieved figure when the model cites none, with a comment recording that this exact
anti-pattern was fixed before. More decisively, **the canvas table never consults figure citations at
all** — it comes from `extractGroundedTable(store, hits)` (`rag.go:542`) off the retrieved hits. There is
no catch-22 on this path.

### 7.3 Right hazard, wrong dose — the 300-character truncation

The review prescribes truncating each figure's text to **300 characters** in `buildContext`. Measured
against the shipped data, that cap truncates **93 % of figures** (median figure text is 722 chars) — it
would discard almost exactly the transcriptions this whole effort produced, and step 1's "chat improves
with no code change" would become "chat improves slightly, then is cut off".

| per-figure cap | figures truncated | worst-case 4-figure prompt |
| --: | --: | --: |
| 300 | **93.3 %** | 300 tok |
| 800 | 39.1 % | 800 tok |
| **1 500** | **7.6 %** | 1 500 tok |
| **2 500** | **2.6 %** | 2 500 tok |
| uncapped | 0 % | **10 367 tok — overflows `num_ctx`** |

**Adopted instead: a 2 500-character per-figure cap plus a total figure-block cap.** That bounds the
worst case to ~2 500 tokens — comfortably inside 8 192 — while leaving **97.4 %** of figures whole. A cap
must also be applied to the BLOCK, not just each figure, since four capped figures still sum.

**The principle the 300-char version gets right and should be kept:** the embedding sees the full text
(recall), the prompt sees a bounded amount (stability), and the Canvas shows the table verbatim
(fidelity). Only the number was wrong.

### 7.4 Revised sequence

Unchanged from §2.1 except that the context cap moves **into step 1**, because the re-ingest is what
creates the exposure:

1. `make snapshot-refresh` (atomic) **+ the 2 500-char figure cap** — neither ships without the other.
2. Load `doc_tables` into `Store` at boot.
3. Query-scored `extractGroundedTable` reading the container; propagate `page`/`doc_id`/`uri`.
4. Frontend: inline-table branch (or persona suppression), and ungate "View table" across turns.

### 7.5 Acceptance checks

Adopted as written, with one correction — the corpus invariant must assert `salesforce.case = 315`
*after* the refresh, which is precisely the regression `cmd/ingest` alone would cause:

```sql
SELECT source, count(*) FROM chunks GROUP BY source;
-- document 2882 · document.figure 2778 · salesforce.case 315
SELECT count(*) FROM doc_tables;   -- 243, not 0
```


---

## 8. MEASURED: step 1 does NOT improve chat on its own — the claim is withdrawn

§2.1 and §7.4 both asserted that the re-ingest "improves chat with **no code change**". The refresh has
now run and **that is false**. It is recorded here rather than quietly corrected, because the whole
sequence was ordered around it.

### 8.1 What the refresh did deliver

`make snapshot-refresh` completed cleanly and the data is where it should be:

| | before | after |
| :-- | --: | --: |
| chunks | 5 975 | **6 256** |
| figure chunks | 2 778 | **3 066** |
| figure chunks carrying OCR text | **0** | **2 700** |
| chunks containing a Markdown table | 0 | **169** |
| `salesforce.case` (the annihilation guard) | 315 | **315** ✓ |
| `doc_tables` | 243 | **243** ✓ (reported "243 new" — the export *did* empty it) |

### 8.2 And it changed nothing an FSE would notice

The same three queries still fail. Asked *"what users are configured on the Ginkgo"*, the assembled context
is 9 366 characters and contains **no figures block at all** — `mentions maxsuper2: False`.

**Figure chunks are excluded from retrieval at three separate points:**

1. `rag.go:288` — figures are stripped out of `textDeep` before reranking, so they never compete for the
   answer's context on their own merit.
2. `hierarchical.go:113` — `BlendLexical` drops any hit with `Source == "document.figure"`, so even a
   direct BM25 hit on `maxsuper2` cannot enter the pool. (BM25 *does* index them: `NewBM25(store.Rows)`
   tokenizes every row's text.)
3. `hierarchical.go:193` — figures attach only via `WithNearestFigures`, gated to the **first non-case
   text hit's document**.

So a transcription can surface **only if its parent document wins on prose**. For this query the Ginkgo
manual's prose never discusses configured users — they exist solely inside a screenshot — so the manual
does not win, its figures never attach, and the Users table is unreachable. **The 16 475 numeric values
the OCR tier added are indexed and structurally unable to compete.**

Every exclusion was correct when a figure chunk held a 2–4 sentence caption; a cross-encoder over captions
really does surface irrelevant screenshots, which is what the `rag.go:288` comment records. The vision
passes changed what a figure chunk *is*, and none of the three gates learned that.

### 8.3 What this costs the plan

Step 1 is still a **prerequisite** — without it the data is not in the chunks at all — but it is no longer
a standalone win. The sequence becomes:

1. `make snapshot-refresh` + the figure cap. **Done.** Delivers no user-visible change by itself.
2. **Let transcribed figure chunks compete.** The narrowest repair, and the one to measure first: extend
   the existing `promoteExactCodeMatches` machinery so a figure chunk carrying an exact query term is
   promoted, rather than lifting the `BlendLexical` exclusion wholesale. A wholesale lift re-opens exactly
   the irrelevant-screenshot failure the exclusion was added to stop — and that has to be re-tested, not
   assumed, because the text those gates were tuned against no longer exists.
3. Load `doc_tables` at boot; source the Canvas table from it (§2.2).
4. Frontend (§3).

### 8.4 A latent defect the refresh exposed

The Python exporter never wrote `meta.embedding_model`, so **every** snapshot it has ever produced was
unbootable: the loader falls back to `bge-m3` and refuses a qwen-embedded corpus. It stayed hidden because
the live snapshot's key had been written by `cmd/reembed`. Fixed, failing closed when the model is unset —
guessing it is what produces cross-latent-space distances that look like retrieval rather than an error.

# Corpus Fidelity & Structured Facets — recover what the cleaner/ingest discards

**Status**: PROPOSED (design; awaiting approval to build in slices).
**Date**: 2026-08-16.
**Relates to**: Spike 09 §11 (micro-context;
"disambiguate, don't remove") · Spike 10 +
prototype (molecular model; the prototype
found it needs a *reliable* instrument atom + context) · [`doc_cleaner_promotion.md`](../infra/doc_cleaner_promotion.md).

## 1. Problem — four structured signals are discarded or broken (verified)

The Mika corpus carries high-value structure that the current cleaner→ingest pipeline throws away or
never captures. All four confirmed on 2026-08-16:

| signal | where it lives | current state | evidence |
| :-- | :-- | :-- | :-- |
| **Instrument** | Level IV filenames (titled by instrument model) | discarded | `normalize_document` strips the overview that holds the source path; corpus `uri` is flat `/docs/<file>.md` |
| **Status** — APPROVED / DRAFT / ARCHIVED | source folder path | discarded | 92 `ARCHIVED` + ~23 `DRAFT` docs currently rank at equal weight to APPROVED |
| **Level / domain** — I–IV, Biological/Manufacturing/QC | source folder path | discarded | path taxonomy extracted from `Source Path:` overview lines |
| **Image content** — diagrams, wiring, error screens, part figures | embedded figures | **broken** | cleaner's "Ollama Vision Analysis" calls `ornith:latest`, which is **not vision-capable** (`capabilities: [completion, tools, thinking]`, family `qwen35`) → **114/114 image blocks have empty descriptions**; images are invisible to retrieval |

The document-control folder taxonomy is a QMS hierarchy:
`Level I (Master/Quality Manual) · II (Process procedures) · III (Work instructions:
Biological/Manufacturing/QC, with APPROVED/DRAFT/ARCHIVED) · IV (Reference documents = the instrument
manuals) · Troubleshoot`.

**Why it matters:** an ARCHIVED (superseded) or DRAFT (unapproved) SOP surfacing as the primary answer
to a field engineer is a real quality defect; and for the diagram-heavy Level IV instrument manuals,
the *visual* half of the authoritative reference is simply not in the corpus.

## 2. Principles

- **Weight, don't remove.** Archived/draft docs are still valuable (institutional memory, superseded
  procedures) — they get *lower mass*, not deletion. This is the FSE-approved stance and the correction
  to the earlier "curate out foreign docs" framing (Spike 09 §11).
- **Structured beats parsed.** A facet read from the folder path or filename is reliable; a facet
  regex'd or guessed from body text is not (the Spike 10 prototype's weakness).
- **Hygiene preserved.** The raw internal path (`Mika/Documents/…`) must still stay OUT of answer text
  (the reason the overview is stripped today). We keep the *derived* facets, not the raw path.
- **Incremental.** Prefer backfilling facet columns over a full re-embed; only re-embed what genuinely
  changes (image descriptions).

## 3. The facet model — and how it plugs into Spike 10

Each derived facet has a distinct retrieval role:

- **Status → atom MASS `w`** (not a filter). `APPROVED = 1.0`, `DRAFT ≈ 0.6`, `ARCHIVED ≈ 0.3` (tunable).
  This is *exactly* the mass knob `molctx` already has — the QMS status maps onto the molecular model's
  `w`. Archived docs stay retrievable but are outranked by current ones at equal relevance.
- **Instrument → the reliable `instrument` atom** the Spike 10 prototype lacked. Level IV filenames name
  the model; that canonical instrument becomes a first-class, decoupled atom — no regex-on-content.
  (The prototype also found the *query-side* instrument must come from conversation context; that is
  tracked there, separate from this doc's *document-side* facet.)
- **Level / domain → priors / optional facets.** Level IV (reference) vs III (work instruction) vs
  Troubleshoot is a useful intent prior; Biological/Manufacturing/QC a domain filter. Start as stored
  metadata; wire into scoring only if measured to help.
- **Image description → real content.** Once vision works, the description is text that chunks and
  embeds like any other — recovering the visual half of Level IV manuals.

## 4. Image vision fix + cleaner fidelity audit

**Vision fix (the confirmed bug).** Replace the image-analysis model with an actual vision model
(pull one into Ollama — e.g. a `qwen2.5-vl`, `llava`, or `gemma3`-vision variant; decide by on-hardware
quality/latency, per the Spike-08 "benchmark natively" rule). Re-run image analysis on the image docs,
and **assert descriptions are non-empty** (the current silent fail-open is what hid this — add a
post-condition that a non-empty image list yields non-empty descriptions, else log loudly).

**Decoupling vs. "give ornith vision" (decided: decouple).** ornith is a fine-tuned `qwen35` *text*
model; adding vision is not a fine-tune — it is the LLaVA recipe (vision encoder + a trained projector
into the LLM's embedding space + multimodal instruction-tuning), i.e. a training project. The clean way
to get a *domain* vision model is to re-run ornith's fine-tune on a **Qwen2.5-VL** base (the Qwen family
already ships vision), tracked under [`finetune-target-model.md`](finetune-target-model.md) — NOT bolting
vision onto the text checkpoint. But this task only needs image→text **at ingest**, so we **decouple**:
an off-the-shelf VLM does image description at ingest; ornith stays the grounded text generator at answer
time. This is cheaper, swappable, and keeps the fine-tune untouched. A domain VL model (ornith-VL) is
only justified by a *future answer-time* multimodal feature (FSE photographs an error screen and asks) —
out of scope here, noted for the fine-tune plan.

**Fidelity audit (the broader suspicion).** Quantify what else the cleaner loses:
- extraction coverage — which docs got 0 images when the source clearly has figures;
- tables / multi-column layout — are they preserved, flattened, or garbled;
- PDF text-extraction quality on the current fork (the prior "12/51 usable" era should be gone — verify);
- per-doc-type (pdf/docx/xlsx/pptx) a small usable/garbled/empty tally.
Output: a short evidence table so we fix the biggest losses first, not guess.

**Phase 1 audit — RESULTS (2026-08-16, 293 source docs).** The images were *not* the biggest loss:

| loss | scale | detail |
| :-- | :-- | :-- |
| **legacy `.doc`** | **50 docs (17%)** | every one is the placeholder `"Unsupported Document: … (DOC not yet supported)"` — zero content, actively polluting retrieval (incl. real SOPs like *FACS Operation/Calibration*). The cleaner's `default` case guards binaries out. **Biggest loss.** |
| images | 27 docs, 114 imgs | 114/114 descriptions empty; JSON image entries have no description field (`[filename, asset_path]`) — vision output never stored |
| tables | 5 total / 293 | implausibly low for table-heavy SOPs → tables flattened/lost |
| short PDFs | 12 / 209 | possible extraction failures to spot-check |
| legacy `.xls` | 1 doc | same placeholder |

Status: APPROVED 127 · ARCHIVED 92 · DRAFT 23 · none 51 (**39% non-current**). Levels: III 169 · Troubleshoot
51 · II 46 · **IV 18 (all PDF — the instrument manuals)** · I 9. **Decision: Phase 2 = `.doc` conversion
first** (bigger + simpler win than images); `textutil` (macOS-native) is the local converter, with
antiword/soffice as the Linux/RC fallback.

**Image EXTRACTION coverage (not just descriptions) — a second image gap.** Auditing which extractors
pull embedded images: **docx** (`word/media/`) and **pptx** (`ppt/media/`) do; standalone images do; but
**PDF extracts ZERO images** (text only) and the new `.doc`→text path (`textutil`) drops images. Since
**PDFs are 209 docs (71%) including all 18 Level IV instrument manuals**, the diagram-heavy instrument
references have *no image extraction at all* — a bigger image gap than the broken descriptions. So image
work is two problems: **(a) EXTRACT** embedded images per-format (PDF is the priority — likely poppler
`pdfimages` or a Go lib; `.doc` via an image-preserving conversion), then **(b) DESCRIBE** them with a
real VLM. Text conversion and image extraction must be planned together, not format-by-format.

## 4b. Text extraction quality (landed 2026-08-17)

A quality pass on the cleaner's TEXT output (PR #13), triggered by fragmented `.md`:
- **PDF text now via poppler `pdftotext`** (was the pure-Go `ledongthuc/pdf`, which mangled word spacing —
  "Software" → "Softwa re" 349× in one manual, 17 intact). poppler is already a dep (image extraction);
  the Go parser stays as an off-host fallback. Corpus-wide "Softwa re" 349 → 0.
- **`normalizeExtractedText` now folds typography + reflows wraps**, uniformly across pdf/doc/docx/pptx:
  ligatures→ASCII (1,693→0, "ﬁled"≠"filed" broke search), NBSP→space (2,600→0), smart quotes (3,039→0),
  conservative sentence reflow (hard PDF line-wraps rejoined; lists/tables/headings preserved), and
  standalone page-marker + running-header/footer stripping ("Page 3 of 7" noise → 0).

## 5. Architecture & plumbing

- **Cleaner** already has the path (`SourcePath`, [cleaner.go:170](../../../services/mika_cleaner/cleaner.go#L170)).
  Keep emitting it in the sidecar JSON (it already does, `source_path`). No cleaner change needed for
  facets — the loss is downstream. (Cleaner *does* change for the vision fix.)
- **Ingest / `normalize_document`**: BEFORE stripping the overview, parse `Source Path` (or the JSON
  `source_path`) into `{status, level, domain, instrument}` and attach to `NormalizedDoc.metadata`.
  Keep stripping the raw path from the body (hygiene). Derive `instrument` from the Level IV filename.
- **Store schema**: add `status`, `level`, `domain`, `instrument` string columns (schema evolution via
  the existing `_evolve_schema`/`add_columns` — no full rebuild). These are metadata, not embedded.
- **Retrieval**: apply `status → mass` as a score multiplier in the ranking (and later in the `molctx`
  reranker as atom mass); expose `instrument`/`level`/`domain` for filtering/priors.

## 6. Re-ingest / backfill strategy

- **Facets**: backfill-only — `add_columns` + a metadata pass that re-parses each doc's path and writes
  `{status, level, domain, instrument}`. **No re-embed** (embeddings don't change). Cheap.
- **Image descriptions**: these DO change the text → the affected docs must be re-cleaned (vision) and
  **re-embedded** — but only the ~27 image docs (the incremental fingerprint skips the rest).
- Net: one cheap metadata backfill + a bounded re-embed of the image docs. No full-corpus rebuild.

## 7. Phases (build in reviewed slices)

1. **Fidelity audit** (read-only) — the evidence table of §4. ✅ Done — `.doc` (50) > images (27) > tables.
2. **`.doc`/`.rtf` text conversion** — ✅ Landed: `textutil`/antiword/soffice converter with an output
   prose-guard (corrupt → placeholder). Validated 56/56 real `.doc` recover text. (Images inside `.doc`
   still dropped — see image-extraction slice.)
3. **Cross-format image EXTRACTION** — PDF ✅ landed (`pdfimages`, graceful, abs-path guard). Validated:
   18/18 Level IV manuals, **5,117 images recovered (was 0)**. **CCITT/JBIG2 fix ✅** — `-all` dumped 431
   images as raw, undecodable CCITT-fax bitstreams (+ 431 phantom `.params` records); these were whole
   **scanned SOP pages**. Switched to `pdfimages -png -j` (JPEG native, everything else rendered to PNG):
   corpus-wide **0 undecodable, 0 phantom records**, the 431 scans now decode to PNG. Still pending: route
   `.doc` through an image-preserving path (docx/pptx already extract); 4 `.emf` vector assets remain
   (allowlist-skipped).
4. **Vision fix** — ✅ Machinery landed (`services/mika_cleaner/vision.go`, `-describe`), image-as-unit
   ingestion landed (`services/ingest/.../figures.py`). Measured native pick: **gemma4:31b** (local,
   vision-capable, ~8s/figure warm, accurate on real figures, self-classifies decorative images as
   `NON-TECHNICAL`) — no model download needed. Filter/budget: byte-size floor (≥3KB drops ~39%) +
   content-hash **dedup across the corpus** (~30% are exact duplicates) → **2,616 unique describable**
   images (from 6,201 records). Pass is **resumable** (persisted hash→desc cache), **budgeted**, and
   **fail-loud** (empty model reply is surfaced as an error, never swallowed — the guard that would have
   caught the ornith bug). Descriptions become their own retrievable, citable **figure chunks** (source
   `document.figure`), folded into the ingest fingerprint so re-describing re-embeds only that doc.
   The prompt is **mode-adaptive**: TRANSCRIBE a document page vs DESCRIBE a figure (validated — a decoded
   scanned SOP page transcribed at 18/18 ground-truth tokens). **Remaining: run the full batch** (now
   ~8–15h with page transcription, resumable) + re-ingest the image docs.
5. **Path-facet plumbing** — parse `{status, level, domain, instrument}` at ingest, evolve the schema,
   backfill (no re-embed).
6. **Status-as-mass in retrieval** — the certain quality win (suppress ARCHIVED/DRAFT); measure on the
   Spike 09 judge harness (APPROVED-should-win queries), not a proxy.
7. **Instrument atom** — feed the Level IV instrument facet into the `molctx` reranker; revisit the
   Spike 10 prototype with a *reliable* instrument atom + context-sourced query instrument.

## 8. Risks & open questions

- **PII/hygiene**: derived facets are clean, but the parser must never let the raw `Mika/Documents/…`
  path into answer text or citations. Add a test asserting it doesn't (mirrors the existing overview-
  strip test).
- **Vision model cost/quality**: a 7B-ish VL model per image over the corpus is a one-time ingest cost;
  pick by measured quality on a few real figures, and keep the fail-LOUD post-condition.
- **Status mass values** (0.3/0.6/1.0) are guesses — tune on the judge harness; ARCHIVED must not be so
  low it becomes de-facto removal (the whole point is "still available").
- **Instrument parsing** from filenames: Level IV naming may be inconsistent; needs a small canonical
  map + a coverage check (how many Level IV files yield a clean instrument).
- **Domain/level scoring**: unproven; keep as stored metadata until measured.

## 9. Success criteria

- Image docs carry non-empty, on-topic descriptions; a diagram-only answer becomes retrievable.
- `{status, level, domain, instrument}` present on every chunk; raw internal path absent from answer
  text (test-enforced).
- On the judge harness, an APPROVED doc outranks its ARCHIVED/DRAFT twin at equal relevance, without the
  archived one becoming unreachable.
- Facet backfill runs without a full re-embed; only image docs re-embed.

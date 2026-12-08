---
status: implemented
date: 2026-08-17
deciders: Project Lead
supersedes:
superseded-by:
---

# Figure-Grounded Answers & Corpus Text Fidelity

Built in PR #13 (`feat/vlm-image-descriptions`). This documents the end-to-end capability that lets a
grounded answer show **the right figure next to the step it illustrates**, and the text-extraction
quality pass that shipped alongside it. Builds on
[`../../plans/design/corpus-fidelity-and-structured-facets.md`](../../plans/design/corpus-fidelity-and-structured-facets.md)
(phases 4–7) and [`../../plans/design/canonical-part-locators.md`](../../plans/design/canonical-part-locators.md).

## Status

`implemented` — merged; validated live on the local corpus (293 docs, ~2,600 describable figures). The
one-time full vision describe run extends coverage across the whole corpus; the machinery below is final.

## 1. Problem

The diagram-heavy Level IV instrument manuals are **half visual**. The old pipeline lost that half twice
over: images were extracted but never described (the cleaner called `ornith`, a text-only model, and
**failed open** so 6,201/6,201 descriptions were silently empty), and even a described figure had nowhere
to land in retrieval. An FSE asking "how do I remove the casing" needs the *diagram*, beside the step.

## 2. The figure pipeline (generate → unit → place)

Six stages, each a seam:

1. **Extract** (`services/mika_cleaner`, Go). `pdfimages -png -j` recovers embedded images as decodable
   PNG/JPEG (see §4 on CCITT); provenance (page, dims) and a page-text caption are captured up front.
2. **Describe** (`vision.go`, `-describe`). A real VLM (**gemma4:31b** — the only local vision-capable
   model) describes each image. A SEPARATE, resumable pass — not inline — so it can **dedup by content
   hash** across the corpus (~30% of assets are exact duplicates), **size/format-filter** (skip <3KB and
   undecodable formats), **budget**, and **fail loud** (an empty reply is surfaced as an error, never
   swallowed — the guard that would have caught the original bug). The prompt is **mode-adaptive**:
   TRANSCRIBE a scanned document page vs DESCRIBE a figure — the model picks. `think:false` is mandatory
   (gemma is a reasoning model). Descriptions persist to a hash-keyed cache (`.vision_cache.json`).
3. **Ingest as units** (`figures.py`, Python). Each described image becomes its own retrievable, citable
   **figure chunk** (`source=document.figure`, cited to its parent manual), carrying the asset filename.
   Byte-identical images (same screenshot on two pages, different filenames) are **deduped by content
   hash** here so one visual = one unit. Folded into the ingest fingerprint → re-describing re-embeds only
   that doc. The doc body still strips the `## Visual Assets` block — images live as units, not prose.
4. **Retrieve**. Figure units retrieve like any chunk (dense + BM25). No source filter excludes them.
5. **Label & place** (`rag.py`). Retrieved figures enter the model's context as a labeled *"Figures
   available"* list — `[Figure 1]`, `[Figure 2]`, … — assigned by one `_figure_refs` ordering used for
   BOTH the context and the answer envelope, so a marker always resolves to the right image. The persona
   instructs the model to drop `[Figure N]` inline **at the step it illustrates**. The envelope carries a
   `figures` list (label, image, caption).
6. **Render** (`web.py` + `static/chat.html`). `GET /api/asset?name=` serves the bytes, path-safe
   (basename only, resolve-under-dir, raster allowlist). The UI swaps each `[Figure N]` marker for the
   image inline; anything the model doesn't place falls back to a gallery, so no image is ever lost.

**Why the model places the figures, not geometry:** the answer is a *synthesis*, not a copy of a source
page, so source-paragraph anchoring (the canonical-part-locators approach) can't map a figure to an
*answer* step. The model, which authors both the steps and reads the figure descriptions, is the only
component that knows which figure belongs to which step. Geometry-based anchoring remains the path for
*precise citations into source docs*; inline *answer* placement is model-driven.

## 3. Security notes

- **Asset serving** is path-safe: `name` is reduced to a basename, must resolve directly under
  `ASSETS_DIR`, and must match a raster allowlist. Verified `../../etc/passwd` → 404.
- **`[Figure N]` markers are model output.** The UI validates the number against our own `figures` list
  and takes `src` from our data (never the marker), so a marker cannot inject. The general `esc()` is
  attribute-safe (encodes both quote chars) and URL values are `encodeURIComponent`-d.

## 4. Text-extraction fidelity (shipped alongside)

A quality pass on the cleaner's TEXT output, triggered by fragmented `.md`. All uniform across
pdf/doc/docx/pptx via `normalizeExtractedText`:

| fix | before | after | why it mattered |
| :-- | :-- | :-- | :-- |
| **PDF text via poppler `pdftotext`** (was pure-Go `ledongthuc/pdf`) | "Software" split to "Softwa re" 349× | 0 | the Go parser mangled word spacing → broken retrieval tokens |
| **CCITT/JBIG2 → PNG** (`-png -j`, was `-all`) | 431 raw undecodable `.ccitt` + 431 phantom `.params` | 0 | they were whole **scanned SOP pages** invisible to the corpus |
| **Ligatures → ASCII** | 1,693 (`ﬁ`≠`fi`) | 0 | "ﬁled" never matched a search for "filed" |
| **Reflow hard-wrapped prose** | 571 wraps (one file) | ~61 (intentional heading skips) | PDF visual line-breaks fragmented sentences |
| NBSP / smart quotes / dashes → ASCII | thousands | 0 | tokenizing + exact-match |
| Page markers + running headers stripped | "Page 3 of 7" noise | 0 | per-page noise, not content |
| **Metadata notes stripped at ingest** | every chunk carried `image_extraction_note` | 0 | pure processing noise diluting embeddings |

## 5. Learnings (the durable lessons)

- **`think:false` is mandatory for every ornith/gemma call.** They are reasoning models; without it they
  spend the token budget on a hidden trace and return EMPTY content. This bit us THREE times — enrich,
  the vision pass, and the RAG answer path (intermittent blank answers). Any new call to a local reasoning
  model must set it. See [[patronus-architecture-decisions]].
- **Fail LOUD on empty model output.** The original broken-vision bug hid for so long purely because the
  describe path failed open. A non-empty input that yields no output is an error, not a silent "".
- **Prefer the mature tool over the pure-Go convenience for extraction.** `ledongthuc/pdf` was chosen to
  avoid a dependency, but poppler (already a dep for images) is dramatically better at word spacing.
  Measure extraction quality on real docs, not synthetic fixtures.
- **`-all` preserves fidelity but emits undecodable formats.** poppler `pdfimages -all` dumps CCITT/JBIG2
  as raw bitstreams; `-png -j` decodes them while keeping JPEGs native. What looked like decorative assets
  were whole scanned pages — inspect before dismissing.
- **Dedup by CONTENT, not name.** ~30% of extracted assets are byte-identical (repeated logos/screens);
  filenames and page-tagged text differ, so only a content hash collapses them.
- **Re-cleaning wipes described sidecars.** The describe pass writes descriptions onto sidecar JSONs, but
  a re-clean regenerates them empty (the cache survives, keyed by image hash). **Order: finalize all
  cleaner changes first, then run describe, then ingest.** Re-applying the cache is a cheap `-describe`
  with a tiny budget.
- **Retrieval scope default matters.** The RAG default is Salesforce-cases-only; a document-only corpus
  needs whole-corpus ("deep") search or every query refuses. `DEEP_SEARCH_DEFAULT` makes it configurable.
- **Smoke-test the running system.** Every one of the above answer-path bugs (think:false, deep default,
  figure dedup) surfaced only by actually running the server — not in unit tests.

## 6. Files

Cleaner (Go): `services/mika_cleaner/{vision.go, cleaner.go, harness.go}`. Ingest (Python):
`services/ingest/src/patronus_ingest/{figures.py, rag.py, web.py, normalize.py, pipeline.py, store.py,
persona.md, static/chat.html}`. Tests alongside each.

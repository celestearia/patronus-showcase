# Canonical Part Locators — a content-free document object model

**Status**: PROPOSED (design; data-model decision to settle before building).
**Date**: 2026-08-16.
**Relates to**: [`corpus-fidelity-and-structured-facets.md`](corpus-fidelity-and-structured-facets.md)
(image extraction + provenance already built the top levels) · Spike 10
(typed facets/atoms) · [`entity-disclosure-build.md`](entity-disclosure-build.md) (entity-ID pattern) ·
the figure-grounded-answers thread.

## 1. Objective

Images are now extracted with page/dimension provenance, but they are **disconnected** from retrieval
and answers — the assistant cannot yet show the right figure beside the right repair step. We need a way
to **address every part of a document** (paragraph, figure, table) with a **stable, hierarchical, and
CONTENT-FREE** key, so that:

- a figure can be **anchored to the exact paragraph** it belongs to → figure-grounded answers;
- a citation can point to **`loc.doc.page.paragraph`**, not just "the document" → precise grounding;
- the whole pipeline (retrieval, answers, logs, and the assistant itself) can reason about **positions
  and associations** by ID, with **no raw content** ever flowing — the content-free workflow enforced at
  the data-model level.

## 2. The locator grammar

A **Part Locator** is a dotted path of **enum/index segments** — every segment is a code, never raw text:

```text
imageID = <loc>.<document>.<page>.<paragraph>.<position>
   e.g.   L4  . D0342     . P012 . PR03      . I1
```

| segment | meaning | source | content-free because |
| :-- | :-- | :-- | :-- |
| `loc` | where the doc lives (Level/folder facet) | folder path facet | an enum (`L4`), not the path |
| `document` | stable document id | doc registry | a key (`D0342`), not the title/filename |
| `page` | 1-based page | **explicit** in the PDF | an integer |
| `paragraph` | block index on the page | tags / geometry / VLM (§4) | an ordinal, not the text |
| `position` | ordinal of this image within/after the paragraph | extraction order | an integer |

**Generalises beyond images.** The same locator addresses ANY part: `…P012.PR03` is a paragraph,
`…P012.FIG1` a figure, `…P012.TBL1` a table. So it is a **document object model**, not an image scheme —
and it yields precise **citations** (`cite L4.D0342.P012.PR03`) as a free by-product.

## 3. The registry (the only place raw content is bound)

A **local, never-exported** registry resolves IDs → content: `D0342 → {title, source path}`,
`PR03 → {char offsets / bbox on the page}`, `I1 → {asset file}`. **The IDs are safe to pass anywhere;
the registry is the crown jewel and stays strictly on the machine.** This is the mechanism that lets the
assistant manipulate structure abstractly while raw data never leaves — the content-free discipline made
structural.

## 4. Anchoring strategy — how each level is determined

The spine (`loc.document.page`) rests on **explicit** structure and is rock-solid:

- **page** — every PDF page is a `/Type /Page` object with a `/MediaBox` (exact paper size);
  `pdftotext` delimits pages with form-feeds; `pdfimages -p` tags each image's page. No inference.
- **loc / document** — already derived (the folder-level facet; the file-stem doc-id).

Only **`paragraph`** requires work, because a PDF content stream is *positioned glyphs with no `<p>`
markers*. Tiered, cheapest-first:

1. **Tagged PDFs (`/StructTreeRoot`)** — accessibility-tagged docs carry real `<P>`/`<Figure>`/`<Table>`
   nodes. When present, paragraphs are **explicit**; use them directly.
2. **Geometric inference (default)** — text with coordinates (`pdftotext -bbox`) + image bounding boxes
   (`pdfimages`) → cluster text lines into blocks by gap/indentation, and anchor each image to the
   nearest preceding block. Deterministic, content-free, no model — handles the majority.
3. **VLM (fallback)** — only for layouts geometry can't resolve (multi-column, wrapped figures, scanned
   pages). The VLM reads the page and emits the paragraph anchor + ordinal. Reserved for the hard 20%
   (and, separately, for *describing* caption-less diagrams — the one thing only vision can do).

**Position** is the extraction ordinal within/after its anchor paragraph.

## 5. Freshness service (incremental + locator-stability)

A small service stores, per document, the **file mtime AND its folder's mtime**, and diffs them on each
run:

- **File mtime** catches in-place content edits; **folder mtime** catches add/remove/rename (a folder's
  mtime does not change when a contained file's *content* changes — so both are needed).
- **mtime is a fast filter, not the truth.** Copies/syncs/`touch` can change mtime without content (or
  miss a change). So it is layered with the **content hash** the ingest already computes: mtime → cheap
  skip; content hash → authoritative check on the ones mtime flags.

Two payoffs: (a) it makes the **cleaner incremental** (today it reprocesses everything — the full
re-clean re-did all 293 docs), and (b) it **bounds locator churn** — only changed docs get their
paragraph locators recomputed/remapped, so every reference into an unchanged doc stays valid.

## 6. What it enables

- **Figure-grounded answers.** An image anchored to `…PR03` is pulled in whenever the chunk covering
  paragraph 3 is retrieved → the casing-removal step arrives *with its diagram*. Step-level precision,
  no vision model required for the *association* (only for optional description).
- **Precise citations.** Cite the paragraph, not the document — much stronger grounding + auditability.
- **Content-free reasoning end-to-end.** Locators flow through retrieval, the answer envelope, logs, and
  the assistant; the registry that resolves them never leaves the machine.

## 7. Pipeline integration

1. **Cleaner** emits, per doc, the part locators + a registry fragment (IDs → offsets/assets); paragraph
   anchoring via §4. Image sidecars gain their `imageID`.
2. **Ingest** carries the **locator range** on each text chunk (which paragraphs it covers) and the
   `imageID`s on each image record. No raw content in the IDs.
3. **Retrieval** returns chunks with their paragraph range; the system gathers images whose anchor falls
   in that range and returns them as **figures** in the answer envelope (same mechanism as citations).
4. **Frontend** resolves `imageID` → asset (via the local registry) and renders the figure inline with
   the steps; citations render as `loc.doc.page.para`.

## 8. Stability & versioning

- Locators are **recomputed on change** (scoped by the freshness service), not assumed immortal.
- Anchor `paragraph` to the **most stable** signal available (struct-tree node id when tagged; a
  content-hash-of-block when not) rather than raw ordinal, so small edits don't renumber a whole doc.
- Version the registry so a re-clean can diff old→new locators and migrate references.

## 9. Risks / open questions

- **Paragraph segmentation is the fuzzy level** (untagged PDFs). Geometry gets most of it; measure the
  error rate on real manuals before trusting anchors for figure-grounding.
- **ID stability** under edits — the anchor-to-stable-signal choice (§8) is unproven; needs a spike.
- **The registry is sensitive** — it is the one artifact that binds IDs to content; it must be
  local-only, access-controlled, and never shipped.
- **VLM cost/coverage** — only for the layouts geometry can't resolve; quantify how large that slice is.
- **Scope creep** — this is a data-model foundation; resist building all of it at once. First prove the
  spine + geometric paragraph anchoring on a sample (a spike), then wire figure-grounding.

## 10. Phases

1. **Spike** — on a sample of real manuals: geometric paragraph anchoring (bbox clustering), measure
   anchor accuracy vs the (rare) tagged-PDF ground truth; decide the stability anchor for `paragraph`.
2. **Locators + registry** in the cleaner (spine + geometric paragraphs; VLM fallback flagged, not
   built). Emit `imageID`s + registry fragments.
3. **Freshness service** (file+folder mtime + content-hash backstop) → incremental cleaner.
4. **Ingest** carries locator ranges on chunks + `imageID`s on images.
5. **Figure-grounded answers** — retrieval surfaces figures by paragraph anchor; envelope + frontend
   rendering. (Precise citations fall out of the same locators.)
6. **VLM** — descriptions for caption-less diagrams + paragraph anchoring for the hard layouts.

## 11. Relation to prior work

Builds directly on the fidelity plan's image provenance (already the `loc.doc.page` spine) and the
content-fingerprint incrementality. The enum-ID pattern mirrors the entity-disclosure design. Figure-
grounded answers and precise citations are the user-facing payoffs; the molecular-context facets
(Spike 10) can consume locators as typed atoms later.

"""Image-as-unit ingestion: a described figure becomes its own retrievable chunk.

BUSINESS PURPOSE: the cleaner extracts figures and (via the vision pass) writes a technical description
onto each sidecar image record, but normalize.py deliberately STRIPS the "## Visual Assets" block from
the document body (filenames are noise; image content belongs in its own unit). This module is that unit:
it reads a cleaned doc's sibling `.json` sidecar and turns every DESCRIBED image into a Chunk, so the
visual half of the diagram-heavy Level IV manuals becomes findable and citable to its parent manual.

CRITICALITY: MED (recovers otherwise-invisible content). INTERCONNECTIONS: consumed by
pipeline.ingest_documents (as the `extra_chunks` maker); produces Chunk objects that embed/store exactly
like text chunks. A figure chunk shares its parent's doc_id (so re-ingest replaces figures atomically
with the doc) and is source-tagged `document.figure` so it can be told apart from prose downstream.
"""

from __future__ import annotations

import hashlib
import json
import os
from typing import Any

from .models import Chunk, NormalizedDoc
from .scrub import scrub_text

# A page-context caption can be long and noisy (it is the whole page's running text). Keep only a short
# lead as situating context for the description — the description itself is the signal.
_MAX_CAPTION_CHARS = 300


def sidecar_path(md_path: str) -> str:
    """The `.json` sidecar sibling of a cleaned `.md` document (same stem)."""
    stem, _ext = os.path.splitext(md_path)
    return stem + ".json"


def figure_chunks(md_path: str, doc: NormalizedDoc, clean: bool = True) -> list[Chunk]:
    """Build one Chunk per DESCRIBED image in md_path's sidecar. Returns [] when there is no sidecar, no
    images, or no non-empty descriptions (an undescribed corpus yields nothing — never a crash). Each
    chunk's text is the vision description plus a short caption lead and page provenance, scrubbed to the
    same PII policy as the doc body (emails removed)."""
    path = sidecar_path(md_path)
    try:
        with open(path, encoding="utf-8") as handle:
            data: dict[str, Any] = json.load(handle)
    except (FileNotFoundError, json.JSONDecodeError):
        return []
    images = data.get("images")
    if not isinstance(images, list):
        return []

    assets_dir = os.path.join(os.path.dirname(md_path), "assets")
    chunks: list[Chunk] = []
    seen_assets: set[str] = set()
    for image in images:
        if not isinstance(image, dict):
            continue
        description = str(image.get("ollama_analysis") or "").strip()
        ocr_text = str(image.get("ocr_text") or "").strip()
        if not description and not ocr_text:
            continue  # neither tier produced anything: not a retrievable unit
        filename = str(image.get("filename") or "")
        # De-duplicate BYTE-IDENTICAL images: the same screenshot/diagram is often extracted from several
        # pages under different filenames (measured: ~30% of assets are exact dups). Keyed by content hash
        # (falls back to filename when the asset can't be read, e.g. in unit tests) so one visual = one
        # figure unit — no duplicate thumbnails, no wasted retrieval slots.
        key = _asset_hash(assets_dir, filename) or filename
        if key in seen_assets:
            continue
        seen_assets.add(key)
        text = _figure_text(doc.title, image, description, ocr_text)
        text = scrub_text(text, []) if clean else text
        index = len(chunks)
        metadata = dict(doc.metadata)
        metadata.update(
            {
                "title": doc.title,
                "source": "document.figure",
                "uri": doc.uri,
                "page": image.get("page"),
                "figure_asset": str(image.get("filename") or ""),
            }
        )
        chunks.append(
            Chunk(
                id=f"{doc.id}#fig{index}",
                doc_id=doc.id,
                index=index,
                text=text.strip(),
                metadata=metadata,
            )
        )
    return chunks


def figures_fingerprint_text(md_path: str) -> str:
    """The descriptions concatenated, for folding into the ingest fingerprint. Re-describing an image
    changes this, so the doc is re-embedded; leaving it unchanged keeps the doc's incremental skip. Reads
    the sidecar directly (independent of chunk construction) so the fingerprint is cheap and stable."""
    path = sidecar_path(md_path)
    try:
        with open(path, encoding="utf-8") as handle:
            data = json.load(handle)
    except (FileNotFoundError, json.JSONDecodeError):
        return ""
    images = data.get("images")
    if not isinstance(images, list):
        return ""
    # BOTH tiers are folded in: an OCR pass that adds a transcription must re-embed the doc, or the new
    # text would sit in the sidecar while retrieval kept serving the old chunk.
    parts = []
    for im in images:
        if not isinstance(im, dict):
            continue
        for key in ("ollama_analysis", "ocr_text"):
            value = str(im.get(key) or "").strip()
            if value:
                parts.append(value)
    return "\n".join(parts)


def _asset_hash(assets_dir: str, filename: str) -> str | None:
    """SHA-256 of an asset's bytes, or None if it can't be read (missing file / synthetic test fixture).
    Used to collapse byte-identical images that were extracted under different page-tagged filenames."""
    if not filename:
        return None
    try:
        with open(os.path.join(assets_dir, os.path.basename(filename)), "rb") as handle:
            return hashlib.sha256(handle.read()).hexdigest()
    except OSError:
        return None


def _figure_text(
    doc_title: str, image: dict[str, Any], description: str, ocr_text: str = ""
) -> str:
    """Render the retrievable text for a figure: a provenance header, the describer's text, the OCR tier's
    literal transcription, then a short caption lead. Plain (no markdown) so it embeds as clean content.

    BOTH TIERS APPEAR, and the transcription is ADDITIVE. A description says what the image shows ("a
    screenshot of a log table"); the transcription carries the values printed inside it. Measured, the
    descriptions alone hold 0.4% of an image's numeric tokens versus 81.6% for the transcription -- so a
    search for a part number or error code needs the second, while "how do I pack an instrument" needs the
    first. Dropping either loses a real class of query."""
    page = image.get("page")
    where = f"{doc_title}, page {page}" if page else doc_title
    lines = [f"Figure from {where}."]
    if description:
        lines.append(description)
    if ocr_text:
        lines.extend(["Text in image:", ocr_text])
    caption = str(image.get("caption") or "").strip()
    if caption:
        lines.append(f"Context: {caption[:_MAX_CAPTION_CHARS]}")
    return "\n".join(lines)

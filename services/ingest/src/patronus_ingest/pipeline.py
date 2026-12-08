"""Ingest orchestration: case_thread JSON | cleaned Markdown -> normalize -> chunk -> embed -> LanceDB.

BUSINESS PURPOSE: the end-to-end path that turns scraped cases AND cleaned engineering documents
(services/mika_cleaner) into the corpus. CRITICALITY: HIGH. INPUT: case_thread JSON or .md path(s).
OUTPUT: rows written to LanceDB.
"""

from __future__ import annotations

import glob
import hashlib
import json
import sys
import time
from collections.abc import Callable
from typing import Any, NamedTuple

from . import enrich, store
from .chunk import chunk_document
from .embed import embed_texts
from .figures import figure_chunks, figures_fingerprint_text
from .models import Chunk, NormalizedDoc
from .normalize import normalize_case_thread, normalize_document

# A per-document context maker: NormalizedDoc -> a short searchable descriptor (or "" for none).
Contextualizer = Callable[[NormalizedDoc], str]
# An extra-chunk maker: (source path, NormalizedDoc) -> retrievable units NOT derived from the doc body
# (image/figure units read from the cleaner sidecar). Returns [] when there are none.
ExtraChunker = Callable[[str, NormalizedDoc], list[Chunk]]


class _Pending(NamedTuple):
    """A doc prepared in Phase 1 (normalized + chunked), awaiting the concurrent Phase-2 embed."""

    doc: NormalizedDoc
    chunks: list[Chunk]
    context: str
    fingerprint: str


def ingest_files(
    paths: list[str],
    db_path: str,
    instance_url: str | None = None,
    backend: str | None = None,
    force: bool = False,
) -> dict[str, Any]:
    """Ingest every case_thread JSON file matched by paths into the LanceDB corpus (incremental)."""

    def to_doc(path: str) -> NormalizedDoc:
        with open(path, encoding="utf-8") as handle:
            return normalize_case_thread(json.load(handle), instance_url)

    return _ingest(paths, db_path, backend, to_doc, force=force)


def ingest_documents(
    paths: list[str],
    db_path: str,
    backend: str | None = None,
    contextualize: bool = True,
    force: bool = False,
) -> dict[str, Any]:
    """Ingest every cleaned Markdown document matched by paths (services/mika_cleaner output).

    contextualize=True (default) has the local model write a retrieval context per document (contextual
    retrieval). It is auto-skipped for the deterministic `hash` backend (tests/wiring runs, no Ollama).
    """

    def to_doc(path: str) -> NormalizedDoc:
        with open(path, encoding="utf-8") as handle:
            return normalize_document(handle.read(), path)

    maker: Contextualizer | None = None
    if contextualize and backend != "hash":
        maker = lambda doc: enrich.generate_context(doc.title, doc.text)
    # Documents carry image/figure units from their cleaner sidecar (image-as-unit ingestion): a described
    # figure becomes its own retrievable chunk, recovering the visual half of the manuals.
    extras: ExtraChunker = lambda path, doc: figure_chunks(path, doc)
    return _ingest(paths, db_path, backend, to_doc, maker, extras, force=force)


def _fingerprint(text: str, mode: str) -> str:
    """A stable ingest fingerprint: content + processing mode. A doc re-ingested identically (same text,
    same enrichment mode) matches and is SKIPPED; a content change, or turning context on/off (mode),
    changes it so the doc is re-processed."""
    return hashlib.sha1(f"{mode}\n{text}".encode()).hexdigest()


def _ingest(
    paths: list[str],
    db_path: str,
    backend: str | None,
    to_doc: Callable[[str], NormalizedDoc],
    contextualize: Contextualizer | None = None,
    extra_chunks: ExtraChunker | None = None,
    force: bool = False,
) -> dict[str, Any]:
    """Shared, INCREMENTAL normalize -> [context] -> chunk (+extras) -> embed -> store loop.

    Each doc is skipped if an identical version is already in the corpus (fingerprint match) unless
    `force`; otherwise its prior chunks are deleted and the new ones written (idempotent upsert). So
    re-ingesting a glob only pays for new/changed docs, and never duplicates — for cases, documents,
    and (later) emails alike. `extra_chunks` contributes non-body units (figure descriptions) that are
    folded into the fingerprint, so re-describing an image re-embeds that doc but nothing else does.
    """
    db = store.connect(db_path)
    skipped = 0
    dim: int | None = None
    mode = "ctx" if contextualize else "raw"
    matched = _expand(paths)
    total = len(matched)

    # Phase 1 — normalize -> [context] -> chunk for the non-skipped docs (fast text work; per-doc context
    # is a model call and stays here). Nothing is embedded yet: we collect first so Phase 2 can embed
    # every chunk across ALL docs in concurrent batches (embedding is I/O-bound, so one-at-a-time wastes
    # the GPU — the bulk of ingest time). The fingerprint/skip and figure-unit logic are unchanged.
    pending: list[_Pending] = []
    for i, path in enumerate(matched, 1):
        doc = to_doc(path)
        fig_fp = figures_fingerprint_text(path) if extra_chunks else ""
        fingerprint = _fingerprint(
            f"{doc.text}\x00fig\x00{fig_fp}" if fig_fp else doc.text, mode
        )
        if not force and store.has_fingerprint(db, doc.id, fingerprint):
            skipped += 1
            _progress(i, total, f"skip (unchanged): {doc.title}")
            continue
        _progress(i, total, f"{doc.title} …")
        context = contextualize(doc) if contextualize else ""
        doc_chunks = chunk_document(doc)
        if extra_chunks:
            doc_chunks = doc_chunks + extra_chunks(path, doc)
        if not doc_chunks:
            _progress(i, total, f"empty (no chunks): {doc.title}")
            continue
        pending.append(_Pending(doc, doc_chunks, context, fingerprint))

    # Phase 2 — embed every chunk's CONTEXT-ENRICHED text across all pending docs, concurrently.
    started = time.monotonic()
    all_vectors = embed_texts(
        [
            enrich.enrich_for_embedding(p.context, c.text)
            for p in pending
            for c in p.chunks
        ],
        backend,
    )
    if pending:
        _progress(
            total,
            total,
            f"embedded {len(all_vectors)} chunks ({time.monotonic() - started:.1f}s)",
        )

    # Slice the flat vector list back to each doc's chunks (Phase 2 embedded them in this order).
    prepared: dict[str, tuple[_Pending, list[list[float]]]] = {}
    offset = 0
    for p in pending:
        vectors = all_vectors[offset : offset + len(p.chunks)]
        offset += len(p.chunks)
        if vectors:
            dim = len(vectors[0])
        # Last occurrence wins if a doc_id appears twice in one batch (matches the old per-doc
        # delete-then-write upsert; prevents duplicate rows now that the write is batched).
        prepared[p.doc.id] = (p, vectors)

    # Phase 3 — idempotent upsert: delete any prior version of each doc (cheap metadata op), then write
    # ALL new chunks in ONE call. write_chunks rebuilds the FTS index once here, instead of once per doc
    # (the dominant LanceDB cost at scale — 2000 per-doc writes = 2000 full index rebuilds).
    all_rows: list[dict[str, Any]] = []
    for doc_id, (p, vectors) in prepared.items():
        store.delete_doc(db, doc_id)
        all_rows.extend(
            _row(c, v, p.context, p.fingerprint) for c, v in zip(p.chunks, vectors)
        )
    if all_rows and dim is not None:
        store.write_chunks(db, all_rows, dim)
    return {
        "docs": len(prepared),
        "chunks": len(all_rows),
        "skipped": skipped,
        "dim": dim,
        "db": db_path,
    }


def _progress(index: int, total: int, message: str) -> None:
    """One live line per document to stderr (stdout stays clean for the final JSON summary), so a long
    context-enrichment run shows its pace instead of looking hung."""
    print(f"[{index}/{total}] {message[:90]}", file=sys.stderr, flush=True)


def _row(
    chunk: Chunk, vector: list[float], context: str = "", fingerprint: str = ""
) -> dict[str, Any]:
    meta = chunk.metadata
    return {
        "id": chunk.id,
        "doc_id": chunk.doc_id,
        "index": chunk.index,
        "text": chunk.text,
        "case_number": str(meta.get("case_number") or ""),
        "title": str(meta.get("title") or ""),
        "context": context,
        "fingerprint": fingerprint,
        "source": meta.get("source") or "",
        "uri": meta.get("uri") or "",
        "image": str(
            meta.get("figure_asset") or ""
        ),  # figure asset filename (blank for text chunks)
        "vector": vector,
    }


def _expand(paths: list[str]) -> list[str]:
    matched: list[str] = []
    for pattern in paths:
        matched.extend(sorted(glob.glob(pattern)) or [pattern])
    return matched

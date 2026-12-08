"""NormalizedDoc -> Chunks.

BUSINESS PURPOSE: a case is a single problem->resolution unit. Short cases stay whole;
long threads split on paragraph boundaries, and every chunk is prefixed with the case
header so it is never orphaned from its context. INPUT: NormalizedDoc. OUTPUT: Chunks
for embed/store.
"""

from __future__ import annotations

from .models import Chunk, NormalizedDoc

MAX_CHARS = 1800
OVERLAP = 200


def chunk_document(
    doc: NormalizedDoc, max_chars: int = MAX_CHARS, overlap: int = OVERLAP
) -> list[Chunk]:
    """Split a doc into self-contained chunks; a small case yields exactly one."""
    if len(doc.text) <= max_chars:
        return [_make_chunk(doc, 0, doc.text)]

    header = "\n".join(doc.text.splitlines()[:2]).strip()  # title + metadata line
    budget = max(max_chars - len(header) - 2, 400)
    windows = _split_on_paragraphs(doc.text, budget, overlap)
    return [_make_chunk(doc, i, _prefix(header, w)) for i, w in enumerate(windows)]


def _prefix(header: str, window: str) -> str:
    if header and not window.startswith(header):
        return f"{header}\n{window}"
    return window


def _split_on_paragraphs(text: str, size: int, overlap: int) -> list[str]:
    """Greedy paragraph packing; hard-split any paragraph larger than `size`."""
    paragraphs = [p for p in text.split("\n\n") if p.strip()]
    windows: list[str] = []
    current = ""
    for para in paragraphs:
        if len(current) + len(para) + 2 <= size:
            current = f"{current}\n\n{para}" if current else para
            continue
        if current:
            windows.append(current)
            current = ""
        if len(para) <= size:
            current = para
        else:
            step = max(size - overlap, 1)
            windows.extend(para[i : i + size] for i in range(0, len(para), step))
    if current:
        windows.append(current)
    return windows or [text[:size]]


def _make_chunk(doc: NormalizedDoc, index: int, text: str) -> Chunk:
    metadata = dict(doc.metadata)
    metadata.update({"title": doc.title, "source": doc.source, "uri": doc.uri})
    return Chunk(
        id=f"{doc.id}#{index}",
        doc_id=doc.id,
        index=index,
        text=text.strip(),
        metadata=metadata,
    )

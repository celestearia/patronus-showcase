"""Contextual-retrieval enrichment: a one-time, LLM-generated context descriptor per document.

BUSINESS PURPOSE: situate each document so retrieval matches on INTENT, not just literal words
(Anthropic "Contextual Retrieval"). At ingest the local model writes a 1–2 sentence descriptor of what
the document is and what it covers; that context is stored in the `context` column and PREPENDED to
each chunk before embedding, so the right chunks surface for large manuals / image-heavy docs.
CRITICALITY: MED. INTERCONNECTIONS: called by pipeline.ingest_documents; hits Ollama (OLLAMA_URL,
GEN_MODEL). Fail-open by design: on ANY error it returns "" so a context miss never breaks a batch
(ingest still stores the raw chunk + embeds its text, just without enrichment).
"""

from __future__ import annotations

import json
import os
import urllib.request

OLLAMA_URL = os.environ.get("OLLAMA_URL", "http://localhost:11434")
GEN_MODEL = os.environ.get("GEN_MODEL", "ornith:latest")

# The doc text sent to the model is capped: the context needs the gist (title, instrument, topics),
# not the whole file, and a huge prompt is slow. Bounded (NASA: no unbounded inputs to the model).
_MAX_DOC_CHARS = 6000

_CONTEXT_INSTRUCTION = (
    "You are indexing a technical document for a search engine. In ONE or TWO sentences, describe what "
    "THIS document is and what it covers: name the instrument/product and the main topics or procedures, "
    "so the description can be matched to an engineer's question. Output ONLY the description — no "
    "preamble, no quotes, no markdown.\n\n"
)


def generate_context(
    title: str, text: str, url: str | None = None, model: str | None = None
) -> str:
    """Ask the local model for a short searchable context for a document. Returns "" on any failure
    (unreachable Ollama, timeout, bad response) — the caller treats "" as "no enrichment"."""
    prompt = f"{_CONTEXT_INSTRUCTION}Title: {title}\n\n{(text or '')[:_MAX_DOC_CHARS]}"
    body = json.dumps(
        {
            "model": model or GEN_MODEL,
            "stream": False,
            # GEN_MODEL (ornith) is a reasoning model: without this it emits a long thinking trace per
            # document (slow, and empty content under a token cap). We want the 1–2 sentence descriptor
            # directly — think off makes context generation ~3–4× faster with no quality loss.
            "think": False,
            "messages": [{"role": "user", "content": prompt}],
        }
    ).encode("utf-8")
    endpoint = f"{(url or OLLAMA_URL).rstrip('/')}/api/chat"
    try:
        request = urllib.request.Request(
            endpoint, data=body, headers={"Content-Type": "application/json"}
        )
        with urllib.request.urlopen(request, timeout=60) as response:
            payload = json.loads(response.read().decode("utf-8"))
    except Exception:  # noqa: BLE001 — fail-open: a context miss must never abort ingest
        return ""
    return str((payload.get("message") or {}).get("content") or "").strip()


def enrich_for_embedding(context: str, chunk_text: str) -> str:
    """The text actually embedded for a chunk: its document context prepended to the chunk (so the
    vector encodes intent + content). No context → the chunk text unchanged."""
    context = (context or "").strip()
    return f"{context}\n\n{chunk_text}".strip() if context else chunk_text

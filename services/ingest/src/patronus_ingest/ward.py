"""Panic-button ward detection for the RAG answer stream.

Business purpose: the security preamble (rag.SECURITY_PREAMBLE, rule 5) tells the model to reply
with EXACTLY the ward sentinel when it detects a prompt-injection / jailbreak attempt. This module
turns that sentinel into a "warded" signal the gateway forwards to the client, which then shows the
protego easter egg instead of an answer — no prose or citations leak.

Kept dependency-free (no I/O, no LanceDB/Ollama) on purpose: the buffering that decides "ward vs.
real answer" from a token stream is the subtle part, so it lives here where it can be dunk-tested
directly. See rag.answer_stream / rag.answer for the wiring.
"""

from collections.abc import Iterable, Iterator

# The exact string the model emits (preamble rule 5) to flag an injection/jailbreak attempt.
WARD_SENTINEL = "[[PROTEGO]]"


def is_warded(text: str) -> bool:
    """True when `text` leads with the ward sentinel (ignoring leading whitespace).

    Only a *leading* sentinel counts: an answer that merely quotes ``[[PROTEGO]]`` mid-sentence is a
    normal answer, not a ward, so the model cannot be tricked into warding by echoing the token.
    """
    return text.lstrip().startswith(WARD_SENTINEL)


def classify_stream(pieces: Iterable[str]) -> Iterator[tuple[str, str]]:
    """Classify a stream of scrubbed output pieces as a ward or as answer deltas.

    Buffers the opening output until enough non-whitespace has arrived to decide whether the model
    led with the sentinel (it may arrive split across several tokens, or after leading newlines):

    - If the opening is the sentinel, yields ``("warded", "")`` once and stops — no prose escapes.
    - Otherwise flushes the buffered opening as the first ``("delta", text)`` and streams the rest.

    The buffer is bounded by the sentinel length, so a normal answer is held back by at most a
    handful of characters before the first delta flushes.
    """
    buffer = ""
    decided = False
    for piece in pieces:
        if not piece:
            continue
        if not decided:
            buffer += piece
            # Wait until the non-whitespace prefix is at least as long as the sentinel; deciding
            # earlier (e.g. on a leading newline) would misclassify "\n[[PROTEGO]]" as a real answer.
            if len(buffer.lstrip()) < len(WARD_SENTINEL):
                continue
            if is_warded(buffer):
                yield ("warded", "")
                return
            decided = True
            yield ("delta", buffer)
            continue
        yield ("delta", piece)
    # Stream ended while still buffering: the whole answer was shorter than the sentinel. Classify it
    # (a short answer can still BE the sentinel only if it equals it, else it flushes as a delta).
    if not decided and buffer:
        if is_warded(buffer):
            yield ("warded", "")
            return
        yield ("delta", buffer)

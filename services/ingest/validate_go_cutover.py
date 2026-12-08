#!/usr/bin/env python3
"""Cutover validation: the Go RAG vs the Python worker on the IDENTICAL corpus.

BUSINESS PURPOSE: evidence for making the Go query RAG the default chat path (Docs/plans/infra/
go-rag-rewrite.md §9). Exports the live LanceDB to the SQLite snapshot both sides use, then compares
retrieval + refusal (deterministic) over many queries and full-answer quality (eyeball) over a few.
Generation is non-deterministic, so answer TEXT is shown, not asserted. Run from services/ingest (venv +
Ollama). CRITICALITY: MED (ops validation).
"""
from __future__ import annotations

import json
import subprocess
import sys
import time
from pathlib import Path

from patronus_ingest import guardrails, rag

REPO = Path(__file__).resolve().parents[2]
LANCE = "data/patronus.lance"
SNAPSHOT = "data/patronus_corpus.db"
RAG_CLI = "/tmp/rag-cli"

RETRIEVAL_QUERIES = [
    "how do I upgrade the Arbor software to SW3.0",
    "calibration procedure for the pressure transducer",
    "electroporation buffer storage temperature",
    "how to clean and maintain the processing assembly",
    "firmware update steps for the instrument controller",
    "how to export diagnostic log files",
    "recommended periodic maintenance schedule",
    "installation and operational qualification steps",
    "how do I bake a chocolate cake",   # off-topic -> both refuse
    "what is the capital of France",    # off-topic -> both refuse
]
ANSWER_QUERIES = [
    "how do I upgrade the Arbor software",
    "calibration procedure for the pressure transducer",
]


def setup() -> None:
    subprocess.run(["go", "build", "-o", RAG_CLI, "./cmd/rag"], cwd=REPO, check=True)
    if not (REPO / "services/ingest" / SNAPSHOT).exists():
        subprocess.run([sys.executable, "-m", "patronus_ingest", "export-snapshot",
                        "--db", LANCE, "--out", SNAPSHOT], check=True)


def go(q, retrieve_only):
    cmd = [RAG_CLI, "--db", SNAPSHOT, "--deep", "-k", "5", q]
    if retrieve_only:
        cmd.insert(-1, "--retrieve-only")
    return json.loads(subprocess.run(cmd, capture_output=True, text=True, check=True).stdout)


def py_retrieve(q):
    policy = guardrails.load_policy()
    refusal, hits, _ = rag._retrieve_context(q, LANCE, 5, None, policy, deep_search=True)
    return (True, []) if refusal is not None else (False, [h.get("id") for h in hits])


def jaccard(a, b):
    sa, sb = set(a), set(b)
    return len(sa & sb) / len(sa | sb) if (sa | sb) else 1.0


def main() -> int:
    setup()
    print("=== RETRIEVAL + REFUSAL PARITY ===")
    ref_agree = jac = 0.0
    for q in RETRIEVAL_QUERIES:
        g = go(q, True)
        g_ref, g_ch = g.get("refused", False), g.get("chunks", [])
        p_ref, p_ch = py_retrieve(q)
        ref_agree += (g_ref == p_ref)
        j = jaccard(g_ch, p_ch)
        jac += j
        print(f"  [{'OK ' if g_ref == p_ref else 'DIFF'}] {'REFUSE' if p_ref else f'jac={j:.2f}':>10}  {q[:50]}")
    n = len(RETRIEVAL_QUERIES)
    print(f"\n  refusal agreement: {int(ref_agree)}/{n} | mean chunk Jaccard: {jac/n:.3f}")

    print("\n=== ANSWER QUALITY (full generation, eyeball) ===")
    for q in ANSWER_QUERIES:
        t = time.time(); g = go(q, False); gt = time.time() - t
        t = time.time(); p = rag.answer(q, LANCE, 5, None, None, deep_search=True); pt = time.time() - t
        ga = "REFUSED" if g.get("refused") else (g.get("answer") or "")[:160]
        pa = "REFUSED" if p.get("refused") else (p.get("answer") or "")[:160]
        print(f"\n  Q: {q}\n    GO ({gt:4.1f}s): {ga}\n    PY ({pt:4.1f}s): {pa}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

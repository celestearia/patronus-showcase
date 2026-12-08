"""CLI for the ingest service.

  python -m patronus_ingest ingest <glob...> [--db PATH] [--backend ollama|hash]
  python -m patronus_ingest search "<query>" [--db PATH] [-k N] [--backend ...]

BUSINESS PURPOSE: run and inspect the pipeline from the shell / a container.
"""

from __future__ import annotations

import argparse
import json
import os

from . import store
from .embed import embed_texts
from .pipeline import ingest_documents, ingest_files

DEFAULT_DB = os.environ.get("LANCE_DB", store.DEFAULT_DB_PATH)


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(prog="patronus_ingest")
    sub = parser.add_subparsers(dest="cmd", required=True)

    ing = sub.add_parser(
        "ingest", help="ingest case_thread JSON files (incremental: skips unchanged)"
    )
    ing.add_argument("paths", nargs="+")
    ing.add_argument("--db", default=DEFAULT_DB)
    ing.add_argument("--instance-url", default=None)
    ing.add_argument("--backend", default=None, choices=[None, "ollama", "hash"])
    ing.add_argument(
        "--force", action="store_true", help="re-ingest even unchanged inputs"
    )

    ingdoc = sub.add_parser(
        "ingest-docs", help="ingest cleaned Markdown documents (incremental)"
    )
    ingdoc.add_argument("paths", nargs="+")
    ingdoc.add_argument("--db", default=DEFAULT_DB)
    ingdoc.add_argument("--backend", default=None, choices=[None, "ollama", "hash"])
    ingdoc.add_argument(
        "--no-context",
        action="store_true",
        help="skip the per-document LLM context (contextual retrieval); faster, less precise",
    )
    ingdoc.add_argument(
        "--force",
        action="store_true",
        help="re-ingest even unchanged docs (e.g. after changing the context prompt)",
    )

    sea = sub.add_parser("search", help="query the corpus")
    sea.add_argument("query")
    sea.add_argument("--db", default=DEFAULT_DB)
    sea.add_argument("-k", type=int, default=5)
    sea.add_argument("--backend", default=None, choices=[None, "ollama", "hash"])

    ask = sub.add_parser(
        "ask", help="RAG: retrieve + answer with the LLM, with citations"
    )
    ask.add_argument("question")
    ask.add_argument("--db", default=DEFAULT_DB)
    ask.add_argument("-k", type=int, default=5)
    ask.add_argument("--backend", default=None, choices=[None, "ollama", "hash"])
    ask.add_argument(
        "--model", default=None, help="generation model (default: GEN_MODEL env)"
    )
    ask.add_argument(
        "--deep",
        action="store_true",
        help="Deep Search: widen retrieval to the whole corpus (cases + documents), not just cases",
    )

    exp = sub.add_parser(
        "export-snapshot",
        help="export the corpus to a Go-readable SQLite snapshot (for the Go RAG)",
    )
    exp.add_argument("--db", default=DEFAULT_DB)
    exp.add_argument(
        "--out",
        required=True,
        help="path to write the SQLite snapshot (e.g. patronus_corpus.db)",
    )
    exp.add_argument(
        "--embed-model",
        default=os.environ.get("EMBED_MODEL", ""),
        help="model whose vectors these are; written to meta so the Go loader can refuse a mismatch",
    )

    sub.add_parser("serve", help="run the chat test UI (web server)")

    bn = sub.add_parser(
        "bench", help="benchmark speed + quality WITH vs WITHOUT the context column"
    )
    bn.add_argument("--ctx-db", default=DEFAULT_DB, help="corpus ingested WITH context")
    bn.add_argument("--raw-db", required=True, help="corpus ingested with --no-context")
    bn.add_argument("-k", type=int, default=5)
    bn.add_argument("--backend", default=None, choices=[None, "ollama", "hash"])
    bn.add_argument(
        "--model", default=None, help="generation model (default: GEN_MODEL env)"
    )
    bn.add_argument(
        "--judge",
        default=None,
        help="local model to blind-grade A/B quality (e.g. gemma4:31b)",
    )
    bn.add_argument(
        "--queries",
        default=None,
        help="file of questions, one per line (default: built-in set)",
    )
    bn.add_argument(
        "--answers-out",
        default=None,
        help="write full answers + judge rationale here (LOCAL review; kept out of stdout)",
    )

    args = parser.parse_args(argv)
    if args.cmd == "serve":
        from .web import serve

        serve()
    elif args.cmd == "export-snapshot":
        from .export_snapshot import export_snapshot

        if not args.embed_model:
            # FAIL CLOSED. Guessing the embedder is what produced spike_29's phantom recall@5 of 0.60:
            # a snapshot searched with a model it was not embedded by yields cross-latent-space distances
            # that look like retrieval, not like an error.
            parser.error(
                "export-snapshot needs --embed-model (or EMBED_MODEL in the environment): the snapshot "
                "records which model embedded it, and the Go loader refuses a mismatch"
            )
        result = export_snapshot(args.db, args.out, embedding_model=args.embed_model)
        print(json.dumps(result, indent=2))
    elif args.cmd == "bench":
        from . import bench

        if args.queries:
            with open(args.queries, encoding="utf-8") as handle:
                queries = [ln.strip() for ln in handle if ln.strip()]
        else:
            queries = list(bench.DEFAULT_QUERIES)
        report = bench.benchmark(
            queries,
            args.ctx_db,
            args.raw_db,
            args.model,
            args.backend,
            args.k,
            args.judge,
        )
        print(bench.format_report(report))
        if args.answers_out:
            with open(args.answers_out, "w", encoding="utf-8") as handle:
                handle.write(bench.answers_dump(report))
            print(f"\n[answers written to {args.answers_out} — local review only]")
    elif args.cmd == "ingest":
        result = ingest_files(
            args.paths, args.db, args.instance_url, args.backend, force=args.force
        )
        print(json.dumps(result, indent=2))
    elif args.cmd == "ingest-docs":
        result = ingest_documents(
            args.paths,
            args.db,
            args.backend,
            contextualize=not args.no_context,
            force=args.force,
        )
        print(json.dumps(result, indent=2))
    elif args.cmd == "search":
        db = store.connect(args.db)
        vector = embed_texts([args.query], args.backend)[0]
        for row in store.search(db, vector, args.k):
            print(f"[{row.get('case_number')}] {row.get('id')}")
            print(f"  {row.get('text', '')[:180].replace(chr(10), ' ')}\n")
    else:  # ask
        from .rag import answer

        result = answer(
            args.question,
            args.db,
            args.k,
            args.model,
            args.backend,
            deep_search=args.deep,
        )
        print(result["answer"])
        if result["refused"]:
            print(f"\n[refused: {result['reason']}]")
        else:
            # Citations are structured dicts ({ref,label,source_type}) — show their labels.
            raw_citations = result.get("citations")
            citations_list: list[object] = (
                raw_citations if isinstance(raw_citations, list) else []
            )
            labels = [
                str(c.get("label") or c.get("ref") or "")
                for c in citations_list
                if isinstance(c, dict)
            ]
            print("\nCitations: " + ", ".join(label for label in labels if label))


if __name__ == "__main__":
    main()

"""Benchmark: response speed + quality WITH vs WITHOUT the contextual-retrieval `context` column.

BUSINESS PURPOSE: quantify whether contextual retrieval (the per-document LLM context that is embedded
with each chunk and shown to the model) actually earns its cost. It runs one fixed query set against
two corpora that differ ONLY in context — one ingested normally (context embedded + shown), one
ingested with --no-context — and reports:
  - speed:   retrieval latency, generation latency, TRUE token throughput (Ollama eval_count/duration).
  - quality: grounding fraction, refusal rate, retrieval confidence, and an optional local LLM judge's
             blind A/B preference.

CONTENT DISCIPLINE: answer TEXT and the judge's rationale are written to a local answers file only
(--answers-out); stdout/JSON carry numbers, never corpus content. So the harness can run against real
customer documents without their content leaving the machine.

Because generation is deterministic (temperature 0.0 + fixed seed, see rag._chat_payload), the only
variable between the two runs is the retrieved context — a clean isolation of the context column.
"""

from __future__ import annotations

import json
import statistics
import time
import urllib.error
import urllib.request
from dataclasses import dataclass, field
from typing import Any

from . import guardrails, retriever
from .rag import GEN_MODEL, OLLAMA_URL, _chat_payload, _citations, _retrieve_context

# Generic Acme field-service questions — domain phrasing only, no customer specifics — so the query
# set carries no corpus content. Override with --queries <file> (one question per line).
DEFAULT_QUERIES: tuple[str, ...] = (
    "How do I clean the OC processing chamber?",
    "What are the steps to upgrade the instrument software to SW 3.0?",
    "How do I run a static electroporation of cells with mRNA?",
    "What is the daily shutdown cleaning procedure?",
    "How do I load a large volume of mRNA into dendritic cells?",
    "What does a calibration log record and how is it filled in?",
    "The Arbor Aspen won't boot and shows no display. What do I check?",
    "How is a monthly maintenance check performed?",
    "What is the procedure for electrotransfection of 293T cells?",
    "How do I prepare cells expressing hIL2 via electroporation?",
)


@dataclass
class Stage:
    """Content-free metrics for one (query, mode) run. `reply`/`judge_reason` are kept for the LOCAL
    answers file only and are never emitted to stdout/JSON."""

    refused: bool
    retrieve_ms: float
    gen_ms: float = 0.0
    prompt_tokens: int = 0
    out_tokens: int = 0
    tok_per_s: float | None = None
    grounding: float = 0.0
    n_citations: int = 0
    top_distance: float | None = None
    distance_margin: float | None = None
    answer_chars: int = 0
    error: str | None = None
    reply: str = field(default="", repr=False)  # local only

    @property
    def total_ms(self) -> float:
        return self.retrieve_ms + self.gen_ms


def _ollama_generate(question: str, context: str, model: str) -> dict[str, Any]:
    """Generate via the EXACT real chat request (rag._chat_payload) and return reply + true token
    metrics from Ollama's response (eval_count / eval_duration in ns)."""
    request = urllib.request.Request(
        f"{OLLAMA_URL}/api/chat",
        data=_chat_payload(question, context, model, stream=False),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=300) as response:
        obj = json.loads(response.read())
    eval_count = int(obj.get("eval_count") or 0)
    eval_ns = int(obj.get("eval_duration") or 0)
    return {
        "reply": (obj.get("message") or {}).get("content", "").strip(),
        "prompt_tokens": int(obj.get("prompt_eval_count") or 0),
        "out_tokens": eval_count,
        # ns -> tokens/second; guard the divide so a zero-duration reply reports None, not a crash.
        "tok_per_s": (eval_count / (eval_ns / 1e9))
        if eval_ns > 0 and eval_count > 0
        else None,
    }


def _confidence(hits: list[dict[str, Any]]) -> tuple[float | None, float | None]:
    """Retrieval confidence from the dense cosine `_distance` (lower = closer): the nearest hit's
    distance and the gap to the second (a wider margin = a more decisive match)."""
    dists = sorted(h["_distance"] for h in hits if h.get("_distance") is not None)
    if not dists:
        return None, None
    top = dists[0]
    margin = (dists[1] - dists[0]) if len(dists) > 1 else None
    return top, margin


def run_query(
    question: str,
    db_path: str,
    model: str,
    embed_backend: str | None,
    k: int,
    policy: dict[str, Any],
    deep_search: bool = True,
) -> Stage:
    """Retrieve + generate for one question, timing each stage. Never raises on an Ollama failure —
    the error is recorded on the Stage so one bad query can't abort the whole benchmark."""
    t0 = time.perf_counter()
    refusal, hits, context = _retrieve_context(
        question, db_path, k, embed_backend, policy, deep_search
    )
    retrieve_ms = (time.perf_counter() - t0) * 1000.0
    if refusal is not None:  # retrieval gate refused — no generation happens
        return Stage(
            refused=True,
            retrieve_ms=retrieve_ms,
            reply=f"[refused: {refusal.get('reason')}]",
        )

    top, margin = _confidence(hits)
    try:
        t1 = time.perf_counter()
        gen = _ollama_generate(question, context, model)
        gen_ms = (time.perf_counter() - t1) * 1000.0
    except (urllib.error.URLError, TimeoutError, OSError, ValueError) as exc:
        return Stage(
            refused=False,
            retrieve_ms=retrieve_ms,
            top_distance=top,
            distance_margin=margin,
            error=f"{type(exc).__name__}: {exc}",
        )

    reply = gen["reply"]
    _, grounding = retriever.verify_grounding(reply, hits)
    return Stage(
        refused=False,
        retrieve_ms=retrieve_ms,
        gen_ms=gen_ms,
        prompt_tokens=gen["prompt_tokens"],
        out_tokens=gen["out_tokens"],
        tok_per_s=gen["tok_per_s"],
        grounding=grounding,
        n_citations=len(_citations(hits)),
        top_distance=top,
        distance_margin=margin,
        answer_chars=len(reply),
        reply=reply,
    )


_JUDGE_PROMPT = (
    "You are grading two answers to a field-service engineer's question. Judge only how well each "
    "answer addresses the question: correctness, completeness, and directness. Reply with ONLY a JSON "
    'object: {{"winner":"A"|"B"|"tie","score_a":1-5,"score_b":1-5,"reason":"..."}}.\n\n'
    "QUESTION: {q}\n\n--- ANSWER A ---\n{a}\n\n--- ANSWER B ---\n{b}\n"
)


def judge(question: str, ans_a: str, ans_b: str, model: str) -> dict[str, Any]:
    """Blind A/B grade from a local model. Returns {winner, score_a, score_b, reason}; on any failure
    returns a tie so a flaky judge never corrupts the aggregate."""
    payload = json.dumps(
        {
            "model": model,
            "stream": False,
            "keep_alive": "30m",
            "options": {"temperature": 0.0, "seed": 42, "num_ctx": 8192},
            "messages": [
                {
                    "role": "user",
                    "content": _JUDGE_PROMPT.format(q=question, a=ans_a, b=ans_b),
                }
            ],
        }
    ).encode("utf-8")
    try:
        request = urllib.request.Request(
            f"{OLLAMA_URL}/api/chat",
            data=payload,
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(request, timeout=300) as response:
            text = json.loads(response.read())["message"]["content"]
        return _parse_judge(text)
    except (urllib.error.URLError, TimeoutError, OSError, ValueError, KeyError):
        return {"winner": "tie", "score_a": 0, "score_b": 0, "reason": "[judge error]"}


def _parse_judge(text: str) -> dict[str, Any]:
    """Pull the JSON verdict out of the judge's reply (tolerating prose/fences around it)."""
    start, end = text.find("{"), text.rfind("}")
    if start < 0 or end <= start:
        return {"winner": "tie", "score_a": 0, "score_b": 0, "reason": "[unparseable]"}
    try:
        obj = json.loads(text[start : end + 1])
    except ValueError:
        return {"winner": "tie", "score_a": 0, "score_b": 0, "reason": "[unparseable]"}
    winner = str(obj.get("winner", "tie")).strip().lower()
    winner = winner if winner in ("a", "b") else "tie"
    return {
        "winner": winner,
        "score_a": _clamp_score(obj.get("score_a")),
        "score_b": _clamp_score(obj.get("score_b")),
        "reason": str(obj.get("reason", "")),
    }


def _clamp_score(value: Any) -> int:
    try:
        return max(1, min(5, int(value)))
    except (TypeError, ValueError):
        return 0


def benchmark(
    queries: list[str],
    ctx_db: str,
    raw_db: str,
    model: str | None = None,
    embed_backend: str | None = None,
    k: int = 5,
    judge_model: str | None = None,
) -> dict[str, Any]:
    """Run every query against the WITH-context (ctx_db) and WITHOUT-context (raw_db) corpora and,
    optionally, a blind LLM judge. Returns a report of content-free per-query rows + aggregates; each
    row also carries the two replies (for the local answers file, not for stdout)."""
    model = model or GEN_MODEL
    policy = guardrails.load_policy()
    rows: list[dict[str, Any]] = []
    for i, q in enumerate(queries):
        ctx = run_query(q, ctx_db, model, embed_backend, k, policy)
        raw = run_query(q, raw_db, model, embed_backend, k, policy)
        row: dict[str, Any] = {"query": q, "ctx": ctx, "raw": raw}
        if judge_model:
            # Swap A/B by query parity so the judge can't win by favouring a fixed position; map the
            # verdict back to ctx/raw. Skip judging if either side refused/errored (nothing to compare).
            if (
                ctx.reply
                and raw.reply
                and not (ctx.refused or raw.refused or ctx.error or raw.error)
            ):
                ctx_is_a = i % 2 == 0
                a, b = (ctx.reply, raw.reply) if ctx_is_a else (raw.reply, ctx.reply)
                verdict = judge(q, a, b, judge_model)
                row["judge"] = _demap_judge(verdict, ctx_is_a)
            else:
                row["judge"] = {
                    "winner": "n/a",
                    "score_ctx": 0,
                    "score_raw": 0,
                    "reason": "[skipped]",
                }
        rows.append(row)
    return {
        "model": model,
        "k": k,
        "judge_model": judge_model,
        "rows": rows,
        "aggregate": _aggregate(rows, bool(judge_model)),
    }


def _demap_judge(verdict: dict[str, Any], ctx_is_a: bool) -> dict[str, Any]:
    """Translate an A/B verdict back to ctx/raw given which side was shown as A."""
    winner = verdict["winner"]
    if winner in ("a", "b"):
        ctx_won = (winner == "a") == ctx_is_a
        winner = "ctx" if ctx_won else "raw"
    score_ctx, score_raw = (
        (verdict["score_a"], verdict["score_b"])
        if ctx_is_a
        else (verdict["score_b"], verdict["score_a"])
    )
    return {
        "winner": winner,
        "score_ctx": score_ctx,
        "score_raw": score_raw,
        "reason": verdict["reason"],
    }


def _mean(values: list[float]) -> float | None:
    return round(statistics.fmean(values), 3) if values else None


def _median(values: list[float]) -> float | None:
    return round(statistics.median(values), 1) if values else None


def _side_aggregate(stages: list[Stage]) -> dict[str, Any]:
    answered = [s for s in stages if not s.refused and not s.error]
    return {
        "n": len(stages),
        "refused": sum(1 for s in stages if s.refused),
        "errors": sum(1 for s in stages if s.error),
        "median_total_ms": _median([s.total_ms for s in answered]),
        "median_retrieve_ms": _median([s.retrieve_ms for s in stages]),
        "median_gen_ms": _median([s.gen_ms for s in answered]),
        "mean_tok_per_s": _mean([s.tok_per_s for s in answered if s.tok_per_s]),
        "mean_grounding": _mean([s.grounding for s in answered]),
        "mean_out_tokens": _mean([float(s.out_tokens) for s in answered]),
        "mean_top_distance": _mean(
            [s.top_distance for s in stages if s.top_distance is not None]
        ),
    }


def _aggregate(rows: list[dict[str, Any]], judged: bool) -> dict[str, Any]:
    agg = {
        "ctx": _side_aggregate([r["ctx"] for r in rows]),
        "raw": _side_aggregate([r["raw"] for r in rows]),
    }
    if judged:
        verdicts = [r["judge"]["winner"] for r in rows if r.get("judge")]
        agg["judge"] = {
            "ctx_wins": verdicts.count("ctx"),
            "raw_wins": verdicts.count("raw"),
            "ties": verdicts.count("tie"),
            "skipped": verdicts.count("n/a"),
            "mean_score_ctx": _mean(
                [
                    r["judge"]["score_ctx"]
                    for r in rows
                    if r.get("judge") and r["judge"]["score_ctx"]
                ]
            ),
            "mean_score_raw": _mean(
                [
                    r["judge"]["score_raw"]
                    for r in rows
                    if r.get("judge") and r["judge"]["score_raw"]
                ]
            ),
        }
    return agg


def format_report(report: dict[str, Any]) -> str:
    """A content-free text report: per-query metric deltas + the aggregate. No answer text."""
    lines: list[str] = []
    lines.append(
        f"model={report['model']}  k={report['k']}"
        + (f"  judge={report['judge_model']}" if report["judge_model"] else "")
    )
    lines.append("")
    header = (
        f"{'#':>2}  {'mode':<4} {'total_ms':>9} {'retr_ms':>8} {'gen_ms':>8} "
        f"{'tok/s':>6} {'ground':>6} {'cits':>4} {'topDist':>7}  state"
    )
    lines.append(header)
    lines.append("-" * len(header))
    for i, row in enumerate(report["rows"], 1):
        for mode in ("ctx", "raw"):
            s: Stage = row[mode]
            state = "ERR" if s.error else ("refused" if s.refused else "ok")
            lines.append(
                f"{i:>2}  {mode:<4} {_fmt(s.total_ms):>9} {_fmt(s.retrieve_ms):>8} {_fmt(s.gen_ms):>8} "
                f"{_fmt(s.tok_per_s, 1):>6} {_fmt(s.grounding, 2):>6} {s.n_citations:>4} "
                f"{_fmt(s.top_distance, 3):>7}  {state}"
            )
        if row.get("judge"):
            j = row["judge"]
            lines.append(
                f"      judge -> {j['winner']}  (ctx {j['score_ctx']} / raw {j['score_raw']})"
            )
    lines.append("")
    lines.append("AGGREGATE")
    a = report["aggregate"]
    for mode in ("ctx", "raw"):
        m = a[mode]
        lines.append(
            f"  {mode:<4} refused={m['refused']}/{m['n']} errors={m['errors']} | "
            f"median_total={m['median_total_ms']}ms retrieve={m['median_retrieve_ms']}ms "
            f"gen={m['median_gen_ms']}ms | tok/s={m['mean_tok_per_s']} "
            f"grounding={m['mean_grounding']} out_tok={m['mean_out_tokens']} "
            f"topDist={m['mean_top_distance']}"
        )
    if "judge" in a:
        j = a["judge"]
        lines.append(
            f"  judge: ctx_wins={j['ctx_wins']} raw_wins={j['raw_wins']} ties={j['ties']} "
            f"skipped={j['skipped']} | mean_score ctx={j['mean_score_ctx']} raw={j['mean_score_raw']}"
        )
    return "\n".join(lines)


def _fmt(value: float | None, digits: int = 0) -> str:
    if value is None:
        return "-"
    return f"{value:.{digits}f}"


def answers_dump(report: dict[str, Any]) -> str:
    """The full replies + judge rationale as JSON — for LOCAL human review only (never stdout)."""
    out = []
    for row in report["rows"]:
        entry = {
            "query": row["query"],
            "ctx_answer": row["ctx"].reply,
            "raw_answer": row["raw"].reply,
        }
        if row.get("judge"):
            entry["judge"] = row["judge"]
        out.append(entry)
    return json.dumps(out, indent=2, ensure_ascii=False)

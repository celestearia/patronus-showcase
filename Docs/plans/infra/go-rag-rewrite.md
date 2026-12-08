# Go RAG Rewrite — query-time RAG moves to the Go gateway

**Status**: CUT OVER — the Go query RAG is now the **default** chat path (`PATRONUS_GO_RAG_SNAPSHOT`
defaults to `data/patronus_corpus.db`); the Python worker is the automatic fallback (missing snapshot or
`off`). Validated live (§9). The Python worker is **retained as the permanent backup RAG** (not retired) —
a deliberate safety net. Remaining: the Go-ingest tail (case-thread/enrich/entities, §6 Phase 8).
**Upstream spikes**: `spike_13_go_rag_parity` (faithful core, proven),
`spike_12_multi_path_resolutions` (multi-path, reconciled),
`spike_14_go_ingestion_feasibility` (Go ingest, promoted)
**Supersedes scope of**: [`go-multi-path-resolutions.md`](go-multi-path-resolutions.md) (multi-path becomes one layer of this)
**Target packages**: `pkg/rag`, `pkg/ingest` (both landed), `pkg/retrieval` (pending), wired via `pkg/server` / `pkg/llm`

---

## 1. Decision & scope (ratified)

- **Scope: the query-time RAG moves to Go** — retrieval → fusion → MMR → guardrails → grounding →
  generation → multi-path presentation.
- **And ingestion too (revised).** The original plan kept ingestion in Python; `spike_14` disproved the
  "genuinely Python-shaped" assumption — the ingest pipeline is ~635 LOC of stdlib text/JSON/HTTP with the
  hard parts (PDF/PPTX, VLM) already Go in `mika_cleaner`. The **document path is now ported and promoted**
  to [`pkg/ingest`](../../../pkg/ingest) + [`cmd/ingest`](../../../cmd/ingest), byte-identical to Python and
  originally ~5× faster than the *naive* Python ingest — a handler+store design gap, not a language one:
  the Python ingest has since been optimized (batched embed + batched write) to parity (~42 s both).
  Case-thread / enrich / entities are deferred (spike 14 §5).
- **Corpus access: exported snapshot (Option A), now written by Go.** `pkg/ingest` writes the SQLite
  snapshot **directly** (no LanceDB, no pyarrow); `pkg/rag` loads it and runs exact in-memory cosine + BM25.
  Python `export_snapshot.py` remains as the bridge while the Python worker still runs.

### Why not LanceDB-native (Lane B) — empirically closed

`lancedb-go` v0.1.2 was probed end-to-end (see spike 13 §8 + this investigation). The prebuilt arm64 lib
**links** and `Connect`/`OpenTable` open the real corpus, but: **(a)** `FullTextSearch` returns *"Full-text
search is not currently supported"* — the native-BM25 parity that was the entire reason to prefer Lane B is
not wired in the FFI; and **(b)** `VectorSearch` **panics** in the bundled Rust `lance-encoding 0.37.0`
because our file (Python `lancedb 0.37.1`) uses a newer on-disk encoding. v0.1.2 is the latest release
(all pre-1.0). Revisit when `lancedb-go` ships FTS + a lance bump; not viable today.

## 2. Architecture

```mermaid
flowchart TD
    Cleaner[mika_cleaner - Go: PDF/PPTX + VLM] -->|cleaned .md + sidecar| Ingest[pkg/ingest - Go]
    Ingest -->|writes directly| Snap[(SQLite corpus snapshot)]
    Client[SSE chat client] --> Server[pkg/server]
    Server --> RAG[pkg/rag - Answer/AnswerStream]
    Snap -->|loaded at boot / on refresh| RAG
    RAG --> Retr[pkg/retrieval - intent-alpha, RRF+, MMR]
    RAG --> Guard[pkg/rag - guardrails, ward, grounding, citations]
    Retr --> MultiPath[pkg/retrieval - intent gate, clustering, friction]
    RAG --> Ollama[pkg/llm - Ollama chat/embeddings]
```

## 3. Package breakdown

### `pkg/rag/` — the faithful core (port of spike 13, module `goragfull` → `patronus/pkg/rag`)

| File                                           | From spike 13    | Responsibility                                                                             |
| :--------------------------------------------- | :--------------- | :----------------------------------------------------------------------------------------- |
| `retriever.go`                               | `retriever.go` | intent-α,**Intent-Aware RRF+**, **MMR**, sentence grounding (exact constants) |
| `bm25.go`                                    | `bm25.go`      | Okapi BM25 +**LanceDB-faithful tokenizer** (Snowball stem/stopwords/fold/40-cap)     |
| `corpus.go`                                  | `corpus.go`    | snapshot loader + exact cosine dense search (`_distance = 1 − cos`)                     |
| `embed.go`                                   | `embed.go`     | bge-m3 via Ollama (+ deterministic hash backend for tests)                                 |
| `guardrails.go`,`ward.go`,`citations.go` | same             | input/retrieval gates,`[[PROTEGO]]` ward, structured citations                           |
| `rag.go`,`ollama.go`                       | same             | orchestration + chat (security preamble,`think:false`, num_ctx 8192, seed 42)            |

Adds two pure-Go deps to the root module: `github.com/kljensen/snowball` (stemmer) and
`modernc.org/sqlite` (snapshot reader, §4). Both cgo-free — deliberately, so the "no cgo" property holds.

### `pkg/retrieval/` — multi-path layer (fold-in of spike 12, reconciled)

| File              | From spike 12              | Reconciliation on fold-in                                                                                           |
| :---------------- | :------------------------- | :------------------------------------------------------------------------------------------------------------------ |
| `gating.go`     | `ClassifyQueryIntent`    | procedural vs spec_lookup scope gate (additive to α; α still drives fusion)                                       |
| `friction.go`   | `CalculateFrictionScore` | `F = SurfacePenalty + 0.5·Steps + 0.5·Complexity + Invasiveness` (corrected formula)                            |
| `clustering.go` | `ClusterAndRank`         | surface-facet clustering; max-scan threshold (already fixed in spike 12)                                            |
| `multipath.go`  | `BuildMultiPathPrompt`   | **must adopt spike 13's security preamble + untrusted-context fencing + ward** (spike 12's envelope had none) |

**Reconciliation rule (per "don't merge the spikes"):** the multi-path features sit **on top of** the
`pkg/rag` core. Fusion is RRF+ (not spike 12's plain RRF); BM25 is the faithful tokenizer (not k1=1.5); the
prompt envelope inherits the injection defense. Embedding pre-compute uses spike 12's **bounded** pool.

## 4. Corpus snapshot contract — SQLite (Python side, not `pkg/`)

Ingestion exports a **SQLite** snapshot `patronus_corpus.db` (not NDJSON — fits the ratified LanceDB/SQLite
split, and float32 BLOBs are ~22 MB vs. NDJSON's ~120 MB of decimal-text vectors). Python writes it with
the stdlib `sqlite3`; Go reads it with the **pure-Go** driver `modernc.org/sqlite` (no cgo — keeps the
"no cgo" property that killed Lane B from creeping back in).

Schema (one row per chunk): `id, doc_id, source, case_number, title, uri, image, text, context, surface (§facets), vector BLOB (float32 little-endian, 1024 dims)`. Go loads all rows into memory at boot
for exact cosine + BM25; SQLite is the **transport + metadata store**, not the search index. Reload on an
explicit refresh signal. **Known trade-off:** the Go RAG serves a snapshot, so a re-ingest requires a
re-export + reload — acceptable for a mostly-static manual corpus; documented, not hidden.

> Replaces the earlier NDJSON idea: eliminates custom line-parsing, halves-plus the file size, and carries
> the surface facets (§7) in a typed column instead of a JSON field.

## 5. Gateway wiring + SSE contract

`pkg/server` chat handler gains a Go-native path calling `pkg/rag.AnswerStream`, replacing the
`pkg/llm/worker.go` proxy hop to the Python worker for the **query** path. Behind a config flag for a safe
cutover (Go RAG vs. Python worker), so we can A/B in production before removing the proxy.

**The Go stream MUST emit the EXISTING event contract byte-for-byte** (verified in `pkg/llm`, `apps/web`,
and `rag.answer_stream`) — the React client already parses these, so the rewrite is a drop-in:

| event       | payload                                                        | note                                                                  |
| :---------- | :------------------------------------------------------------- | :-------------------------------------------------------------------- |
| `delta`   | `{text}`                                                     | scrubbed token deltas                                                 |
| `done`    | `{citations, entities, figures, grounding, refused, reason}` | citations already live here —**no separate `sources` event** |
| `refusal` | `{answer, reason, citations:[]}`                             | guardrail refusal                                                     |
| `warded`  | `{}`                                                         | `[[PROTEGO]]` panic button                                          |
| `error`   | `{message}`                                                  | fail-closed                                                           |

Multi-path (spike 12) rides as an **additive** optional field on `done` — `done.alternatives: [PathOption…]`
(primary is `citations[0]`/first path; the rest are workarounds). Additive so an older client that ignores
it still works; no contract break, no new event type.

## 6. Phases

1. ✅ **SQLite snapshot export** (Python) — `export_snapshot.py` + `export-snapshot` CLI; atomic write, 8 tests.
2. ✅ **`pkg/rag` core** — spike 13 ported into the module; NDJSON loader → SQLite reader; `snowball` +
   `modernc.org/sqlite` deps; 22 tests.
3. ✅ **Go document ingest promoted** (`pkg/ingest` + `cmd/ingest`) — normalize + chunk + figures + batched
   embed + SQLite store; byte-identical to Python (originally ~5× faster than the naive Python ingest,
   which has since been optimized to parity — the gap was handler+store design, not language). *Replaces the "keep ingest in
   Python" assumption and, once the query path cuts over, retires Python `export_snapshot` too.*
4. ✅ **Surface-facet classification** (`pkg/ingest/classify.go`) — every text chunk tagged
   `instrument_ui|windows_os|cli|hardware_physical|spec_sheet` (priority-ordered keyword **heuristic v1**,
   defaults to instrument_ui); populates the snapshot `surface` column; wired into `IngestDocuments`.
   *Honest: not label-validated — no labelled set exists yet; upgrading to a validated classifier is the
   quality lever for multi-path (§7).*
5. ✅ **`pkg/retrieval` multi-path** — spike 12 reconciled onto the core: intent gating, friction ranking,
   surface clustering, and `BuildMultiPathPrompt` that **inherits the security preamble + fencing**.
   Consumes `rag.Hit.RRFScore` + `Surface`.
6. ✅ **Gateway wiring** — `pkg/gorag.Runtime` implements `llm.ChatRuntime`; `PATRONUS_GO_RAG_SNAPSHOT`
   selects it in `NewWithShutdown` (off by default; bad snapshot logs + falls back to the worker). Verified
   live: real retrieval + ornith → valid `patronus_answer` envelope (summary/step/note blocks + citations).
   *Note: the Answer envelope carries the grounded answer + citations; multi-path `alternatives` and
   figures/entities are not yet surfaced through it — a scoped follow-on.*
7. ✅ **Parity gate** — `TestGoRAGParity` (`pkg/retrieval`), hermetic (hash embedder + fixtures, no Ollama):
   locks dense retrieval order, intent gating (100%), and friction ranking (100%). Runs under `make go-test`.
8. **(Follow-on) complete the Go ingest** — salesforce case-thread path, contextual `enrich`, `entities`,
   each with a parity harness. Note: because the **Python worker is retained as the permanent backup RAG**,
   its data path (Python ingest → LanceDB → `export_snapshot`) is retained too — the Go ingest becomes the
   *primary* producer of the snapshot, not a full replacement of the Python ingest.

## 7. Honest constraints carried in

- **BM25 tops out at 0.83 (full pipeline 0.97), not >0.95/1.00 — and the Snowball tokenizer is *already*
  what gets 0.83.** To be precise about spike 13's measurements: naive whitespace tokenizer = 0.46;
  **adding Snowball stem + stopwords + ASCII-fold + 40-cap = 0.83** (that IS the faithful tokenizer this
  plan ships). The residual 0.17 is engine internals a pure-Go reimpl cannot see — LanceDB's fieldnorm
  quantization and exact stop list — which stemming cannot close. So do not expect ">0.95" from the
  tokenizer; 1.00 needs Lane B (dead today). All non-BM25 stages are exact; 0.97 full-pipeline is the bar.
- **Surface facets** for the multi-path layer are not in the corpus yet (spike 12 used synthetic
  `Surface`) — now an explicit Phase 4 deliverable (not a footnote), tracked with
  [`corpus-fidelity-and-structured-facets.md`](../design/corpus-fidelity-and-structured-facets.md). The
  multi-path engine's accuracy is bounded by this classifier's accuracy.
- **Snapshot staleness** (see §4).

## 8. Verification

- `go test -race ./pkg/rag/... ./pkg/retrieval/...` (ports spike 13's 17 + spike 12's 8 tests + wiring tests).
- **`TestGoRAGParity`** in `pkg/rag/rag_test.go`, run by `make go-test` — **hermetic** (no live Ollama in
  CI): ships a small committed fixture corpus + a query set with **precomputed bge-m3 query vectors** (or
  the deterministic hash embedder), so it's reproducible. Hard assertions:
  - **Dense retrieval chunk-ID Jaccard == 1.00** (exact cosine vs. the recorded expected IDs).
  - **Intent classification accuracy == 100%** (deterministic, no model).
  - **Multi-path friction-ranking accuracy == 100%** (deterministic, no model).
  - BM25 and full-pipeline overlap are **measured and logged, not hard-gated at 1.00** (BM25's ceiling is
    ~0.83 per §7 — asserting 1.00 would be a knowingly-failing gate). A regression *alarm* fires if BM25
    Jaccard drops below a recorded floor (e.g. 0.80).
- SSE contract test: the Go stream emits exactly the §5 events; a golden-file diff against a recorded
  Python `answer_stream` transcript for the same fixture query.

## 9. Cutover validation (Go RAG vs Python worker, identical corpus)

Before flipping the default, the Go RAG (`cmd/rag` / `pkg/gorag`) was compared to the Python worker
(`rag.answer` / `rag._retrieve_context`) on the **same** corpus (the LanceDB export at
`data/patronus_corpus.db`), 12 retrieval queries + 3 full-answer queries. Harness:
`services/ingest/validate_go_cutover.py` (venv + Ollama).

- **Refusal agreement: 12/12 (100%)** — both answer/refuse the identical queries, including off-topic and
  corpus-gap questions.
- **Retrieval overlap: 0.972 mean Jaccard** — matches the spike-13 full-pipeline parity (the only sub-1.0
  case is a lexical query where the Go BM25 differs; it still answered well).
- **Answer quality (eyeball):** on a corpus-gap query both correctly said the procedure isn't in the
  corpus and cited the **same 3 docs**; on an answerable query both grounded + cited the same source.
- **Latency:** Go end-to-end ~8–10 s vs Python ~12–17 s.

**Decision:** cut over — Go is the default, the **Python worker is kept as the permanent backup RAG** (a
deliberate safety net, not a burn-in-then-delete). **Follow-on:** surface multi-path `alternatives`/
figures/entities through the Answer envelope.

This is fantastic empirical work. The POSIX vs. APFS concurrency benchmark is a textbook example of rigorous testing discipline.

Here are my evaluations and official decisions on both points:

---

### 1. Platform POSIX Symlink Atomicity Finding

* **Analysis:** Your benchmark results (`889,689` reads with `0` failures on Debian Trixie `overlayfs`/`tmpfs` vs. `1.3%` transient `EINVAL` on macOS APFS) clearly prove that Linux VFS handles `rename(2)` with strict POSIX atomicity. APFS's transient non-symlink directory state is an OS-specific artifact that never causes `ENOENT` (missing path).
* **Verdict:** The bounded 3×2ms retry for transient `EINVAL` in `CurrentVersion` is a clean, non-masking solution. It allows macOS development to remain green while guaranteeing 100% atomic execution on the production Debian Trixie appliance target.

---

### 2. Decision: Activation Intent Persistence for `L2-apply-b`

To ensure `vPREV` is never orphaned or pruned after an orchestrator crash/restart mid-update, we adopt **Dual Persistence** (mirroring the pattern locked for the Release Trust Floor):

#### **Primary Home: DB Table `trinity_meta.update_activations`**

* **Contents:** `id`, `from_version`, `to_version`, `restore_point_id`, `state` (`staged` | `activating` | `completed` | `rolling_back` | `rolled_back`), `created_at`, `updated_at`.
* **Purpose:** Governed DB record integrated with single-transaction audit logging (`update.activated`, `update.rollback_started`, `update.rollback_completed`) and System Admin UI / Yggdrasil queries.

#### **Local Mirror: `/var/lib/trinity/activation_intent.json`**

* **Contents:** Identical JSON payload (`from_version`, `to_version`, `restore_point_id`, `state`, `created_at`).
* **Purpose:** Written with atomic write + `fsync` **immediately before** the symlink flip in Step 3.
* **Why it's essential:** If PostgreSQL is stopped, quiesced, or undergoing an R4b DB restore during rollback, the orchestrator and `/doctor` CLI can read `/var/lib/trinity/activation_intent.json` **without needing database access**.

#### **Orchestrator Safeguards for `L2-apply-b`:**

1. **Crash Recovery on Startup:** Upon startup, the orchestrator inspects `/var/lib/trinity/activation_intent.json`. If `state == "activating"`, it knows an update was interrupted mid-flight, identifies `vPREV` and `restore_point_id`, and enters automated recovery/rollback.
2. **Prune Safety:** `Prune` reads the active intent record and **refuses to delete `vPREV`** as long as `state != "completed"`.

---

### 3. P2 Confirmations for `L2-apply-b`

* **Un-flipped Current on Error:** Confirmed. An error during `Activate` must never leave state ambiguous; inspect actual symlink state before returning.
* **Single-Flight Guarantee:** Confirmed. `L2-apply-b` enforces single-flight execution so two concurrent update triggers can never run simultaneously.
* **Zip-Slip Protection:** Confirmed. The future package extractor in staging must strictly sanitize target extraction paths to prevent directory traversal (`../`).

You are fully cleared to proceed with `L2-apply-b` under these specs!

# services/ingest

The Python worker's ingestion pipeline: turns scraped Salesforce **case threads** into
the retrieval/training **corpus** in LanceDB. First real component built toward the
architecture in [ADR-0003](../../Docs/adr/0003-service-topology.md) /
[ADR-0005](../../Docs/adr/0005-storage-split-lancedb-sqlite.md).

## Pipeline

```text
case_thread_*.json -> normalize -> chunk -> embed -> LanceDB (vector + BM25)
   (from the           (metadata +   (whole    (bge-m3
    SF scraper)         narrative)    case unit) via Ollama)
```

- **normalize** (`normalize.py`) — extracts the **curated training fields** (case
  number, creation date, subject, description, case summary, case type, case category,
  account name, instrument type / serial number / SW version, FAS, case manager,
  contact name) plus the Chatter feed, into one document. `account_name` and
  `instrument_serial_number` come from the scraper's related-object lookup
  (`Account.Name` / `Asset.SerialNumber`).
- **scrub** (`scrub.py`) — name policy: **staff kept full** (FAS, Case manager),
  **customer contact abbreviated** to `First L.`, **emails removed** (`[email]`),
  **phone numbers kept**.
- **chunk** (`chunk.py`) — a case is one problem→resolution unit; short cases stay
  whole, long threads split on paragraph boundaries with the case header repeated so
  every chunk is self-contained.
- **embed** (`embed.py`) — `bge-m3` via Ollama (Embeddings Model). A deterministic `hash`
  backend exists only to exercise wiring without a model — it is **not** semantic.
- **store** (`store.py`) — LanceDB table with a vector column and a BM25 index.
- **rag** (`rag.py`) — the answer step: retrieve top-k chunks, then have a local model
  (`ornith` via Ollama) answer **grounded only in them**, with case citations. Facts
  come from retrieval, not model memory (ADR-0001). Prototype of the FSE answer path;
  production orchestration is the Go gateway (ADR-0003).
- **chat UI** (`web.py` + `static/chat.html`) — a **test harness** to poke the assistant
  over the corpus and see the answer, citations, **and the retrieved context** (case +
  distance + snippet). `docker compose up chat` → http://localhost:8899. Not the
  production Chat UI (React, per the two-surface design).
- **guardrails** (`guardrails.py` + `guardrails.toml`) — two-layer defense: (1) a cheap
  **retrieval guard** refuses when the best chunk's cosine distance exceeds a calibrated
  threshold (off-topic ~0.5-0.7 vs on-topic ~0.35), *before* calling the model; (2) the
  grounding prompt is the backstop. Also validates input and scrubs output (email
  redaction). Policy (thresholds, messages) is hand-edited **TOML** — retrieval/output
  guards live here; edge/input guards move to the Go gateway when built.

> [!NOTE]
> **Raw input is immutable.** Scraped `case_thread_*.json` are read-only (`0444`) and
> mounted `:ro` in Docker; the pipeline only reads them and writes to LanceDB. Source
> data is never modified in place.

## Run (Docker — recommended)

```bash
docker compose build
# Real bge-m3 embeddings. A co-located `ollama` service reuses the host's already-pulled
# models (~/.ollama mounted in), so no host Ollama config is needed.
docker compose run --rm ingest ingest '/threads/case_thread_*.json'
docker compose run --rm ingest search "instrument will not power on"
docker compose run --rm ingest ask "An Aspen won't boot — what should I check?"  # RAG answer + citations
docker compose up chat       # chat TEST UI over the corpus -> http://localhost:8899
docker compose down          # stop the chat + ollama services when finished
# Wiring only, no model (deterministic hash embeddings):
EMBED_BACKEND=hash docker compose run --rm ingest ingest '/threads/case_thread_*.json'
```

> [!IMPORTANT]
> After any change to `src/` (incl. `chat.html`), run `docker compose build` before
> `up`/`run` — the image bakes in `src/`, so a stale image silently runs old logic.
> The vector dim is fixed at table-create time (bge-m3 = 1024, hash = 256); switching
> backend needs a fresh table (`rm -rf data/patronus.lance`).

> [!NOTE]
> **Performance:** containers use the **host** Ollama over `host.docker.internal` so
> generation runs on the **M2 Max GPU** (a containerised Ollama on Docker Desktop Mac is
> CPU-only, far slower). `keep_alive: 30m` keeps models resident; `num_ctx` is capped at
> 8192 (the model's 256K default bloats the KV cache with no speed gain). The remaining
> warm latency is inherent context-prefill + generation on a ~5.6 GB model.

## Run (host, if LanceDB installs on your Python)

```bash
pip install -e .
python -m patronus_ingest ingest '../../prototype/salesforce_explorer/artifacts/case_thread_*.json' --db ./data/patronus.lance
python -m patronus_ingest search "luer port leak" --db ./data/patronus.lance
```

## Tests (stdlib only, no deps)

```bash
PYTHONPATH=src python3 -m unittest discover -s tests
```

## Known limitations

- **Free-text PII** is cleaned by `scrub.py` (emails, known names, phones-kept). The
  residual gap: a person named in free text but on **no** structured field is not
  caught — broad coverage would need NER. Names are matched from the record's own
  contact fields, so coverage is only as good as those fields.
- The vector dimension is fixed at table-create time; switching embed backend
  (hash 256-d ↔ bge-m3 1024-d) requires rebuilding the table.
- `data/` (the LanceDB corpus) contains customer text and is git-ignored.

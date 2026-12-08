# Demo deployment — OpenFlexure Microscope

The screenshots in the top-level README show Patronus answering real questions over **public** documentation:
the [OpenFlexure Microscope](https://openflexure.org), open hardware from the OpenFlexure Project whose
assembly, wiring and troubleshooting guides are published under the **CERN Open Hardware Licence v2 —
Strongly Reciprocal (CERN-OHL-S-2.0)**. The documentation is fetched from its repository when you build the
demo; it is not copied into this one.

| File | What it is |
| :-- | :-- |
| `build_corpus.py` | Converts the OpenFlexure docs (GitBuilding Markdown) into cleaned documents + figure sidecars for `cmd/ingest` |
| `overlay/*.json` | The demo deployment's vocabulary and taxonomy (OpenFlexure, the OFM configurations, seven parts with diagrams) |
| `capture.mjs` | Drives the running demo in Chrome and captures the README screenshots |

## Run it

The overlay replaces a deployment's `*.local.json`, so run the demo from a **separate git worktree** — it must
not overwrite a real deployment's overlay in your main checkout.

```bash
# 1. The documentation (images are stored in Git LFS).
git clone https://gitlab.com/openflexure/openflexure-microscope.git /tmp/ofm
git -C /tmp/ofm lfs pull --include='docs/**'

# 2. A worktree with the demo overlay.
git worktree add --detach /tmp/patronus-demo HEAD && cd /tmp/patronus-demo
cp demo/openflexure/overlay/vocabulary.json   pkg/deployment/data/vocabulary.local.json
for f in instruments parts part_figures; do
  cp demo/openflexure/overlay/$f.json pkg/taxonomy/data/$f.local.json
done

# 3. The corpus: convert, embed (Ollama: qwen3-embedding:0.6b), mirror the taxonomy.
python3 -I demo/openflexure/build_corpus.py /tmp/ofm /tmp/ofm-corpus
export GOFLAGS=-tags=deployment_local
go run ./cmd/ingest --dir /tmp/ofm-corpus --out data/demo/corpus.db --embed-model qwen3-embedding:0.6b --figures
go run ./cmd/tables --db data/demo/corpus.db --sync-taxonomy

# 4. The gateway (Ollama: ornith-1.5:9b, ministral-3:3b) and the web app.
PATRONUS_GO_RAG_SNAPSHOT=data/demo/corpus.db PATRONUS_SQLITE_PATH=data/demo/gateway.sqlite3 \
PATRONUS_ASSET_DIR=/tmp/ofm-corpus/assets PATRONUS_ADMIN_PASSCODE=<choose one> \
PATRONUS_CONDENSE_MODEL=ministral-3:3b PATRONUS_RESPONSE_CACHE=off go run ./cmd/server &
(cd apps/web && PATRONUS_DEPLOYMENT=local npm run guide && npx vite --host 127.0.0.1)
```

Open `http://127.0.0.1:5173`, claim the instance with the passcode, and ask away. To recapture the
screenshots: `PW_PATH=<playwright package> DEMO_USER=… DEMO_PASSWORD=… node demo/openflexure/capture.mjs <dir>`.

## Two things this corpus taught the pipeline

- **Thin figure text outranks the text it illustrates.** A figure's retrievable text is its description plus the
  page title; with one-line alt text that embeds almost exactly like a question about the page, and indexing
  every step photo let figures displace the page's own steps. The converter indexes only `docs/diagrams/`.
- **Git LFS pointers look like images.** A plain clone has 130-byte pointer files; the converter refuses them
  rather than ship broken figures.

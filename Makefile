# Project Patronus — developer task runner.
#
# BUSINESS PURPOSE: one entry point for the common dev tasks so they stay consistent and
# discoverable. Two runtimes:
#   - LOCAL (default) -> the ingest/ask/search/chat pipeline runs natively in the host venv against
#                        the host GPU Ollama on localhost — fast iteration, NO image rebuilds. LanceDB
#                        has arm64 wheels for the host Python, so this is the day-to-day path until RC.
#   - DOCKER (`*-docker`, kept for the RC) -> the same pipeline in a pinned python:3.12-slim image.
# The host venv also runs the quality gates (ruff / mypy / pytest).
#
# Run `make` or `make help` for the target list.

export PATH := /usr/local/go/bin:/opt/homebrew/bin:$(PATH)

INGEST  := services/ingest

WEB     := apps/web
COMPOSE  = $(DEPLOY_ENV) docker compose -f $(INGEST)/docker-compose.yml
VENV    := $(INGEST)/.venv
PY      := $(VENV)/bin/python
PIP     := $(VENV)/bin/pip
GOCACHE ?= /tmp/patronus-go-cache

# Local runtime config (native venv -> host Ollama on localhost). Override any on the command line.
# NOTE: `?=` takes the FIRST assignment, so a second EMBED_MODEL line here is DEAD. A stale `bge-m3` line was
# silently winning over the qwen3 line below, pointing every local ingest/ask/search at the wrong latent space
# for a qwen3-embedded corpus (spike_29 §9.8 — the same mismatch that faked a retrieval collapse).
EMBED_MODEL ?= qwen3-embedding:0.6b
GEN_MODEL   ?= ornith-1.5:9b
OLLAMA_URL  ?= http://localhost:11434
LANCE_DB    ?= $(INGEST)/data/patronus.lance
# SNAPSHOT is the SQLite corpus the gateway serves. One name, so a second domain's corpus is
# `make snapshot-refresh SNAPSHOT=... LANCE_DB=...` instead of an edit. PROFILE picks the invariant
# set snapshot-verify holds it to: `docs-cases` for a docs+cases corpus, `universal` for any other.
SNAPSHOT    ?= data/patronus_corpus.db
PROFILE     ?= docs-cases

# DEPLOYMENT OVERLAY. The tracked vocabulary + taxonomy are a neutral placeholder (Acme / Arbor). A real
# deployment keeps its own beside them as git-ignored *.local.json files; when they exist, every target that
# RUNS or BUILDS a deployment serves them: Go via the deployment_local build tag (GOFLAGS), Python and the web
# generator via PATRONUS_DEPLOYMENT=local. `make go-test` / `make test` stay on the placeholder, exactly as CI;
# `make deployment-check` proves the local deployment's prompts against its own frozen goldens.
DEPLOYMENT_LOCAL := $(wildcard pkg/deployment/data/vocabulary.local.json)
ifneq ($(DEPLOYMENT_LOCAL),)
DEPLOY_ENV := GOFLAGS=-tags=deployment_local PATRONUS_DEPLOYMENT=local
endif
LOCAL_ENV   := OLLAMA_URL=$(OLLAMA_URL) EMBED_MODEL=$(EMBED_MODEL) GEN_MODEL=$(GEN_MODEL) LANCE_DB=$(LANCE_DB) $(DEPLOY_ENV)

# Pass-through:  make ask Q="Why won't the instrument boot?" ARGS=--deep   |   make ingest-docs ARGS='some/*.md'
Q    ?=
ARGS ?=

.DEFAULT_GOAL := help
.PHONY: deployment-check web-test-shuffle ask-lance search-lance spike-build snapshot-refresh snapshot-verify help setup lint format typecheck test check ingest ingest-docs ask search serve chat clean gateway SERVE SERVE-LAN go-test go-vet dev web web-only web-test web-build build ingest-docker ingest-docs-docker ask-docker search-docker chat-docker down logs

help:  ## Show this help

	@grep -hE '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) \
		| awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

# ---- Host dev environment & quality gates -----------------------------------------------

setup:  ## Create the host venv with the full runtime (LanceDB + pyarrow) + dev tools; enables local run
	python3 -m venv $(VENV)
	$(PIP) install -q -U pip
	$(PIP) install -q -e $(INGEST)
	$(PIP) install -q ruff mypy pytest
	@echo "venv ready at $(VENV) — 'make check' for gates; 'make ingest-docs' then 'make ask Q=…' to run locally"

lint:  ## Ruff lint + format-check the ingest source + tests
	$(PY) -m ruff check $(INGEST)/src $(INGEST)/tests
	$(PY) -m ruff format --check $(INGEST)/src $(INGEST)/tests

format:  ## Ruff auto-format
	$(PY) -m ruff format $(INGEST)/src $(INGEST)/tests

typecheck:  ## Mypy the ingest source (external libs w/o stubs ignored)
	$(PY) -m mypy $(INGEST)/src --ignore-missing-imports

# Deprecations FAIL the run: "zero warnings, per conventions" is a gate, not an aspiration.
test:  ## Run the unit tests (pure-Python; no LanceDB/Ollama needed); deprecation warnings fail
	$(PY) -m pytest $(INGEST)/tests -W error::DeprecationWarning

check: lint typecheck test  ## The gate: lint + typecheck + test (zero warnings, per conventions)



# ---- Go gateway + React frontend --------------------------------------------------------

# Go gateway runtime env, shared by every target that starts the gateway (gateway / SERVE / dev) so they all
# serve the SAME runtime: the cross-encoder reranker (hierarchical retrieval) on top of the Go-native RAG
# snapshot (the config default data/patronus_corpus.db, resolved from the repo root). A down rerank worker
# fails open to routed-only order, so this never blocks startup.
# NOTE: PATRONUS_CLASSIFIER_MODEL (the spike_21 clarify general-vs-specific rescue) is deliberately NOT set —
# these targets now match the ratified code default (config.ClassifierModel ""). spike_21 validated the model in
# isolation, but spike_22's live ON-vs-OFF A/B was byte-identical: it changes no outcomes at the safe hardware
# gate. Re-confirmed on the current build (spike_29 §9.7): 3 clarify-prone queries, both orderings, identical
# confidence/citations/clarify decisions, and no measurable latency difference once models are warm. Set it
# explicitly to experiment (it stays fail-open + hardware-gated).
# PATRONUS_AUDIENCE=internal: these targets serve the organisation's authenticated staff (local host / trusted LAN), so
# answers keep contact PII (email addresses, phone numbers). A customer-facing deploy omits this (defaults to
# "external") and the gateway scrubs contact PII. See config.Config.AllowContactPII / rag.ScrubOutput.
GATEWAY_ENV  = PATRONUS_RERANK=1 PATRONUS_AUDIENCE=internal $(DEPLOY_ENV)

tui:  ## THE OPERATOR TERMINAL — console + sources + corpora + settings + admin shell.  Prompts for the passcode.
	@# The passcode is PROMPTED rather than read from the environment: an admin passcode exported into every
	@# shell ends up in history and in `ps`, and it unlocks a real PTY on the gateway host.
	@$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/patronus-tui

obs:  ## THE CONSOLE — live event viewer; e:event l:level r:request space:pause q:quit
	@$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/obsctl

obs-pipe:  ## Same events as plain text, for piping/grepping.  [EVENT=answer.complete] [LEVEL=ERROR]
	@curl -sN "http://127.0.0.1:8010/stream?backlog=40$(if $(EVENT),&event=$(EVENT))$(if $(LEVEL),&level=$(LEVEL))" \
	  || echo "obsd is not running — start it with: make obsd"

obsd:  ## Serve the observability daemon — console on :8010, ingest socket, durable event file
	$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/obsd

gateway:  ## Serve only the Go gateway at http://127.0.0.1:8000 (Go-native RAG + reranker)
	$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/server

# The FULL stack, reachable over the LAN so a colleague can test. SECURITY: the Go gateway hosts a real PTY shell
# on its Admin routes (RCE by design), so it stays on LOOPBACK (127.0.0.1:8000) and is NEVER bound to the LAN.
# Only the Vite dev server binds outward (0.0.0.0:5173) with HMR; it proxies /api to the loopback gateway and
# hard-denies /api/v1/admin/* at the edge (apps/web/vite.config.ts denyAdmin fires when the dev host is not
# loopback). Net: chat is LAN-reachable, admin/shell is not. NOTE: the dev server serves unminified SOURCE +
# source maps to the LAN (fine on a trusted LAN); `make SERVE-LAN` serves a lean, source-free preview build.
# OBS_CONSOLE=0 skips opening the operator terminal — for the times you restart the stack repeatedly and do
# not want a new window each time. The daemon still runs, so nothing is lost: `make tui` opens it whenever.
OBS_CONSOLE ?= 1

# OPEN_OBS_WINDOW is the ONE definition of "open the console in its own window", shared by SERVE and the
# obs-window target. It is a variable rather than a `$(MAKE) obs-window` sub-invocation on purpose: make
# executes any recipe line containing $(MAKE) even under `-n`, and because SERVE is a single
# backslash-continued command, that made `make -n SERVE` tear down and restart the whole stack for real.
#
# This is the seam that was built for the operator TUI, and it is now pointed at it: the window runs
# `make tui` (cmd/patronus-tui), which carries the live console plus sources, corpora, settings and the
# admin shell. SERVE still does not name a binary, so the window's contents can keep growing here.
# It degrades to printing the command rather than failing: no Terminal.app must never stop the stack.
OPEN_OBS_WINDOW = if command -v osascript >/dev/null 2>&1 \
	  && osascript -e "tell application \"Terminal\" to do script \"cd '$(CURDIR)' && make tui\"" >/dev/null 2>&1; then \
		echo "OPERATOR TERMINAL → opened in a new window ([1]console [2]sources [3]corpora [4]settings [5]shell)"; \
	else \
		echo "could not open a terminal window — run it yourself: make tui"; \
	fi

SERVE:  ## Restart the FULL stack — gateway :8000 + obsd + the OPERATOR TERMINAL + Vite on the LAN :5173
	@set -e; \
	for port in 8000 5173 8010; do \
		pids=$$(lsof -tiTCP:$$port -sTCP:LISTEN 2>/dev/null || true); \
		[ -z "$$pids" ] || { echo "stopping :$$port (pids: $$pids)"; kill $$pids 2>/dev/null || true; }; \
	done; \
	sleep 1; \
	echo "starting the observability daemon (obsd — console API :8010, ingest socket, durable event file)…"; \
	$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/obsd & \
	obsd_pid=$$!; \
	echo "starting Go gateway on 127.0.0.1:8000 (LOOPBACK — the admin PTY shell is never on the LAN)…"; \
	$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/server & \
	gateway_pid=$$!; \
	trap 'kill $$gateway_pid $$obsd_pid 2>/dev/null || true' INT TERM EXIT; \
	for i in $$(seq 1 60); do curl -fsS http://127.0.0.1:8000/healthz >/dev/null 2>&1 && break; sleep 1; done; \
	curl -fsS http://127.0.0.1:8000/healthz >/dev/null 2>&1 && echo "gateway up ✓" || echo "WARNING: gateway did not answer /healthz — the UI will load but /api calls will fail"; \
	for i in $$(seq 1 30); do curl -fsS http://127.0.0.1:8010/healthz >/dev/null 2>&1 && break; sleep 1; done; \
	if curl -fsS http://127.0.0.1:8010/healthz >/dev/null 2>&1; then \
		echo "obsd up ✓"; \
		if [ "$(OBS_CONSOLE)" = "0" ]; then \
			echo "operator terminal skipped (OBS_CONSOLE=0) — open it anytime with: make tui"; \
		else \
			$(OPEN_OBS_WINDOW); \
		fi; \
	else \
		echo "WARNING: obsd did not answer :8010 — the console has nothing to attach to (events fall back to stderr)"; \
	fi; \
	lan_ip=$$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || true); \
	if [ -n "$$lan_ip" ]; then echo "React UI (HMR) → local http://localhost:5173  ·  Mika → http://$$lan_ip:5173  (admin: this host only; Ctrl-C stops the stack)"; else echo "React UI → http://localhost:5173  (admin: this host only; Ctrl-C stops the stack)"; fi; \
	cd $(WEB) && $(DEPLOY_ENV) npm run guide && npx vite --host 0.0.0.0 --port 5173

obs-window:  ## Open the OPERATOR TERMINAL in its own window (macOS Terminal.app) — what SERVE does for you
	@$(OPEN_OBS_WINDOW)

# LAN chat testing for a colleague (e.g. Mika). SECURITY: the Go gateway hosts a real PTY shell on its Admin
# routes (RCE by design), so it stays on LOOPBACK (127.0.0.1:8000) and is NEVER bound to the LAN. Only the Vite
# PREVIEW build binds outward (0.0.0.0:5173); it proxies /api to the loopback gateway and hard-denies
# /api/v1/admin/* at the edge (see apps/web/vite.config.ts). Net: chat is LAN-reachable, admin/shell is not.
# For local admin work use `make SERVE` (dev, loopback) on the gateway host itself.
SERVE-LAN:  ## LAN chat test — gateway stays LOOPBACK; only the Vite preview build binds outward (admin denied)
	@set -e; \
	for port in 8000 5173; do \
		pids=$$(lsof -tiTCP:$$port -sTCP:LISTEN 2>/dev/null || true); \
		[ -z "$$pids" ] || { echo "stopping :$$port (pids: $$pids)"; kill $$pids 2>/dev/null || true; }; \
	done; \
	sleep 1; \
	echo "starting Go gateway on 127.0.0.1:8000 (LOOPBACK — the admin PTY shell is never on the LAN)…"; \
	$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/server & \
	gateway_pid=$$!; \
	trap 'kill $$gateway_pid 2>/dev/null || true' INT TERM EXIT; \
	for i in $$(seq 1 60); do curl -fsS http://127.0.0.1:8000/healthz >/dev/null 2>&1 && break; sleep 1; done; \
	curl -fsS http://127.0.0.1:8000/healthz >/dev/null 2>&1 && echo "gateway up ✓" || echo "WARNING: gateway did not answer /healthz — the UI will load but /api calls will fail"; \
	echo "building the React UI (production build for LAN testers)…"; \
	cd $(WEB) && $(DEPLOY_ENV) npm run build; \
	lan_ip=$$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || true); \
	echo "──────────────────────────────────────────────────────────────"; \
	if [ -n "$$lan_ip" ]; then echo "  Mika opens →  http://$$lan_ip:5173   (same Wi-Fi / LAN)"; else echo "  Mika opens →  http://<this-host-LAN-IP>:5173"; fi; \
	echo "  Admin is disabled over the network. Ctrl-C stops the UI + gateway."; \
	echo "──────────────────────────────────────────────────────────────"; \
	$(DEPLOY_ENV) npm run guide && npx vite preview --host 0.0.0.0 --port 5173

go-test:  ## Run Go gateway tests (race detector on, per the dunk test)
	GOCACHE=$(GOCACHE) go test -race ./...

deployment-check:  ## Prove the LOCAL deployment's prompts are byte-identical to its own frozen goldens (needs the overlay)
	@test -n "$(DEPLOYMENT_LOCAL)" || { echo "no local deployment overlay (pkg/deployment/data/vocabulary.local.json)"; exit 1; }
	GOCACHE=$(GOCACHE) go test -tags deployment_local -count=1 \
		-run 'Golden|TestPromptIsByteIdentical|TestCommitment|ActiveDomain|Corroborated|TestFigureReticleLabels' ./pkg/... ./services/...
	PATRONUS_DEPLOYMENT=local $(PY) -m pytest $(INGEST)/tests/test_prompt_golden.py -q
	cd $(WEB) && PATRONUS_DEPLOYMENT=local npm test

go-vet:  ## Run Go vet across gateway packages
	GOCACHE=$(GOCACHE) go vet ./...

# Spike harnesses carry `//go:build spike` so they stay OUT of the default build — they are evidence
# for closed experiments, not product. This target keeps them from rotting unnoticed.
spike-build:  ## Compile every spike harness (build-tagged out of the default build)
	GOCACHE=$(GOCACHE) go build -tags spike ./... && GOCACHE=$(GOCACHE) go vet -tags spike ./Docs/...

dev:  ## Serve the Go gateway + React Chat UI together
	@set -e; \
	gateway_pid=; \
	if curl -fsS http://127.0.0.1:8000/healthz >/dev/null 2>&1; then \
		echo "gateway already running at http://127.0.0.1:8000"; \
	else \
		$(GATEWAY_ENV) GOCACHE=$(GOCACHE) go run ./cmd/server & \
		gateway_pid=$$!; \
	fi; \
	trap 'test -z "$$gateway_pid" || kill $$gateway_pid 2>/dev/null || true' INT TERM EXIT; \
	cd $(WEB) && $(DEPLOY_ENV) npm run dev

web: dev  ## Alias for `dev`

vocabulary:  ## Regenerate apps/web/src/deploymentVocabulary.ts from pkg/deployment + pkg/taxonomy
	cd $(WEB) && $(DEPLOY_ENV) npm run vocabulary

guide: ## Rebuild UserGuide/index.html from apps/web/src/userGuideContent.ts (regenerates the vocabulary first)
	cd $(WEB) && $(DEPLOY_ENV) npm run guide

web-only:  ## Serve only the React Chat UI; requires gateway already running on :8000
	cd $(WEB) && $(DEPLOY_ENV) npm run dev

web-test:  ## Run React unit tests
	cd $(WEB) && $(DEPLOY_ENV) npm test

# Order-dependence amplifier. The suite shares a jsdom and a module-scoped localStorage within a file,
# so a test that leaks state fails only in certain orders — at ~1 run in 15 in the fixed order, which
# reads as "flaky" and trains people to re-run. Shuffling raises that to ~1 in 5 and makes it findable.
web-test-shuffle:  ## Run React unit tests in RANDOM order, to surface order-dependent tests
	cd $(WEB) && $(DEPLOY_ENV) npx vitest run --sequence.shuffle

web-build:  ## Build the React Chat UI
	cd $(WEB) && $(DEPLOY_ENV) npm run build

# ---- Local pipeline (DEFAULT): native venv -> host Ollama, no Docker, no rebuilds --------
# Needs `make setup` (installs LanceDB) and the host Ollama app running (bge-m3 + ornith).

ingest:  ## Ingest case threads.  make ingest ARGS='prototype/salesforce_explorer/artifacts/case_thread_*.json'
	$(LOCAL_ENV) $(PY) -m patronus_ingest ingest $(or $(ARGS),'prototype/salesforce_explorer/artifacts/case_thread_*.json')

ingest-docs:  ## Ingest cleaned docs (default glob: services/mika_cleaner/artifacts/*.md).  [ARGS=…] [--no-context]
	$(LOCAL_ENV) $(PY) -m patronus_ingest ingest-docs $(or $(ARGS),'services/mika_cleaner/artifacts/*.md')

snapshot-refresh:  ## ATOMIC re-ingest -> export -> table container.  Use THIS, never the steps alone.
	@# WHY THIS TARGET EXISTS — each step alone destroys data the other owns:
	@#   `export-snapshot` builds a FRESH SQLite file, so it ships an EMPTY doc_tables container (243 tables lost).
	@#   `go run ./cmd/ingest` only ingests Markdown, so it drops every salesforce.case chunk (315 lost).
	@# Running all three in order is the only safe sequence; the guard below proves it held.
	@echo "==> 1/4 ingest cleaned docs into LanceDB (incremental; unchanged docs skip)"
	$(LOCAL_ENV) $(PY) -m patronus_ingest ingest-docs $(or $(ARGS),'services/mika_cleaner/artifacts/*.md')
	@echo "==> 2/4 export the SQLite snapshot the gateway reads"
	$(LOCAL_ENV) $(PY) -m patronus_ingest export-snapshot --db $(LANCE_DB) --out $(SNAPSHOT) --embed-model $(EMBED_MODEL)
	@echo "==> 3/5 repopulate the structured-table container (the export left it empty)"
	$(DEPLOY_ENV) go run ./cmd/tables --db $(SNAPSHOT) --sync $(or $(DIR),services/mika_cleaner/artifacts)
	@echo "==> 4/5 mirror the instrument/part taxonomy (derived; the source is pkg/taxonomy/data/*.json)"
	$(DEPLOY_ENV) go run ./cmd/tables --db $(SNAPSHOT) --sync-taxonomy
	@echo "==> 5/5 verify the corpus invariants"
	@$(MAKE) --no-print-directory snapshot-verify

snapshot-verify:  ## Assert the corpus invariants a bad refresh would break.  [SNAPSHOT=…|DB=…] [PROFILE=universal|docs-cases]
	@# Was 25 lines of inline Python that duplicated SOME of the loader's checks, omitted the rest, and
	@# crashed with a raw traceback on a corpus merely lacking an optional table. cmd/snapshotverify calls
	@# the same rag.VerifySnapshot the gateway loads with, so the gate and the gateway cannot disagree.
	@$(DEPLOY_ENV) go run ./cmd/snapshotverify --db $(or $(DB),$(SNAPSHOT)) --embed-model $(EMBED_MODEL) --profile $(PROFILE)

tables:  ## Rebuild the structured-table container from the cleaned sidecars.  [DIR=…] [DB=…]
	$(DEPLOY_ENV) go run ./cmd/tables --db $(or $(DB),$(SNAPSHOT)) --sync $(or $(DIR),services/mika_cleaner/artifacts)

taxonomy:  ## Refresh the derived instrument/part mirror in the snapshot.  [DB=…]
	$(DEPLOY_ENV) go run ./cmd/tables --db $(or $(DB),$(SNAPSHOT)) --sync-taxonomy

taxonomy-build:  ## Regenerate pkg/taxonomy/data from the spike-32 classification (offline codegen).
	$(PY) Docs/spikes/spike_32_schematic_curation/harness/build_taxonomy.py
	go test ./pkg/taxonomy/

tables-stats:  ## Summarise the table container by source and quality.  [DB=…]
	$(DEPLOY_ENV) go run ./cmd/tables --db $(or $(DB),$(SNAPSHOT)) --stats

table-lookup:  ## Look a value up in the table container.  make table-lookup Q="4060"  [DB=…]
	@test -n "$(Q)" || { echo 'usage: make table-lookup Q="4060"'; exit 2; }
	$(DEPLOY_ENV) go run ./cmd/tables --db $(or $(DB),$(SNAPSHOT)) --lookup "$(Q)"

# WHICH ENGINE ANSWERS.  There are two query-time RAG implementations and they are NOT at parity:
#
#   pkg/rag (Go, 20 modules)  -- what the GATEWAY serves. Reads the exported SQLite snapshot.
#   patronus_ingest (Python)  -- the ingest worker's own query CLI. Reads the canonical LanceDB.
#
# Fourteen of the Go modules have no Python counterpart (clarify, condense, decompose, deduced,
# entity, hierarchical, injection, lexical, primer, tables, adjacency, bm25, corpus, ollama). `ask`
# and `search` used to run the Python path, so debugging a user-visible answer meant debugging a
# different system than the one that produced it. They now run the Go engine — the product.
#
# The Python CLI is still reachable as ask-lance / search-lance, for questions about the CANONICAL
# corpus (LanceDB) rather than about a shipped answer. See services/ingest/src/patronus_ingest/rag.py.
ask:  ## Ask a grounded question through the GATEWAY's engine.  make ask Q="Why won't the instrument boot?" [ARGS=--deep]
	@test -n "$(Q)" || { echo 'usage: make ask Q="your question" [ARGS=--deep]'; exit 2; }
	$(GATEWAY_ENV) go run ./cmd/rag --db $(or $(DB),$(SNAPSHOT)) $(ARGS) "$(Q)"

search:  ## Show raw retrieval from the GATEWAY's engine.  make search Q="no display after CMOS"
	@test -n "$(Q)" || { echo 'usage: make search Q="your query"'; exit 2; }
	$(GATEWAY_ENV) go run ./cmd/rag --db $(or $(DB),$(SNAPSHOT)) --retrieve-only "$(Q)"

ask-lance:  ## Ask against the CANONICAL LanceDB via the ingest worker (NOT the gateway's engine)
	@test -n "$(Q)" || { echo 'usage: make ask-lance Q="your question" [ARGS=--deep]'; exit 2; }
	$(LOCAL_ENV) $(PY) -m patronus_ingest ask "$(Q)" $(ARGS)

search-lance:  ## Raw retrieval from the CANONICAL LanceDB (NOT the gateway's engine)
	@test -n "$(Q)" || { echo 'usage: make search-lance Q="your query"'; exit 2; }
	$(LOCAL_ENV) $(PY) -m patronus_ingest search "$(Q)"

serve:  ## Serve the chat test UI at http://localhost:8899 (Ctrl-C to stop)
	$(LOCAL_ENV) $(PY) -m patronus_ingest serve

chat: serve  ## Alias for `serve`

# ---- Docker pipeline (kept for the RC): pinned python:3.12-slim image ---------------------

build:  ## [RC] Build the ingest image
	$(COMPOSE) build

ingest-docker:  ## [RC] Ingest case threads via the container
	$(COMPOSE) run --rm ingest ingest $(or $(ARGS),/threads/case_thread_*.json)

ingest-docs-docker:  ## [RC] Ingest cleaned docs via the container (mounted at /docs)
	$(COMPOSE) run --rm ingest ingest-docs $(or $(ARGS),/docs/*.md)

ask-docker:  ## [RC] Ask via the container.  make ask-docker Q="..." [ARGS=--deep]
	@test -n "$(Q)" || { echo 'usage: make ask-docker Q="your question"'; exit 2; }
	$(COMPOSE) run --rm ingest ask "$(Q)" $(ARGS)

search-docker:  ## [RC] Raw retrieval via the container
	@test -n "$(Q)" || { echo 'usage: make search-docker Q="your query"'; exit 2; }
	$(COMPOSE) run --rm ingest search "$(Q)"

chat-docker:  ## [RC] Chat test UI via the container at http://localhost:8899
	$(COMPOSE) up chat

down:  ## [RC] Stop and remove the compose services
	$(COMPOSE) down

logs:  ## [RC] Follow the container chat logs
	$(COMPOSE) logs -f chat

# ---- Housekeeping -----------------------------------------------------------------------

clean:  ## Remove the venv, caches, and build artifacts (NEVER touches data/)
	rm -rf $(VENV) $(INGEST)/build $(INGEST)/src/*.egg-info
	find $(INGEST) -type d \( -name __pycache__ -o -name .pytest_cache \
		-o -name .mypy_cache -o -name .ruff_cache \) -prune -exec rm -rf {} +

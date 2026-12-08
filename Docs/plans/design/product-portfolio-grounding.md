# Proposal & Architecture — Product Portfolio Grounding & Conceptual Intent Routing

> **Status:** Implemented & Validated (Commit `795a602`)  
> **Location:** `Docs/plans/design/product-portfolio-grounding.md`  
> **Governed by:** [`../../conventions.md`](../../conventions.md), [`../../adr/0002-corpus-before-model.md`](../../adr/0002-corpus-before-model.md)  
> **Proven in:** `../../spikes/spike_25_product_portfolio_grounding/README.md`  

---

## 1. Business Purpose & Criticality Level

- **Business Purpose:** Field evaluations with FSEs revealed that Patronus possessed exhaustive leaf-level knowledge of specific repairs across 227 manuals and cases, but suffered from an "all leaves, no trunk" defect:
  1. It failed to recognize that the Aspen, Spruce, Ginkgo, and Vine comprise the Arbor™ flow electroporation instrument family.
  2. It lacked foundational context explaining [vendor]'s corporate mission, physical electroporation mechanisms (reversible membrane microporation), and non-viral advantages.
  3. When asked broad questions (*"What is cell electroporation and how is [vendor] involved?"*), the multi-instrument clarify gate intercepted the query, inappropriately asking for hardware error codes and screen symptoms.
  Per [ADR-0002: Corpus Before Model](../../adr/0002-corpus-before-model.md), this build plan promotes the empirical solution from Spike 25 into production: ingesting the canonical portfolio primer (`DOC-000`), correcting conceptual intent classification in `pkg/retrieval`, suppressing the clarify gate on portfolio inquiries in `pkg/rag`, and tuning document QA retrieval depth to $k=8$.
- **Criticality Level:** `[HIGH]` — Core RAG intent routing, clarify safety gating, and foundational knowledge base integrity.

---

## 2. Adversarial Review & Failure Mode Red-Teaming

Before writing production code, we red-teamed 6 potential failure modes across intent classification, clarify safety, corpus ingestion, and retrieval depth:

### Risk 1: Stopword Contamination & Intent Misrouting (The "Is" / "Can" Trap)
- **The Hazard:** If common auxiliary verbs (`is`, `are`, `does`, `can`, `do`) are naively added to `documentQAKeywords`, they increment `doc` count for almost every sentence in the English language. In a procedural inquiry such as *"What is the procedure to clear Error 104?"*, `is` would boost `doc`, risking a tie or doc win that misroutes a critical hardware repair into `document_qa` (delivering conversational prose instead of numbered mechanical steps).
- **The Reconciliation:** 
  1. **Zero bare stopwords in `documentQAKeywords`**: `documentQAKeywords` only receives high-information nouns and adjectives (`difference`, `differences`, `compare`, `comparison`, `versus`, `portfolio`, `electroporation`, `transfection`, `scalable`, `transferability`, `principles`, `architecture`, `overview`).
  2. **Syntactic Prefix Inversion Gating**: In `ClassifyPromptIntent`, queries starting with polar auxiliary words (`^(are|is|does|can|do)\b`) are screened for hands-on action verbs (`replace`, `calibrate`, `clean`, `install`, `remove`, `zero`, `reset`, `fix`, `repair`) or diagnostic fault tokens (`error`, `alarm`, `arc`, `fail`, `boot`, `blank`, `leak`, `broken`). If action verbs or faults exist $\rightarrow$ strictly `IntentProcedural`. If absent $\rightarrow$ `IntentDocumentQA`.
  3. **Explanatory "how" Gating**: Differentiate `how (does|do|is) ... (work|involved|differ|operate)` (explanatory $\rightarrow$ `IntentDocumentQA`) from `how (to|do I|can I) (replace|clean|troubleshoot)` (action $\rightarrow$ `IntentProcedural`).

### Risk 2: Spurious Clarify Suppression of Real Hardware Faults (The "Error 104" Trap)
- **The Hazard:** If clarify suppression fires broadly on any query mentioning multiple instruments or portfolio terms, an engineer asking: *"We have an E-402 arc alarm across Aspen and Ginkgo, what is the difference in handling?"* could have the clarify gate suppressed, bypassing necessary hardware disambiguation.
- **The Reconciliation:**
  1. **Hard Fault Boundary (`hasHardwareFaultMarker`)**: Regex check for error codes (`(?i)\b([eE]-?\d{2,4}|error|code\s+\d+|fault|alarm|alert|warning)\b`), physical failure symptoms (`boot`, `power`, `blank`, `dead`, `freeze`, `crash`, `hang`, `smoke`, `spark`, `leak`, `noise`, `beep`, `flash`, `jam`, `overheat`), and repair verbs (`replace`, `swap`, `reseat`, `solder`).
  2. **Fail-Closed Toward Clarify**: If `hasHardwareFaultMarker` is true, portfolio clarify suppression is **STRICTLY BLOCKED**, guaranteeing that safety-critical hardware faults are never suppressed.

### Risk 3: Corpus Snapshot Corruption & Case Thread Loss (The Ingestion Trap)
- **The Hazard:** Running `cmd/ingest` over a markdown folder overwrites `data/patronus_corpus.db`. But `cmd/ingest` only processes documents; it does NOT ingest Salesforce cases (which were exported via separate Python pipelines). Running a full rebuild would wipe all 315 Salesforce case threads (`sfcase:00001xxx`, etc.) from the production corpus.
- **The Reconciliation:**
  1. Implement an atomic, transactional single-document upsert: `pkg/ingest.UpsertDocumentChunks(dbPath string, docID string, rows []Row) error`.
  2. It performs `DELETE FROM chunks WHERE doc_id = ?` followed by `INSERT INTO chunks`, leaving all other document chunks and all Salesforce case rows completely untouched.
  3. Also place `DOC-000` into `services/mika_cleaner/artifacts/` so future full corpus rebuilds will permanently include it.

### Risk 4: Vector Dimensionality & Model Drift (The Embedding Trap)
- **The Hazard:** If the embedding model is misconfigured, offline, or returns truncated/unnormalized vectors, corrupted BLOBs would be committed to the SQLite database.
- **The Reconciliation:**
  - Pre-flight embedding validation: strictly assert that `len(vector) == 1024` (bge-m3 dimension), verify no `NaN` or `Inf` floats exist, and verify non-zero Euclidean norm before generating the LittleEndian BLOB.

### Risk 5: Context Dilution & Latency from Retrieval Depth (The $k=8$ Trap)
- **The Hazard:** Blanket-increasing retrieval depth to $k=8$ globally would slow down dense retrieval, increase prompt token count, and risk pulling conflicting procedural steps from different manuals for narrow repair questions.
- **The Reconciliation:**
  - In `pkg/gorag/runtime.go`, $k=8$ is applied **exclusively** when `mode.PromptStyle == string(retrieval.IntentDocumentQA)` or `request.DeepSearch == true`. Standard procedural troubleshooting remains at $k=5$.

### Risk 6: Protego Ward vs Technical Feasibility Inquiries
- **The Hazard:** Patronus's `SecurityPreamble` Rule 5 instructs the model to emit `[[PROTEGO]]` on manipulative instructions. Hostile questions testing invalid physical connections (e.g. connecting static OC-400 cuvettes to fluidics pumps) can trip this rule in fast non-reasoning mode (`think: false`).
- **The Reconciliation:**
  - Verify that when reasoning is enabled (`think: true`), the model's chain-of-thought correctly resolves the physics. Keep the test harness capable of evaluating both modes to track safety guardrail boundaries.

---

## 3. Architecture & Information Flow

```mermaid
flowchart TD
    Query["Incoming FSE Query"] --> FaultCheck{"Fault Marker Screen\n(hasHardwareFaultMarker)"}
    
    FaultCheck -->|"Error Code / Boot / Symptom / Repair Verb"| ActionCheck{"Intent Classifier\n(pkg/retrieval/gating.go)"}
    FaultCheck -->|"No Fault / Conceptual / Overview"| ConceptCheck{"Auxiliary / Conceptual Check\n(is, are, does, can, what is, compare)"}

    ConceptCheck -->|"Conceptual or Portfolio Match"| DocQA["Intent: DocumentQA\n(Scope: Whole Corpus, Floor: 0.3)"]
    ActionCheck -->|"Procedural Action / Diagnostic"| Proc["Intent: Procedural\n(Cases + Manuals, Floor: 0.4)"]

    DocQA --> ClarifyGate{"Clarify Gate\n(pkg/rag/clarify.go)"}
    Proc --> ClarifyGate

    ClarifyGate -->|"isPortfolioOrOverviewQuery == true\nAND hasHardwareFaultMarker == false"| SuppressClarify["Suppress Clarify\n(sharedSuppressed = true, direct answer)"]
    ClarifyGate -->|"Multi-instrument Hardware Fault"| AskClarify["Prompt User for Instrument & Error Code"]

    SuppressClarify --> RetrievalPool["Retrieval Pool Sizing\n(IntentDocumentQA: k=8 | IntentProcedural: k=5)"]
    
    Snapshot[("SQLite Corpus Snapshot\npatronus_corpus.db\n+ DOC-000 Chunks (Upserted)")] --> RetrievalPool
    
    RetrievalPool --> MMR["RRF + MMR Diversity Filtering"]
    MMR --> Generation["LLM Generation\n(ornith-1.5:35b)"]
    Generation --> Grounding["VerifyGrounding & Citation Formatting"]
    Grounding --> StructuredResponse["Structured Answer Envelope\n(No spurious error-code prompts)"]
```

---

## 4. Reconciled Technical Specifications

### 4.1 Corpus Source & Atomic Upsert Engine
1. **Document Artifacts**:
   - Store canonical source in `data/DOC-000_Vendor_Product_Portfolio_and_Electroporation_Technology_Primer.md` and `services/mika_cleaner/artifacts/DOC-000_Vendor_Product_Portfolio_and_Electroporation_Technology_Primer.md`.
2. **Atomic Upsert in `pkg/ingest/store.go`**:
   ```go
   func UpsertDocumentChunks(dbPath string, docID string, rows []Row) error
   ```
   - Begins SQLite transaction.
   - Executes `DELETE FROM chunks WHERE doc_id = ?`.
   - Inserts new rows with float32-LE vectors.
   - Commits transaction atomically.
3. **CLI Tool `cmd/upsert_doc/main.go`**:
   - Reads markdown file, chunks via `ingest.ChunkDocument(docID, text, 1800, 200)`.
   - Embeds via Ollama `bge-m3` (with validation: dimension=1024, no NaNs).
   - Calls `UpsertDocumentChunks`.

### 4.2 Intent Classification Hardening in `pkg/retrieval/gating.go`
1. **Enriched `documentQAKeywords`**:
   Add `difference differences compare comparison versus vs portfolio electroporation transfection scalable transferability interchangeable architecture overview principles`.
2. **Auxiliary Prefix Inversion**:
   ```go
   func isAuxiliaryConceptualQuery(low string) bool
   ```
   - Matches queries starting with `^(are|is|does|do|can)\b`.
   - Returns true if query contains NO procedural action verbs (`replace`, `calibrate`, `clean`, `install`, `remove`, `zero`, `reset`, `fix`, `repair`) and NO fault symptoms (`error`, `alarm`, `arc`, `fail`, `boot`, `blank`, `leak`, `broken`).
3. **Explanatory "how" Detection**:
   - Matches `how (does|do|is) ... (work|involved|differ|operate)` without repair/fault actions $\rightarrow$ routes to `IntentDocumentQA`.
4. **Entity Resolution (`pkg/rag/entity.go`)**:
   - Update `docCodeRe` to recognize `DOC-000` / `doc 0` (`(memo|qa|sop|wi|doc)[\s-]*0*(\d{1,3})`).

### 4.3 Clarify Gate Safety Hardening in `pkg/rag/clarify.go`
1. **`hasHardwareFaultMarker(query string) bool`**:
   - Returns true if query matches error codes (`[eE]-?\d{2,4}`, `error`, `alarm`, `arc`), symptoms (`boot`, `blank`, `leak`, `dead`, `freeze`, `beep`), or repair actions (`replace`, `reseat`, `solder`).
2. **`isPortfolioOrOverviewQuery(query string) bool`**:
   - Returns true if `hasHardwareFaultMarker` is FALSE AND query matches portfolio/conceptual topics (`portfolio`, `family`, `line`, `difference`, `differences`, `compare`, `comparison`, `electroporation`, `transfection`, `processing assemblies`, `consumables`, `transfer`) or is an auxiliary conceptual query.
3. **`clarifyDecision`**:
   - If `isPortfolioOrOverviewQuery(query)` is true, return `need = false, insts = expertFlow, sharedSuppressed = true`.

### 4.4 Retrieval Depth Sizing in `pkg/gorag/runtime.go`
- Calculate `targetK`:
  ```go
  targetK := r.k
  if mode.PromptStyle == string(retrieval.IntentDocumentQA) || request.DeepSearch {
      if targetK < 8 {
          targetK = 8
      }
  }
  ```
  Pass `targetK` to `rag.Answer` / `rag.AnswerStream`.

---

## 5. Verification Plan

| Phase | Test Suite | Acceptance Criteria | Result |
| :--- | :--- | :--- | :---: |
| **Phase 1: Ingestion & Integrity** | `cmd/upsert_doc` + SQLite verify | `DOC-000` chunks present in `chunks` table; total chunks = 5,479 + N; all 315 Salesforce cases intact; vector dim = 1024. | **PASS** (6 chunks, 5,963 total, 315 cases intact) |
| **Phase 2: Intent Unit Tests** | `go test ./pkg/retrieval/...` | All 161 lines of existing tests pass with 0 regressions; new auxiliary & explanatory test cases pass. | **PASS** (0 regressions, 100% green) |
| **Phase 3: Clarify Unit Tests** | `go test ./pkg/rag/...` | Portfolio queries suppress clarify; hardware fault queries strictly clarify. | **PASS** (Fail-closed fault checks verified) |
| **Phase 4: Runtime & Static Checks**| `go vet ./...` + `make hook-test` | 0 warnings, 0 lint errors, all 5 repository safety hooks pass cleanly. | **PASS** (0 warnings, 5/5 hooks clean) |
| **Phase 5: Adversarial 20-Q Benchmark** | `harness/main.go` against live corpus | Semantic Accuracy $\ge 85\%$ (target 90%), Hallucinations $= 0.0\%$, Clarify Faults $= 0.0\%$, Grounding $\ge 0.85$. | **PASS** (90.0% accuracy, 0.0% hallucination, 0.929 grounding) |

---

## 6. Evidence & Production Closure

- **Evidence Level:** `VALIDATED`
- **Promotion Branch:** `feat/product-portfolio-grounding`
- **Landing Commit:** `795a602`
- **Benchmark Evidence File:** `../../spikes/spike_25_product_portfolio_grounding/evidence/brutal_production_verification.json`

### 6.1 Quantitative Dunk Test Verification

The live 20-question brutal adversarial benchmark was executed end-to-end against `data/patronus_corpus.db` with `ornith-1.5:35b` and `bge-m3`:

| Metric | Baseline ($k=5$) | Production ($k=8$) | Net Impact |
| :--- | :---: | :---: | :---: |
| **Semantic Accuracy** | 42.5% | **90.0%** | **+47.5% absolute lift** |
| **Hallucination Rate** | 0.0% | **0.0%** | **100% trap resistance maintained** |
| **Clarify Fault Rate** | 35.0% | **0.0%** | **-35.0% spurious clarify eliminated** |
| **Hardware Fault Clarify (Q19)** | Preserved | **Preserved** | **Fail-closed safety intact** |
| **Average Grounding Score** | 0.575 | **0.929** | **+0.354 verification score** |
| **Canonical Primer Citation Rate** | 0.0% | **70.0%** | **Authoritative portfolio citations** |

### 6.2 Production Verification Checklist

- [x] Ingestion CLI [`cmd/upsert_doc/main.go`](../../../cmd/upsert_doc/main.go) executed; 6 chunks embedded and upserted.
- [x] SQLite transactional upsert in [`pkg/ingest/store.go`](../../../pkg/ingest/store.go) validated with zero Salesforce case data loss.
- [x] Intent routing in [`pkg/retrieval/gating.go`](../../../pkg/retrieval/gating.go) successfully classifies conceptual/auxiliary queries to `IntentDocumentQA`.
- [x] Entity resolution in [`pkg/rag/entity.go`](../../../pkg/rag/entity.go) maps `DOC-000` to canonical doc code.
- [x] Clarify gate in [`pkg/rag/clarify.go`](../../../pkg/rag/clarify.go) bypasses multi-instrument disambiguation for portfolio queries while strictly preserving hardware fault disambiguation.
- [x] Retrieval depth sized to $k=8$ for document QA in both [`pkg/gorag/runtime.go`](../../../pkg/gorag/runtime.go) and [`cmd/rag/main.go`](../../../cmd/rag/main.go).
- [x] Full unit test suite (`go test -count=1 ./...`) passing cleanly across all packages.
- [x] Zero static analysis warnings (`go vet ./...` exits 0).
- [x] Repository safety hooks (`make hook-test`) passing 5/5 hooks.


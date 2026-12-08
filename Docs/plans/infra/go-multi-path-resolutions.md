# Go Multi-Path Resolutions Production Integration Plan

**Status**: PROPOSED — awaiting Project Lead approval for production `pkg/` wiring  
**Upstream Spike**: `spike_12_multi_path_resolutions`  
**Target Package**: `patronus/pkg/retrieval` & `patronus/pkg/server`  

---

## 1. Overview & Context

Spike 12 empirically proved that a Go implementation of **Multi-Path Resolutions, Intent-Gated Dual Retrieval, and Friction-Based Ranking** achieves:
- **24.74 ms average hybrid retrieval latency** (**3.88× faster** than Python).
- **551 ms pre-embedding time** (**2.34× faster** via Goroutine concurrency).
- **100% exact decision parity** with Python across intent gating, solution path clustering, and Path of Least Resistance friction ranking.
- **Zero data races** under `go test -race`.

This plan details integrating the Spike 12 Go engine directly into Patronus's production Go Gateway (`pkg/`).

---

## 2. Proposed Production Component Architecture

```mermaid
flowchart TD
    Client[SSE Chat Client] --> Gateway[pkg/server - Go Gateway Handler]
    Gateway --> IntentGate[pkg/retrieval - ClassifyQueryIntent]
    
    IntentGate -->|procedural| DualSearch[pkg/retrieval - Concurrent BM25 + bge-m3 RRF]
    IntentGate -->|spec_lookup| DocSearch[pkg/retrieval - Document Store Search]
    
    DualSearch --> Clusterer[pkg/retrieval - Action Surface Clusterer]
    DocSearch --> Clusterer
    
    Clusterer --> FrictionEngine[pkg/retrieval - Path of Least Resistance Engine]
    FrictionEngine --> PromptEnvelope[pkg/retrieval - BuildMultiPathPrompt]
    PromptEnvelope --> OllamaStream[pkg/llm - Ollama SSE Worker Stream]
```

---

## 3. Production Package Breakdown

### `pkg/retrieval/`

#### 1. `pkg/retrieval/types.go`
- Standardized Go types for `Item`, `Query`, `PathOption`, `SurfaceWeights`, and `ScoredItem`.

#### 2. `pkg/retrieval/gating.go`
- `ClassifyQueryIntent(query string) string`: Classifies query as `procedural` vs `spec_lookup`.

#### 3. `pkg/retrieval/friction.go`
- `CalculateFrictionScore(item Item) float64`: Deterministic friction calculation function \( F(P) = \text{SurfacePenalty} + 0.5 \cdot \text{Steps} + 0.5 \cdot \text{ActionComplexity} + \text{Invasiveness} \).

#### 4. `pkg/retrieval/clustering.go`
- `ClusterAndRank(items []ScoredItem, minRelevanceRatio float64) []PathOption`: Action-surface facet clustering (`instrument_ui`, `windows_os`, `cli`, `hardware_physical`) + threshold filtering.

#### 5. `pkg/retrieval/multipath.go`
- `BuildMultiPathPrompt(query string, primary *PathOption, alternatives []PathOption) string`: Constructs prompt envelope for Ollama synthesis.

---

## 4. Verification & Testing Plan

1. **Unit & Concurrency Testing**:
   - `go test -v -race ./pkg/retrieval/...`
   - Test full concurrency under 100 parallel worker goroutines.
2. **Go Gateway Integration Test**:
   - Verify SSE chat streaming handler returns structured multi-option prompt envelopes to the frontend UI shell.

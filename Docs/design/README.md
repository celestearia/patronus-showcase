# Design

Design docs, split by concern. Architecture/system-shape decisions that are **keystone**
belong in [`../adr/`](../adr/README.md); everything else about *how it should work or
look* lives here.

## `architecture/` — system & component design

| Document | Covers |
| :-- | :-- |
| [two-surface-frontend.md](architecture/two-surface-frontend.md) | Chat UI + Admin UI split (security boundary) |
| [proactive-enrichment.md](architecture/proactive-enrichment.md) | Enrichment engine: deterministic, pluggable, adaptive |
| [figure-grounded-answers.md](architecture/figure-grounded-answers.md) | Figures placed inline at the step they illustrate (VLM describe → figure units → model `[Figure N]` placement → asset serving); + PDF text-fidelity pass & learnings |
| [go-vs-python-rag-case-study.md](architecture/go-vs-python-rag-case-study.md) | Benchmarking the Go vs Python RAG engines (retrieval parity, ingest speed, LanceDB vs cosine+SQLite) and why we rebuilt the query path in Go; decision in [ADR-0016](../adr/0016-go-query-rag-cosine-sqlite.md) |

## Component Contracts

| Component | Covers |
| :-- | :-- |
| [chat/contracts](chat/contracts/README.md) | User-facing Chat surface contract: runtime inputs, SSE handling, rendering safety, responsive panels, interaction states |
| [go-gateway/contracts](go-gateway/contracts/README.md) | Browser-facing gateway contract: route boundary, CORS, request ids, Chat SSE, sanitized errors, audit requirements |

## `ux/` — interaction & experience

| Document | Covers |
| :-- | :-- |
| [enrichment-ui-interaction.md](ux/enrichment-ui-interaction.md) | Butler UI: entity-driven spatial disclosure |
| [admin-plane-information-architecture.md](ux/admin-plane-information-architecture.md) | Operator plane IA (IMPLEMENTED): 10 sections across 2 groups → 4 flat sections, Content drawn as the ingestion pipeline, three measured duplications removed |

## `ui/` — visual & component design

| Document | Covers |
| :-- | :-- |
| [theming.md](ui/theming.md) | Design-system Layer 1: theme modes, token architecture, surface strategy, elevation |
| [palette.md](ui/palette.md) | Design-system Layer 2: anchor-grounded color, semantic tokens, two-surface accents, verified contrast |
| [typography.md](ui/typography.md) | Design-system Layer 3: IBM Plex superfamily, type scale, tabular numerals, density |
| [motion.md](ui/motion.md) | Design-system Layer 4: expo-out motion language, three-beat spatial disclosure, staggered offers, reduced motion |
| [layout.md](ui/layout.md) | Design-system Layer 5: spacing scale, radii, elevation, glass frame material, z-index, density, responsive grid |
| [components.md](ui/components.md) | Design-system Layer 6: primitives, answer card, composer, conversation history, disclosure panel, Admin operator surface |
| [shell-prototype.html](ui/shell-prototype.html) | Full app-shell assembly (interactive reference): glass frame, history/chat/disclosure push-layout, composer, pinned popout |
| [detector-notices.md](ui/detector-notices.md) | Design detector triage: which warnings to fix vs. justify (known false positives, sanctioned exceptions, self-audit list) |

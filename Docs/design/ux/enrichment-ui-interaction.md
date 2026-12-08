# Design Proposal — Butler UI: Entity-Driven Spatial Disclosure

**Status**: PROPOSAL — for review
**Date**: 2026-07-24
**Relates to**: [Two-Surface Frontend](../architecture/two-surface-frontend.md) (Chat UI), [Proactive Enrichment](../architecture/proactive-enrichment.md) (enrichment engine), [ADR-0008](../../adr/0008-dual-lifecycle-sessions.md) (adaptive)

---

## 1. The shift: from "text below the line" to spatial disclosure

A block of enrichment pasted under the answer reads like a chatbot. A butler doesn't
pile files on your desk — it hands you exactly the one you point at. So the enrichment
is **not** a text dump. Instead:

- The answer is clean prose, but the **entities in it are live** — instrument serials
  (`SN613`), case numbers (`00003398`), account names.
- **Clicking an entity slides the chat aside and opens a context panel** for that entity.
- The **same motion happens every time**, for every entity type. That repetition is the
  muscle memory: you learn once that "click a thing → its world opens to the right".

The answer stays complete on its own; the depth is on demand, spatially separated.

## 2. Interaction principles

- **Entities are the interface.** Anything the assistant names that has more behind it is
  clickable. Nothing else competes for attention.
- **One consistent motion.** Click → chat docks left, panel opens right. Always. Close →
  chat returns to center. No new pattern to learn per entity type.
- **Progressive disclosure.** Panels contain entities too — click a case inside the
  instrument panel and it drills in, with a breadcrumb back. Depth without a dump.
- **Glanceable severity, quiet by default.** A high-severity fact (warranty expired) shows
  as a small badge on the entity (`SN613 ⚠`) — noticeable, not shouted. Detail is in the
  panel. The ≤3 / ranked / relevance-gate discipline from [Proactive Enrichment](../architecture/proactive-enrichment.md)
  still governs what a panel shows.
- **Restraint preserved.** If an entity has nothing worth showing, it isn't clickable.

## 3. Wireframes

**State A — the answer (chat centered).** Entities are live; `SN613` carries a warranty badge.

```text
Patronus

  You      the customer's Aspen won't boot

  Patronus
      Power's alive (blue light + fans), no display after the
      CMOS swap -> SBC board.
        1. External monitor via HDMI ...
        2. SBC SSD LED on boot ...
      Then BIOS.
      Case [00003398]   Instrument [SN613 (!)]

  [ type a message ... ]
```

**State B — clicked `[SN613]`.** The chat docks left and the instrument panel opens right.

| Chat column (left) | Instrument panel (right) — `[SN613]` Arbor Aspen |
| :-- | :-- |
| You: …won't boot | **(!) Warranty EXPIRED** — parts & labour billable |
| Patronus: …→ SBC board. | SW — Arbor 3.1.5 |
| Case `[00003398]` | Account — Sinobay biotech |
| Instrument `[SN613 (!)]` | **Open cases (2)**: `[CS-3401]` boot fault · `[CS-3405]` luer leak |
| `[ type … ]` | *(dismissable — the panel closes back to State A)* |

**State C — clicked `[00003398]` (a case).** Related cases and suggested resolutions.

| Chat column (left) | Case panel (right) — `[00003398]`, Aspen SN613 · boot |
| :-- | :-- |
| *(unchanged; the conversation stays put)* | **Related cases**: `[CS-3390]` boot (Mar) · `[SN587 demo]` same board |
| | **Suggested resolution** — from CS-3390: replaced SBC board, resolved |

> Wireframes are rendered as tables rather than ASCII box art: `mermaid_guard.py` rejects box-drawing
> glyphs (conventions §"Mermaid Block Mandate"), and a two-column layout is exactly what a two-column
> table says. Mermaid is not used here because these are layouts, not flows.

## 4. Entity → panel catalog

Same motion, different content — each defined once, reused everywhere:

| Entity | Panel shows |
| :-- | :-- |
| **Instrument** (`SN613`) | warranty (⚠ if expired), type/SW, account, its open cases |
| **Case** (`00003398`) | related cases + **suggested resolutions** (mini-retrieval over resolved similar cases) |
| **Account** | open cases, recent activity, instruments on site |

Entities inside a panel are themselves clickable → drill deeper, breadcrumb to go back.

## 5. How it maps to the enrichment engine

This is the **rich-surface renderer** of the same engine from
[Proactive Enrichment](../architecture/proactive-enrichment.md) — no separate system:

- The answer is returned **annotated with typed entities** `{type, ref, badge?}`.
- Clicking an entity calls the enrichment engine for *that* entity; its
  `EnrichmentProvider`s return ranked, capped `EnrichmentItem`s → rendered in the panel.
- **Per-surface rendering:** the interactive panel is the **rich** surface (Chat/Admin
  UI); the plain "▸ Worth knowing" text block is the **fallback** for text-only surfaces
  (CLI, plain API). Same data, two renderers.
- "Suggested resolutions" for a case = a small retrieval over similar *resolved* cases —
  agentic, but deterministic and gated.

## 6. Why this is the butler

The whole point is the **repeatable, learnable motion**: point at a thing, its world
opens beside you; point at something in there, it opens too; step back with a breadcrumb.
The FSE never hunts, never gets dumped on, and never learns a new gesture. The assistant
feels like it's handing you the right file the instant you reach for it.

## 7. Responsive panel model

- **Full-width wide screens** (≥1360px Windows laptop, wide Surface landscape): the panel
  is the 35% right aside described in Layer 5, and history may remain open if useful.
- **Constrained desktop/tablet** (768–1359px): side panes still reveal from under the
  chat, but they are mutually exclusive — opening one closes the other.
- **Phones**: the panel becomes a full-screen sheet with a visible title, close action,
  and breadcrumb/back affordance. One sheet at a time; no nested visible panels.
- **Drill-down**: replace-in-place with breadcrumb, not multiple docked panels. The butler
  holds one file open at a time.

## 8. For review / open questions

- **Where badges are allowed:** only high-severity (warranty/safety), never context, so a
  badge always means "this changes your next move".
- Build note: when we implement this in the React Chat UI, run it through the
  `impeccable` design pass; this doc is the interaction spec, not the visual design.

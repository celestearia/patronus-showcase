# Entity-driven spatial disclosure — build plan

**Status**: Phase 1 landed (2026-07-30); Phases 2–3 pending. **Date**: 2026-07-27.
**Relates to**: [Butler UI interaction spec](../../design/ux/enrichment-ui-interaction.md) (the motion + entity→panel catalog this implements) ·
[Proactive Enrichment](../../design/architecture/proactive-enrichment.md) (the engine) ·
[content-security](../../security/content-security.md) (§2 entity-links-from-retrieval-metadata) ·
[trust-boundary](../../security/trust-boundary.md) · [inter-service-contract](../../security/inter-service-contract.md) ·
[gateway-hardening-backlog](../infra/gateway-hardening-backlog.md) (fail-closed/body-cap/worker-auth patterns to reuse)

The interaction is already specified (click an entity → chat docks left, panel opens right, same
motion every time). The **data contract** is what's missing, and it's what blocks the build: today
the answer envelope carries no entities and there is no disclosure data source, so the React client
renders answers as plain prose. This plan defines the two contracts and the phased build.

## 1. Why this isn't a client-only change

The React renderer already does the hard part — `renderEntities()` wraps any matched entity as a
clickable chip and `openDisclosure()` opens the panel. Two things are missing, both requiring the
worker/gateway:

1. **Entities in the answer.** The worker returns `{answer, refused, citations}`. It must also return
   the **typed entities present in the retrieved context** so the client knows what to make live.
   Per [content-security §2](../../security/content-security.md), entities come from **retrieval
   metadata, never model markup** — the model naming "Case 00003398" doesn't make it a link; the
   fact that case 00003398 was *retrieved* does.
2. **Disclosure data.** The panel's facts (instrument warranty, case status, FAS, related cases) are
   hardcoded demo data in `apps/web/src/data.ts`. For a real retrieved entity they must come from
   Salesforce fields + a mini-retrieval. **We do not fabricate these** — that would break grounding.

## 2. Contract A — annotated answer envelope

The worker answer (and the gateway→browser `answer` SSE event) gains an `entities` array:

```jsonc
{
  "type": "patronus_answer",
  "confidence": "high",
  "blocks": [ /* … */ ],
  "citations": [ { "id": "00003398", "label": "Case 00003398", "sourceType": "salesforce" } ],
  "entities": [
    { "type": "case",       "ref": "00003398", "label": "Case 00003398", "badge": null },
    { "type": "instrument", "ref": "SN613",    "label": "SN613",         "badge": "warranty_expired" },
    { "type": "part",       "ref": "SBC-ASPEN-3","label": "SBC board",     "badge": null }
  ]
}
```

- **Source of truth = retrieval metadata.** The worker builds `entities` from the fields on the
  retrieved chunks (`case_number`, and — once ingested — instrument serial / asset / part refs),
  not by parsing the model's prose. `label` is the surface string to match in the prose; `ref` is the
  stable id the disclosure endpoint takes.
- **Allowlist gate (security).** The client only makes an entity live if its `label` appears in the
  answer text **and** it came from this array. A model that invents "Case 99999999" produces no chip
  because 99999999 isn't in retrieval metadata. This is the injection defense.
- **`badge`** is an optional high-severity flag only (`warranty_expired`, `safety`), per the interaction
  spec's "glanceable severity, quiet by default". Never used for context.
- **Back-compat.** `entities` absent/empty ⇒ current behavior (plain prose). Client change is additive.

Client wiring: populate `ChatMessage.entities` from `answer.entities` (map `type→kind`), which the
existing `renderEntities()` already consumes. No renderer rewrite.

## 3. Contract B — disclosure endpoint

New gateway route, proxied to the worker, called on entity click:

```
POST /api/entity   (browser → gateway → worker /api/entity)
  → { "type": "case" | "instrument" | "part" | "account", "ref": "<id>" }
  ← DisclosureData  (the shape apps/web/src/types.ts already defines)
      { id, kind, title, facts: [{label,value}], sections: [{title, rows:[{id,title,meta,chip?}]}] }
```

Reuses the hardening patterns already on `/api/chat`: `http.MaxBytesReader` + `DisallowUnknownFields`,
typed `{type, ref}` validated against allowlists, worker-auth header, **fail-closed** (a worker/SF
error returns a sanitized envelope, never a fabricated panel), and the output scrub (PII rules:
staff/FAS names full, customer contacts abbreviated to first name + last initial, emails removed,
phones OK).

Per-type data sources (worker side):

| Type | Facts from | Sections from |
| :-- | :-- | :-- |
| **case** | SF `Case` (Subject, Status, Opened, Owner/FAS, linked Asset) | related cases = mini-retrieval over similar **resolved** cases (deterministic, capped ≤3) |
| **instrument** | SF `Asset` (install date, warranty, SW, Account) | that asset's open cases |
| **account** | SF `Account` | open cases · instruments on site |
| **part** | SF `Product2` / parts sheet | where-used |

Ranking/caps follow [Proactive Enrichment](../../design/architecture/proactive-enrichment.md) (≤3,
ranked, relevance-gated). Drill-down (a case inside an instrument panel) is another `/api/entity`
call with a client-side breadcrumb — no new contract.

## 4. Dependency: the corpus only has case threads today

LanceDB currently holds `case_thread` chunks. So:

- **Cases are reachable now** — `case_number` is already on every chunk, and "related resolved cases"
  is a retrieval we can already run. **Phase 1 ships on existing data.**
- **Instrument / part / account facts need more SF objects ingested** (`Asset`, `Account`,
  `Product2`) — the scraper already verified these are reachable (READ-WRITE, all 12 FSE objects; see
  the salesforce_explorer report). That ingestion is the gate for Phase 2, and rides the connector
  work, not this plan.

## 5. Phasing

1. **Phase 1 — cases (existing data). ✅ Landed 2026-07-30.** Worker emits `case` entities from
   retrieval + a fail-closed `/api/entity` (case facts parsed from the ingested header + related
   cases via retrieval, never fabricated); gateway carries `entities[]` on the answer and proxies a
   hardened `/api/entity` (body cap, digits-only ref allowlist, 404/503 fail-closed); client links
   case numbers in the prose and opens the panel with fetched facts (loading/error states, seed
   fallback). Note: related cases are content-similar, not `Status = resolved` (see §7 — status isn't
   in the corpus yet).
2. **Phase 2 — instruments + parts.** After `Asset`/`Product2` ingestion: add those entity types +
   badges (warranty). Same contracts, more `type` values.
3. **Phase 3 — drill-down + breadcrumb + phone full-screen sheet** per interaction spec §7.

## 6. Security & governance checklist (must hold before ship)

- Entities are **retrieval-derived, allowlisted**; model-named refs not in metadata never become links.
- `/api/entity` mirrors `/api/chat`: body cap, `DisallowUnknownFields`, typed allowlist, worker-auth,
  fail-closed, output scrub. No raw SF error or token reaches the browser.
- PII: staff/FAS full; customer contacts abbreviated; emails stripped; phones OK — enforced in the
  worker scrub, same as answers.
- No new egress; disclosure data is local (SF pulls happen through the existing connector path only).
- Run the built UI through the `impeccable` pass (interaction spec §8 build note).

## 7. Open questions (for review)

- **Related-resolved-cases retrieval**: reuse the answer's retrieval, or a fresh query scoped to
  `Status = resolved`? (Affects worker cost + relevance.)
- **Badge severity source**: warranty is on `Asset` (Phase 2) — do we surface any case-level badge in
  Phase 1, or ship Phase 1 badge-free?
- **Caching**: cache `/api/entity` responses per `{type,ref}` for the session, or always live? (SF
  quota is a non-constraint at 830k/day, so live is viable.)

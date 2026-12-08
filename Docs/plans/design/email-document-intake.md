# Email (Outlook) & document (PDF) intake — plan

**Status**: on hold (forward plan; finish SF training first).
**Relates to**: ingest service (`services/ingest`) · [ADR-0002 corpus-before-model](../../adr/0002-corpus-before-model.md) ·
[ADR-0013 two-surface](../../design/architecture/two-surface-frontend.md) ·
[ADR-0015 capability contract](../../adr/0015-llm-capability-contract.md) ·
[threat-model](../../security/threat-model.md) · [trust-boundary](../../security/trust-boundary.md)

Extend the corpus beyond Salesforce with the two sources the FSE actually lives in: **Outlook
email** and **PDF documents** (service manuals, instrument docs, reports, case attachments). More
grounded corpus → better answers ([ADR-0002](../../adr/0002-corpus-before-model.md)); these are the
"other data sources" long planned.

## 1. The pipeline is already built for this

`NormalizedDoc` (models.py) is *"the seam between connectors and everything downstream, regardless
of connector"* — `{ id, source, title, text, metadata, uri }`. So the architecture is:

```
connector (access + fetch)  →  normalizer (→ NormalizedDoc)  →  chunk → embed → store
        NEW per source                NEW per source              REUSED unchanged
```

Each new source is **just a connector + a normalizer**. `chunk.py` / `embed.py` / `store.py` don't
change. Source-specific fields (page, thread-id, doc-type) live in the `metadata` dict.

**One refactor this forces:** the store schema and `rag.py` cite a Salesforce-specific `case_number`
column. Generalize citation to a per-source form (`metadata`-driven) so an answer can cite
`(Case 00003398)`, `(Email — "Aspen RMA", 2026-03-04)`, or `(Arbor Aspen manual, p.42)`. This is small
and unblocks every future source.

## 2. Email (Outlook)

### Access — the same locked-machine question as Salesforce

| Path                                                                                 | Notes                                                                                                                          |
| :----------------------------------------------------------------------------------- | :----------------------------------------------------------------------------------------------------------------------------- |
| **Local export** (drag to folder as `.msg`/`.eml`, or a `.pst`/`.ost`) | Pragmatic v1; mirrors the Salesforce`artifacts/` → `/threads` pattern. No API, no consent.                                |
| **Microsoft Graph API** (OAuth)                                                | The "proper" live path; needs app registration + consent — same clandestine/approval constraint as live Salesforce. Deferred. |
| **IMAP**                                                                       | Only if Exchange permits it.                                                                                                   |

**Recommendation:** Phase-1 **file-based** (exported email in a watched folder); validate Graph
access-depth with a spike (mirror the Salesforce probe); live connector deferred to the Admin
surface behind the capability contract.

### Normalization

- Parse headers (subject, from, to, date, `conversation-id`), body, attachments.
- **Strip quoted replies + signatures** so a thread doesn't re-embed the same text N times.
- **Thread grouping** by `conversation-id` into one doc (like case threads).
- **Route attachments** — PDFs go straight into document intake (§3).
- **Entity extraction** — pull serials / case numbers / instrument models from the body to
  cross-link into the entity-disclosure UI.

### PII & security (email is the sharp edge)

- **PII is dense** (from/to, names, contact info) → extend `scrub.py`: addresses removed, customer
  contacts abbreviated, staff kept ([threat-model T5](../../security/threat-model.md)).
- **Email is adversary-writable → a prime prompt-injection vector.** It rides the existing untrusted-
  content defenses: source-tagged, spotlighted, data-not-instruction
  ([threat-model T1](../../security/threat-model.md#t1--indirect-prompt-injection-via-the-corpus-high)),
  and the capability contract bounds any action.

## 3. Documents (PDF)

### Extraction

- **Text PDFs** — PyMuPDF / pdfminer text extraction (fast, accurate).
- **Scanned PDFs** — OCR fallback (Tesseract); detect image-only pages and OCR them. Many field docs
  are scans, so this matters.
- Preserve **page numbers** (for citation) and **headings** (for chunking); strip repeating
  headers/footers/boilerplate.

### Chunking

Manuals are far longer than case docs, so extend the chunker to **section/heading-aware, page-tagged**
chunks — each self-contained and within bge-m3's context (reusing `chunk.py`'s "self-contained
chunk" principle, adding length + page metadata).

### Metadata & citation

- `doc-type` (manual / report / attachment), title, page numbers, instrument/model association.
- Citation form `(<title>, p.N)` — provenance the FSE can verify.

### Security

- Manuals are low-PII; **case attachments / reports may carry PII** → scan + scrub.
- **PDF parsing is untrusted input** (parser CVEs) → text-only extraction, resource limits, no
  execution of embedded content.

## 4. Cross-cutting

- **Deduplication** — emails quote each other; attachments duplicate case content; the same PDF may
  arrive twice. Dedup by content hash + near-dup detection.
- **Incremental / idempotent ingest** — stable IDs, upsert on re-ingest; handle thread growth and
  document revisions (a manual gets a new rev).
- **Cross-source citations** — `rag.py` cites by source so a single answer can pull from a case, an
  email, and a manual page at once (also the provenance the security model relies on).
- **Governance** — intake/connectors are **Admin-surface only** ([trust-boundary](../../security/trust-boundary.md));
  live fetch is deferred and, when built, is capability-gated + zone-gated
  ([ADR-0015](../../adr/0015-llm-capability-contract.md), [threat-model D3](../../security/threat-model.md#d3--network-zone-posture)).

## 5. Phasing

- **Phase 0 — Spikes.** (a) Outlook access-depth: Graph API vs. local export. (b) PDF extraction:
  text + OCR on real field docs. Mirror the Salesforce spike; validate before building connectors.
- **Phase 1 — File-based intake.** Exported email + PDFs in watched folders → `normalize_email.py`
  / `normalize_pdf.py` → corpus. No live API; proves the sources end-to-end.
- **Phase 2 — Live connectors.** Graph API (Outlook) behind the Admin surface + capability contract
  + zone-gating. Deferred, like live Salesforce.

## 6. What to build (concrete)

- **Connectors:** `connectors/email/` (export-file reader; later Graph), `connectors/pdf/` (file reader).
- **Normalizers:** `normalize_email.py`, `normalize_pdf.py` → `NormalizedDoc`.
- **Pipeline:** section/page-aware chunker for long docs; generalized citation in `store.py` + `rag.py`
  (retire the hardcoded `case_number` column in favour of `metadata`/`source`).
- **Scrub:** email-header rules added to `scrub.py`.
- **Spikes:** `spike_email_access`, `spike_pdf_extraction`.
- **Deps:** PyMuPDF (or pdfminer.six), Tesseract + `pytesseract` (OCR), a mail parser
  (`mailparser` / stdlib `email`), and `msal` + Graph SDK for Phase 2.

## 7. Decisions needed (Project Lead)

1. **Outlook access path** — Graph API (needs app reg/consent) vs. local export first? (the
   clandestine/locked-machine constraint that shaped Salesforce applies again).
2. **OCR** — how many of the target PDFs are scans? Is Tesseract acceptable, or text-only for v1?
3. **Attachment routing** — auto-feed email PDF attachments into document intake?
4. **Citation refactor** — approve generalizing `case_number` → per-source citation now (it unblocks
   every source), or keep it Salesforce-shaped until Phase 1?

## Not in this plan

Live-connector detailed design (Phase 2). Service HTTP contract shapes → [`../plan.md`](../plan.md).

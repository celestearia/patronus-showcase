---
status: proposed
date: 2026-07-27
deciders: Project Lead
supersedes:
superseded-by:
---

# Admin Settings Design Plan

## Status

`proposed`. This plan defines the Admin Settings information architecture and UX contracts before
React implementation. It complements the accepted two-surface Admin boundary and does not authorize
implementation by itself.

## Context & Problem Statement

The Admin surface owns the controls that can change Patronus's corpus, storage, runtime, external
access, training posture, and deployment posture. These controls are powerful enough to poison the
corpus, expose customer data, break local inference, or enable future outbound capability.

Settings therefore cannot be a generic preferences page. It must be an operator control room:
scannable, dense, explicit about risk, and aligned with the Chat/Admin trust boundary.

## Governing Constraints

- Admin is operator-only and authenticated even locally.
- The Go gateway remains the authorization boundary; UI state never self-authorizes.
- Security floors are displayed as locked values, not exposed as editable preferences.
- Every mutating or outbound operation has a confirmation rule and audit trail.
- Live external reads are zone-gated and follow the operation registry's read-confirmation policy.
- The default posture is local, strict, and fail-closed.
- Settings uses the existing Admin density, cyan-steel accent, table patterns, chips, and job-state
  vocabulary from the UI design system.

## Design Goal

Build one Admin Settings area that lets an operator answer five questions quickly:

1. What is connected?
2. What data exists locally?
3. What capabilities are enabled?
4. What is currently unhealthy or risky?
5. What changed, who changed it, and can I roll it back?

## Proposed IA

Use a left settings rail with grouped sections and a persistent top posture bar. The first screen is
an overview, not the first editable category.

| Section | Purpose |
| :-- | :-- |
| **Overview** | System health, posture, recent jobs, blocked controls, and pending confirmations. |
| **Data Sources** | Salesforce, file imports, Outlook/email, PDF/docs, source sync jobs, source auth state. |
| **Data Storage** | LanceDB corpus, SQLite sessions, training examples, retention, backups, compaction. |
| **API & Access** | Gateway binding, Chat/Admin origins, TLS, CORS, API keys/tokens, CSRF status, rate limits. |
| **MCP Clients** | Application tool bridges for Outlook, Salesforce, and future apps; operation exposure and consent. |
| **LLM Training** | Dataset curation, eval gate, fine-tune runs, model artifacts, training backend readiness. |
| **Infrastructure** | Ollama, Python worker, Go gateway, ports/sockets, service health, logs, updates, server mode. |
| **Audit Log** | Cross-section event ledger with filters by actor, operation, target, risk, and result. |

## Page Frame

### Persistent Posture Bar

Top of every Settings page:

- current network zone: `strict`, `trusted`, or `unknown`;
- local binding mode: `localhost`, `LAN`, or `server`;
- zero-egress status;
- Admin session time remaining;
- outbound/live-source availability;
- last successful self-check timestamp.

The bar uses compact chips and locked-floor indicators. It must never be a dismissible banner.

### Overview

Overview is a dense status board with six bands:

- **Source state**: connected sources, disabled sources, last sync, failed jobs.
- **Storage state**: corpus size, index health, session DB health, training example count.
- **Capability state**: operation registry loaded, blocked operations, outbound disabled/enabled.
- **Runtime state**: Ollama, model availability, worker, gateway, ports/sockets.
- **Security state**: Admin auth, CSRF, CSP/zero-egress, token handling, posture floors.
- **Work queue**: running jobs, failed jobs, pending confirmations, recommended operator actions.

Overview actions are sparse: retry failed job, open logs, run self-check, and review pending
confirmation. Detailed edits live in the owning section.

## Section Contracts

### 1. Data Source Control

Controls every corpus source and future live source.

Required rows:

- Salesforce historical import;
- Salesforce live read connector;
- Outlook/email intake;
- PDF/document intake;
- local folders/manual uploads;
- future custom connector slot.

Each source row shows:

- source type, current mode (`off`, `file import`, `scheduled sync`, `live read`);
- auth state (`not configured`, `authenticated`, `expired`, `read-only`, `blocked by zone`);
- last successful sync, last failed sync, record count, PII scrub status;
- supported operations and risk class;
- action buttons: configure, test connection, run import/sync, view logs.

Design rules:

- Live connectors are disabled in strict/unknown zones unless the posture permits them.
- Salesforce and Outlook API connectors must show token handling as in-memory/session-scoped where
  applicable; secrets are never displayed after entry.
- Source enablement is a policy mutation and requires Admin confirmation.
- Import jobs use preflight summaries: source, estimated records, PII scan, write target, and
  rollback/undo availability.

### 2. Data Storage Control

Controls local data stores and retention without making storage internals mysterious.

Panels:

- **Corpus store**: LanceDB path, chunk count, embedding model/dim, BM25 status, index age.
- **Session store**: SQLite path, active sessions, archived sessions, training-signal capture state.
- **Training examples**: curated example count, PII status, export status.
- **Retention and cleanup**: retention policy, clear/export/archive actions.
- **Backups**: last backup, restore availability, backup target, verification status.

Design rules:

- Destructive actions prefer undo; if undo is impossible, require object-name confirmation.
- Storage controls distinguish "delete source data", "remove index", and "clear sessions"; these
  are never collapsed into a single clear button.
- Backup/restore actions show dry-run and verification state before execution.
- Any export path warns if it may move customer data outside the local privacy boundary.

### 3. API Control

Controls the APIs Patronus itself exposes and consumes locally.

Panels:

- **Gateway exposure**: host binding, port, separate Chat/Admin origins, TLS mode.
- **Admin API security**: auth status, session TTL, CSRF status, route default-deny state.
- **Worker channel**: unix socket or loopback plus secret/mTLS, worker reachability.
- **Ollama API**: endpoint, model availability, digest pinning status, timeout.
- **Rate and size limits**: request size, SSE timeout, job timeouts.

Design rules:

- `0.0.0.0`/LAN binding is visibly high-risk and requires trusted-zone posture plus confirmation.
- Chat routes and Admin routes are displayed separately; a route cannot be both Chat-allowed and
  privileged.
- API keys or shared secrets are write-only fields with rotate/test actions.
- The UI must show which controls are locked floors and which are posture-relaxable.

### 4. MCP Client Control

Controls application tool bridges where Patronus can call external application APIs such as
Outlook, Salesforce, and later document systems.

This section is separate from Data Sources because a source can feed the corpus without exposing a
tool, while an MCP/tool bridge can create live capability.

Panels:

- **Client registry**: Outlook, Salesforce, and future clients with installed/configured/auth state.
- **Operation exposure**: typed operations exposed by each client, risk class, allowed surface,
  required role, posture gate, confirmation rule.
- **Consent and scopes**: granted scopes, least-privilege warnings, expiry, revoke.
- **Tool-call audit**: recent reads, blocked calls, confirmed writes/sends.

Design rules:

- No free-form tool execution UI. Operators can enable or disable server-declared operations only.
- Each exposed operation maps to ADR-0015 registry fields: operation id, risk class, surface, role,
  posture gate, parameter schema, provenance rule, confirmation policy, and audit event.
- Outbound or mutating operations show a preview envelope before execution.
- The default for new MCP clients is installed-but-disabled until the operator reviews scopes and
  operations.

### 5. LLM Training Control and Monitoring

Controls the deferred training lifecycle without implying training is available before the corpus
and eval gate are ready.

Panels:

- **Readiness**: corpus quality, curated examples, PII status, eval gate status, base model choice.
- **Dataset curation**: accepted/edited answers, thumbs, sent-vs-draft signal, redaction status.
- **Eval gate**: fixed question set coverage, latest score, regression threshold, failed cases.
- **Training runs**: backend (`open`, MLX vs PyTorch), run status, metrics, artifacts, logs.
- **Model promotion**: compare base vs fine-tuned model, rollback, serve target, digest pinning.

Design rules:

- Training controls stay locked until ADR-0002/ADR-0011 prerequisites are satisfied.
- The UI says "training unavailable: eval gate missing" rather than hiding the section.
- Promotion is a high-risk local config mutation with confirmation and rollback.
- Fine-tuned model artifacts are treated as local data assets with backup/export warnings.

### 6. Infrastructure and Server Control

Controls local services and future server deployment posture.

Panels:

- **Service health**: Go gateway, Python worker, Ollama, storage, job runner.
- **Process control**: start/stop/restart where supported, with dependency warnings.
- **Server mode**: local desktop, trusted LAN, enterprise Linux server.
- **Resource monitoring**: CPU/GPU/memory, disk, queue depth, model warm state.
- **Logs and diagnostics**: service logs, health checks, version info, dependency audit status.
- **Updates**: model pulls, dependency audit, migrations, schema compatibility.

Design rules:

- Service restart/stop actions show downstream impact, especially when Chat will degrade.
- Server-mode changes require preflight: binding, TLS, Admin auth, worker exposure, zero-egress.
- Infrastructure failures provide a safe next action and never fabricate healthy state.
- Logs redact tokens and raw PII by design.

## Interaction Patterns

- **Left rail + detail pane** for desktop/tablet. The rail is dense and sticky; the detail pane
  uses section headers, tables, inline editors, and job drawers.
- **One settings sheet stack on phones**. The rail becomes a full-screen section picker, then one
  settings section sheet. No side-by-side controls on phone.
- **Dirty state footer** for editable sections: changed fields, reset, save, and impact summary.
- **Preflight drawer** for long-running or risky jobs: what will run, data touched, expected time,
  rollback, and audit event.
- **Confirmation dialog only for harm**: destructive, outbound, mutating, posture relaxation, or
  model promotion. Routine edits use inline save with impact summary.
- **Reasoned disabled state**: every disabled control exposes the precise blocker on hover/focus.
- **Audit-first feedback**: after a mutation, show result plus audit event id/link.

## State Model

Every settings control needs these state classes:

| State | UI treatment |
| :-- | :-- |
| `locked_floor` | Read-only value with lock icon and short rationale. |
| `available` | Editable control with save/confirm behavior defined by risk. |
| `blocked_by_posture` | Disabled with zone/posture explanation and link to posture section. |
| `needs_auth` | Disabled until operator authenticates or reconnects source/client. |
| `running` | Progress row with cancel only when cancellation is safe. |
| `failed` | Error summary, no data changed/partial data changed, retry/logs actions. |
| `stale` | Warning chip with last verified timestamp and self-check action. |

## Confirmation and Audit Matrix

| Action | Confirmation | Audit |
| :-- | :-- | :-- |
| Enable source import | Admin confirm with source, target store, PII posture | `source.enabled` |
| Run import/sync | Preflight confirm when it writes corpus | `source.sync_started`, `source.sync_finished` |
| Enable live read | Admin confirm with network posture and operation list | `capability.live_read_enabled` |
| Enable MCP operation | Admin confirm with scopes, risk class, confirmation policy | `mcp.operation_enabled` |
| Rotate API secret | Admin confirm; new secret write-only | `api.secret_rotated` |
| Change binding/LAN mode | Admin confirm with network-zone preflight | `api.binding_changed` |
| Delete corpus/index/session data | Object-name confirm or undo when possible | `storage.deleted` |
| Start training run | Admin confirm after readiness passes | `training.run_started` |
| Promote model | Admin confirm with comparison, target, rollback | `model.promoted` |
| Restart service | Admin confirm with affected surfaces | `infra.service_restarted` |

## Navigation Labels

Use plain labels, not clever names:

- Overview
- Data Sources
- Storage
- APIs
- MCP Clients
- Training
- Infrastructure
- Audit Log

## Responsive Requirements

- **1440p laptop**: rail + detail + optional right job/audit drawer can coexist.
- **Surface landscape**: rail + detail; drawers replace the detail pane temporarily.
- **Surface portrait / constrained windows**: rail may collapse to icon labels; only one drawer or
  secondary detail surface active at a time.
- **Phone**: section picker then one full-screen sheet; tables become keyed rows with primary
  facts first and actions below.

## Accessibility Requirements

- Settings rail is a real navigation landmark.
- Section heading receives focus on navigation.
- Tables use scoped headers; row actions are buttons with labels.
- Confirmation and preflight drawers trap focus while open and return focus to the triggering
  control.
- State chips are paired with text and icons; color alone never carries meaning.
- Keyboard users can reach logs, disabled-state explanations, and audit links.

## Verification Plan

- Static fixtures for every section in healthy, blocked, failed, and locked-floor states.
- Interaction tests for save, reset, preflight, confirmation, cancellation, and audit-link flow.
- Security tests proving Chat cannot render or call Admin settings routes.
- Operation-registry fixtures proving unknown/free-form MCP operations render as blocked.
- Responsive tests at 1440p laptop, constrained desktop, Surface landscape, Surface portrait, and
  phone widths.
- Accessibility checks for navigation, tables, drawers, dialogs, focus return, and reduced motion.

## Open Decisions

1. Whether Settings uses one route with section anchors or one route per section.
2. Whether MCP client setup appears in Settings only, or also as a guided first-run flow when a
   client is first installed.
3. Whether backups live under Storage only, or also get a top-level Disaster Recovery page once
   restore workflows harden.

## Not in This Plan

- React component implementation.
- Backend API schemas for each settings endpoint.
- OAuth/app-registration details for Outlook, Salesforce, or future clients.
- Training backend selection; this remains in the training backend plan.

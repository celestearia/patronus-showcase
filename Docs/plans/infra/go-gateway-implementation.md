---
status: proposed
date: 2026-07-27
deciders: Project Lead
supersedes:
superseded-by:
---

# Go Gateway Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development`
> or `superpowers:executing-plans` to implement this plan task-by-task. Steps use checkbox
> syntax for tracking.

## Goal

Build the production Go gateway that turns Spike 06 into the real browser-facing enforcement
point for Patronus Chat and Admin traffic.

## Inputs

- Spike 06: proven gateway shape, typed
  worker proxy, SSE stream, CORS allowlist, Admin role/CSRF/confirmation gate, sanitized audit
  semantics.
- [ADR-0003](../../adr/0003-service-topology.md): Go owns the edge, SSE streaming,
  orchestration, and SQLite session state; Python owns ML/RAG/ingest/scraping.
- [ADR-0008](../../adr/0008-dual-lifecycle-sessions.md): live chat state is captured in SQLite
  from day one and later curated into training examples.
- [ADR-0015](../../adr/0015-llm-capability-contract.md): capability is an allowlisted typed
  operation with provenance, confirmation, and audit.
- [Trust boundary](../../security/trust-boundary.md): Chat/Admin split is enforced server-side by
  the gateway, with Admin auth mandatory even locally.
- [Inter-service contract](../../security/inter-service-contract.md): the gateway is the only
  exposed service and the worker is never browser-reachable.
- [Content security](../../security/content-security.md): the gateway serves CSP and supports
  verifiable zero-egress.
- [Admin Settings API schemas](admin-settings-api-schemas.md): Admin routes, envelopes, enums,
  and audit expectations.

## Architecture

The gateway is a thin Go service with explicit packages for routing, auth/session, CSRF, route
authorization, audit, worker/Ollama clients, SSE, CSP, and Admin settings handlers. Browser traffic
is always suspicious: every request gets a request id, surface classification, CORS/CSP policy,
route authorization, bounded body parsing, sanitized errors, and audit where required.

The Python worker remains reachable only from the gateway over a unix socket or loopback with
service authentication. The gateway never performs ML, embeddings, ingestion, scraping, or
training; it validates intent, orchestrates calls, streams results, persists live session state,
and records local audit events.

SQLite is the recommended v1 store for gateway-owned persistent app state because Patronus is
local-first and single-writer at the gateway boundary. It is the right fit for transactional,
relational records such as sessions, chat turns, audit events, CSRF tokens, confirmation records,
jobs, and settings. LanceDB remains Python-owned and AI-shaped: corpus chunks, embeddings, hybrid
retrieval data, and curated training examples. Keep the gateway storage behind repository
interfaces so a future enterprise deployment can replace SQLite with PostgreSQL without changing
route handlers.

## Tech Stack

- Go 1.22+ for the gateway.
- Standard `net/http` router unless route complexity proves a small router is needed.
- SQLite for sessions, audit, confirmation records, request jobs, and gateway-owned settings.
- `database/sql` with a small SQLite driver selected during implementation.
- Repository interfaces around gateway storage so SQLite is a v1 implementation detail, not an
  irreversible architecture lock.
- `httptest` contract tests with fake worker/Ollama transports before any live socket tests.
- `go test`, `go vet`, `govulncheck`, and `golangci-lint` as verification gates.

## Global Constraints

- No production code may be built before this plan is approved by the Project Lead.
- The gateway stays thin: no ML, chunking, scraping, embeddings, or training logic.
- The gateway is the only browser-exposed backend service.
- The Python worker binds `127.0.0.1` or a unix socket, never `0.0.0.0`.
- Chat and Admin are separate surfaces and separate origins.
- Admin authentication is mandatory, even locally.
- Route authorization is default-deny; new routes are operator-only until explicitly allowlisted.
- Every state-changing Admin request requires CSRF protection.
- Every mutation response includes `request_id` and `audit_event_id`.
- Audit records never contain request bodies, tokens, prompts, raw PII, or secret values.
- Secrets are write-only in APIs; responses expose `configured: true/false`.
- SQLite stores session records and auth metadata, not raw passwords, OAuth tokens, Salesforce
  tokens, refresh tokens, API keys, or other plaintext secrets.
- Store secret material in OS-protected storage where available; SQLite may store only a secret
  reference, hash/verifier, expiry, revocation state, or `configured: true/false`.
- All request and response bodies are size-bounded and schema-validated.
- Worker and Ollama failures fail closed; the gateway never fabricates an answer.
- CSP is served by the gateway with `'self'`-only network/resource policy.
- Tests must include negative fixtures for missing auth, wrong surface, expired session, missing
  CSRF, unknown operation, forged target, blocked posture, malformed worker output, and worker
  unavailability.

## Target File Structure

```text
go.mod
go.sum
cmd/server/main.go
pkg/config/config.go
pkg/server/server.go
pkg/httpx/errors.go
pkg/httpx/request_context.go
pkg/httpx/json.go
pkg/cors/cors.go
pkg/csp/csp.go
pkg/auth/session.go
pkg/auth/store_sqlite.go
pkg/auth/middleware.go
pkg/authz/policy.go
pkg/csrf/csrf.go
pkg/audit/event.go
pkg/audit/store_sqlite.go
pkg/audit/middleware.go
pkg/client/worker.go
pkg/client/ollama.go
pkg/sse/streamer.go
pkg/api/health.go
pkg/api/chat.go
pkg/api/retrieve.go
pkg/api/admin_settings.go
pkg/api/admin_audit.go
pkg/capability/registry.go
pkg/capability/confirmation.go
pkg/storage/migrations.go
pkg/storage/schema.sql
internal/testsupport/http.go
internal/testsupport/sqlite.go
internal/testsupport/worker.go
```

## Phase Gates

| Gate | Must prove |
| :-- | :-- |
| Gate 1 | Server boots locally, exposes `/healthz`, emits request ids, and has no privileged routes open. |
| Gate 2 | Chat/Admin route policy, CORS, Admin auth, CSRF, CSP, and sanitized error envelopes work before any Admin mutation executes. |
| Gate 3 | Durable audit and SQLite session capture exist before Chat is wired to live model output. |
| Gate 4 | Worker/Ollama clients are typed, bounded, authenticated, and fail closed. |
| Gate 5 | Admin Settings routes satisfy the schema contract and return audit ids for mutations. |
| Gate 6 | End-to-end harness proves Chat cannot reach Admin, Admin cannot mutate without auth/CSRF/confirmation, worker is not browser-reachable, and zero-egress headers are present. |

## Tasks

### Task 1: Production Go Skeleton

**Files**

- Create: `go.mod`
- Create: `cmd/server/main.go`
- Create: `pkg/config/config.go`
- Create: `pkg/server/server.go`
- Create: `pkg/api/health.go`
- Create: `pkg/httpx/request_context.go`
- Create: `pkg/httpx/errors.go`
- Create: `internal/testsupport/http.go`

**Implementation**

- [ ] Create the root Go module for production code; keep Spike 06 isolated and do not import
  spike code directly.
- [ ] Build `pkg/config.Config` with `BindAddress`, `ChatOrigin`, `AdminOrigin`, `WorkerEndpoint`,
  `WorkerAuthTokenRef`, `OllamaEndpoint`, `SQLitePath`, `NetworkZone`, and timeout values.
- [ ] Build `pkg/server.New(config, dependencies)` returning `http.Handler`.
- [ ] Add `GET /healthz` returning `{"request_id":"...","service":"patronus-go-gateway","status":"ok"}`.
- [ ] Add request-id middleware that accepts no caller-supplied trust; generate ids server-side.
- [ ] Add the shared JSON error envelope:

```json
{
  "request_id": "req_01",
  "error": {
    "code": "not_found",
    "message": "Route not found.",
    "data_changed": false,
    "safe_next_action": "Check the endpoint path."
  }
}
```

**Tests**

- [ ] `GET /healthz` returns 200 with `request_id`, service, and status.
- [ ] Unknown routes return 404 with `data_changed: false`.
- [ ] Caller-supplied request id headers are ignored or copied only into a non-authoritative
  correlation field.

**Acceptance**

- [ ] `go test ./...` passes.
- [ ] `go vet ./...` passes.

### Task 2: Route Policy, Surface Classification, and CORS

**Files**

- Create: `pkg/authz/policy.go`
- Create: `pkg/cors/cors.go`
- Modify: `pkg/server/server.go`
- Test: `pkg/authz/policy_test.go`
- Test: `pkg/cors/cors_test.go`

**Implementation**

- [ ] Define `Surface` as `chat` or `admin`.
- [ ] Define `Role` as `anonymous`, `fse`, or `operator`.
- [ ] Define `RoutePolicy` with method, path pattern, allowed surface, required role, risk class,
  mutation flag, and CSRF-required flag.
- [ ] Add an explicit Chat allowlist for `/healthz`, `POST /api/chat`, and allowed static assets.
- [ ] Treat every `/api/admin/*` route as Admin-only and operator-required.
- [ ] Reject unknown API routes by default before any handler can run.
- [ ] Implement CORS that only reflects `ChatOrigin` for Chat routes and `AdminOrigin` for Admin
  routes; never reflect arbitrary origins.

**Tests**

- [ ] Chat origin can preflight `POST /api/chat`.
- [ ] Chat origin cannot preflight or call `/api/admin/settings/overview`.
- [ ] Admin origin can preflight Admin routes.
- [ ] Untrusted origin receives no `Access-Control-Allow-Origin`.
- [ ] A new route without policy is denied by default.

**Acceptance**

- [ ] Spike 06 CORS tests are ported into production package tests.
- [ ] Negative route-policy tests fail closed with 403 or 404 and sanitized errors.

### Task 3: SQLite Storage and Migrations

**Files**

- Create: `pkg/storage/schema.sql`
- Create: `pkg/storage/migrations.go`
- Create: `internal/testsupport/sqlite.go`
- Test: `pkg/storage/migrations_test.go`

**Implementation**

- [ ] Define repository interfaces for gateway-owned app state before writing SQLite-specific code:
  session store, chat-turn store, audit store, confirmation store, job store, and settings store.
- [ ] Create migrations for `sessions`, `chat_turns`, `operator_sessions`, `csrf_tokens`,
  `audit_events`, `confirmations`, `jobs`, and `gateway_settings`.
- [ ] Store only auth/session metadata in SQLite: session id hash, role, surface, issued time,
  expiry, revocation status, CSRF token hash, confirmation ids, and secret references.
- [ ] Do not store raw local passwords, OAuth tokens, Salesforce tokens, refresh tokens, API keys,
  request bodies, prompts, raw PII, or plaintext secrets in SQLite.
- [ ] Use WAL mode and foreign keys.
- [ ] Add migration version tracking.
- [ ] Add test helpers for isolated temporary SQLite databases.

**Tests**

- [ ] Empty database migrates to latest schema.
- [ ] Re-running migrations is idempotent.
- [ ] Foreign keys reject orphan `chat_turns`, `csrf_tokens`, and `confirmations`.
- [ ] Audit event columns do not include raw body, token, prompt, or secret fields.
- [ ] Auth/session tables do not include plaintext password, OAuth token, Salesforce token,
  refresh token, API key, or secret-value columns.
- [ ] Repository interface tests pass against the SQLite implementation.

**Acceptance**

- [ ] Database schema supports ADR-0008 live session capture and Admin audit before Chat is wired.
- [ ] SQLite is documented and implemented as the local v1 transactional store, while repository
  interfaces preserve a later PostgreSQL migration path.

### Task 4: Admin Authentication and Session Store

**Files**

- Create: `pkg/auth/session.go`
- Create: `pkg/auth/store_sqlite.go`
- Create: `pkg/auth/middleware.go`
- Modify: `pkg/server/server.go`
- Test: `pkg/auth/session_test.go`
- Test: `pkg/auth/middleware_test.go`

**Implementation**

- [ ] Implement local operator login using a configured local secret or OS-keychain-backed secret.
- [ ] Store only session ids, hashed verifier material, role, surface, issued time, expiry, and
  revocation status in SQLite.
- [ ] Bind operator sessions to the Admin origin.
- [ ] Use `SameSite=Strict`, `HttpOnly`, and `Secure` when TLS is enabled.
- [ ] Treat missing, expired, revoked, malformed, or Chat-scoped sessions as unauthenticated.

**Tests**

- [ ] Admin route without session returns 403 and audits denial.
- [ ] Expired session returns 403 and audits denial.
- [ ] Chat session cannot call Admin routes.
- [ ] Operator session can call Admin read routes.
- [ ] Logout revokes session and blocks later Admin calls.

**Acceptance**

- [ ] Admin authentication is mandatory even when `BindAddress` is localhost.

### Task 5: CSRF and Confirmation Gate

**Files**

- Create: `pkg/csrf/csrf.go`
- Create: `pkg/capability/confirmation.go`
- Modify: `pkg/auth/middleware.go`
- Test: `pkg/csrf/csrf_test.go`
- Test: `pkg/capability/confirmation_test.go`

**Implementation**

- [ ] Issue CSRF tokens bound to operator session id, Admin origin, expiry, and method/path scope.
- [ ] Require CSRF on every route policy marked `Mutation`.
- [ ] Create confirmation preflight records with target, operation, risk class, expiry, and exact
  confirmation phrase.
- [ ] Require confirm calls to include a live preflight id and exact phrase for destructive or
  high-risk mutations.
- [ ] Mark confirmation records consumed exactly once.

**Tests**

- [ ] Missing CSRF blocks Admin mutation.
- [ ] Wrong-origin CSRF blocks Admin mutation.
- [ ] Expired CSRF blocks Admin mutation.
- [ ] Valid CSRF allows handler execution.
- [ ] Missing preflight id blocks destructive confirmation.
- [ ] Reused preflight id blocks destructive confirmation.
- [ ] Wrong confirmation phrase returns `confirmation_mismatch` with `data_changed: false`.

**Acceptance**

- [ ] Spike 06 Admin role/CSRF/confirmation tests are ported and expanded against persistent
  session-bound tokens.

### Task 6: Durable Audit

**Files**

- Create: `pkg/audit/event.go`
- Create: `pkg/audit/store_sqlite.go`
- Create: `pkg/audit/middleware.go`
- Create: `pkg/api/admin_audit.go`
- Test: `pkg/audit/store_sqlite_test.go`
- Test: `pkg/audit/middleware_test.go`
- Test: `pkg/api/admin_audit_test.go`

**Implementation**

- [ ] Define `AuditEvent` fields: `audit_event_id`, `timestamp`, `actor`, `surface`, `method`,
  `path`, `operation`, `target`, `risk_class`, `result`, `status`, `confirmation_id`,
  `request_id`, and `sanitized_error`.
- [ ] Persist audit events in SQLite.
- [ ] Add redaction guard that rejects audit writes containing known secret field names or raw
  request body markers.
- [ ] Audit denied Admin authorization, denied CSRF, confirmation failure, accepted mutation,
  worker failure, service auth failure, and capability execution.
- [ ] Implement `GET /api/admin/settings/audit` and `GET /api/admin/settings/audit/{audit_event_id}`.

**Tests**

- [ ] Every Admin mutation response includes an audit event id.
- [ ] Denied auth and CSRF attempts write audit events.
- [ ] Audit queries require operator session.
- [ ] Audit rows never include request body, token, secret, password, authorization, cookie, or raw
  prompt fields.

**Acceptance**

- [ ] Durable audit closes Spike 06's in-memory-only gap.

### Task 7: Worker Client Contract A

**Files**

- Create: `pkg/client/worker.go`
- Create: `internal/testsupport/worker.go`
- Modify: `pkg/api/retrieve.go`
- Test: `pkg/client/worker_test.go`
- Test: `pkg/api/retrieve_test.go`

**Implementation**

- [ ] Define production `RetrieveRequest`, `RetrieveResponse`, `RetrievedChunk`, and
  `ChunkMetadata` from Contract A.
- [ ] Validate non-empty query, bounded `top_k`, allowed `filter_category`, response size, and
  metadata enum values.
- [ ] Support unix socket transport first; support loopback with service auth token as fallback.
- [ ] Add gateway-to-worker role/surface assertion headers generated by gateway auth context.
- [ ] Convert worker transport errors, non-2xx status, malformed JSON, and oversized responses to
  sanitized gateway errors.

**Tests**

- [ ] Valid retrieve request calls `/retrieve` with typed payload.
- [ ] Browser cannot reach worker directly through the gateway.
- [ ] Missing worker auth fails closed.
- [ ] Worker 500 returns sanitized `worker_unavailable`.
- [ ] Malformed worker JSON returns sanitized `worker_unavailable`.
- [ ] Oversized worker response returns sanitized `worker_response_too_large`.

**Acceptance**

- [ ] Spike 06 worker failure tests are ported and expanded with size/auth coverage.

### Task 8: SSE Streamer and Chat Session Capture

**Files**

- Create: `pkg/sse/streamer.go`
- Create: `pkg/api/chat.go`
- Modify: `pkg/storage/schema.sql`
- Test: `pkg/sse/streamer_test.go`
- Test: `pkg/api/chat_test.go`

**Implementation**

- [ ] Implement SSE writer for `answer`, `error`, and `done` events, with citations inside
  the validated `answer` envelope until retrieval-specific events are needed.
- [ ] Escape all user, corpus, and model text as JSON data fields.
- [ ] Bound stream duration and stop on request cancellation.
- [ ] Capture each chat turn into SQLite with `query`, answer summary, retrieved chunk ids,
  prompt type, outcome placeholder, edited text placeholder, and PII flags.
- [ ] Keep Chat unauthenticated only where the configured posture allows it; never grant Admin role.

**Tests**

- [ ] Valid Chat request streams a structured `answer` event and `done`.
- [ ] Empty message returns `invalid_chat_request`.
- [ ] Worker failure streams one `error` event and audits failure.
- [ ] Client cancellation stops worker/model work.
- [ ] Chat turn is persisted with retrieved chunk ids and no Admin privileges.
- [ ] Raw prompt does not enter audit events.

**Acceptance**

- [ ] ADR-0008 capture starts before model training exists.

### Task 9: Ollama Client and Grounded Answer Orchestration

**Files**

- Create: `pkg/client/ollama.go`
- Modify: `pkg/api/chat.go`
- Test: `pkg/client/ollama_test.go`
- Test: `pkg/api/chat_ollama_test.go`

**Implementation**

- [ ] Define a minimal Ollama streaming client for local model generation.
- [ ] Build prompts only from the user message, retrieved snippets, citation metadata, and
  selected `prompt_type`.
- [ ] Refuse to answer when retrieval returns no grounded context unless product copy explicitly
  allows a local "not enough context" response.
- [ ] Collect model output into a validated `patronus_answer` envelope before sending it
  through `pkg/sse`; send citations from retrieval metadata, not model markup.
- [ ] Sanitize Ollama transport, status, malformed stream, and timeout failures.

**Tests**

- [ ] Retrieved context is included in the Ollama request.
- [ ] Citation fields are sourced from retrieval metadata, not model output.
- [ ] Ollama unavailable returns SSE error and audit failure.
- [ ] Malformed Ollama stream returns SSE error without partial unsafe markup execution.
- [ ] Stream duration timeout ends with a sanitized error.

**Acceptance**

- [ ] Chat can use local model streaming while keeping the worker and model failures fail-closed.

### Task 10: Admin Settings API Surface

**Files**

- Create: `pkg/api/admin_settings.go`
- Modify: `pkg/authz/policy.go`
- Modify: `pkg/audit/event.go`
- Test: `pkg/api/admin_settings_test.go`

**Implementation**

- [ ] Implement `GET /api/admin/settings/overview`.
- [ ] Implement storage preflight and confirm route from the Admin Settings schema.
- [ ] Implement API access read/update stubs that mutate only gateway-owned settings.
- [ ] Implement infrastructure health read route using gateway, worker, and Ollama health checks.
- [ ] Return `request_id` on every response and `audit_event_id` on every mutation.
- [ ] Route source sync, MCP client, and training endpoints to explicit blocked/readiness states
  until their owning backend plans are approved and implemented.

**Tests**

- [ ] Every Admin Settings endpoint rejects unauthenticated, expired, Chat-session, and missing
  CSRF callers where applicable.
- [ ] Every mutation returns `audit_event_id`.
- [ ] Secrets are write-only and never returned.
- [ ] Training endpoints return readiness-gated states, not implied training availability.
- [ ] Unknown enum values fail validation.

**Acceptance**

- [ ] Admin UI can consume real gateway-backed schemas without self-authorizing.

### Task 11: ADR-0015 Capability Registry

**Files**

- Create: `pkg/capability/registry.go`
- Modify: `pkg/capability/confirmation.go`
- Test: `pkg/capability/registry_test.go`

**Implementation**

- [ ] Define operation registry fields from ADR-0015: `operation_id`, `risk_class`,
  `allowed_surface`, `required_role`, `posture_gate`, `parameter_schema`,
  `target_provenance`, `confirmation_policy`, and `audit_event_name`.
- [ ] Validate operation id and parameter schema before any worker-backed action is invoked.
- [ ] Validate targets from server metadata, current session context, or explicit user-entered ids
  verified by the gateway.
- [ ] Require confirmation for outbound, mutation, and destructive operations.
- [ ] Block live reads in strict or unknown zones unless the registry policy explicitly permits
  confirmation-gated execution.

**Tests**

- [ ] Unknown operations fail closed.
- [ ] Free-form SOQL, URLs, and shell-like operation ids fail closed.
- [ ] Forged entity ids fail target provenance validation.
- [ ] Wrong-surface operations fail closed.
- [ ] Missing confirmation blocks outbound/mutation/destructive operations.
- [ ] Blocked-zone live reads fail closed.

**Acceptance**

- [ ] Capability execution has a structural gate before any MCP or live-source operation is exposed.

### Task 12: CSP, Static Serving, and Zero-Egress Evidence

**Files**

- Create: `pkg/csp/csp.go`
- Modify: `pkg/server/server.go`
- Test: `pkg/csp/csp_test.go`
- Test: `pkg/server/static_test.go`

**Implementation**

- [ ] Serve CSP headers on Chat and Admin responses.
- [ ] Start with Report-Only mode in development and enforce mode in strict posture.
- [ ] Use per-response nonces for scripts/styles where the static app requires them.
- [ ] Set `connect-src 'self'`, `img-src 'self' data:`, `font-src 'self'`,
  `object-src 'none'`, `base-uri 'none'`, `frame-ancestors 'none'`, and `form-action 'self'`.
- [ ] Ensure Chat answer text and retrieved corpus snippets are never rendered as HTML by the
  gateway or API responses.
- [ ] Add a local zero-egress check script that runs the gateway with fake worker/Ollama and
  verifies no external hostnames are contacted during normal Chat/Admin page load.

**Tests**

- [ ] CSP header exists on Chat and Admin responses.
- [ ] CSP includes `'self'`-only network/resource policy.
- [ ] Untrusted text is returned only as JSON/SSE data, never server-rendered markup.
- [ ] Zero-egress harness passes with fake dependencies.

**Acceptance**

- [ ] Content-security gateway obligations move from "to build" to tested.

### Task 13: Runtime Health, Posture, and Operations

**Files**

- Modify: `pkg/api/health.go`
- Modify: `pkg/api/admin_settings.go`
- Modify: `pkg/config/config.go`
- Test: `pkg/api/health_test.go`
- Test: `pkg/api/admin_infrastructure_test.go`

**Implementation**

- [ ] Expose public `/healthz` with gateway-only status.
- [ ] Expose Admin-only infrastructure status with gateway, worker, Ollama, SQLite, CSP, CSRF, and
  audit status.
- [ ] Boot in strict posture by default.
- [ ] Treat LAN binding, TLS relaxation, route exposure, and secret rotation as Admin mutations
  requiring preflight, CSRF, confirmation, and audit.
- [ ] Report degraded Chat mode when worker/Ollama is unavailable; keep Admin fail-closed when
  auth storage is unavailable.

**Tests**

- [ ] Strict posture is the default when no config is supplied.
- [ ] Admin infrastructure status requires operator session.
- [ ] Gateway health does not leak internal endpoints or secrets.
- [ ] Server-mode mutations require preflight, CSRF, confirmation, and return audit event id.

**Acceptance**

- [ ] Operators can see runtime truth without relaxing security floors.

### Task 14: End-to-End Harness and Release Gate

**Files**

- Create: `tools/gateway/run-contract-suite.sh`
- Create: `tools/gateway/zero-egress-check.sh`
- Create: `Docs/review-evidence/go-gateway.md`
- Modify: `Docs/plans/infra/go-gateway-implementation.md`

**Implementation**

- [ ] Add a contract suite that runs Go unit tests, fake-worker integration tests, route-policy
  negative fixtures, and audit redaction checks.
- [ ] Add a zero-egress local run with fake worker/Ollama.
- [ ] Add dependency checks with `govulncheck` and `golangci-lint`.
- [ ] Record exact commands, output, date, and machine-local constraints in review evidence.
- [ ] Update this plan's status from `proposed` to `implemented` only after the evidence file
  shows all required checks passing.

**Tests**

- [ ] `go test ./...`
- [ ] `go vet ./...`
- [ ] `govulncheck ./...`
- [ ] `golangci-lint run ./...`
- [ ] `bash tools/gateway/run-contract-suite.sh`
- [ ] `bash tools/gateway/zero-egress-check.sh`

**Acceptance**

- [ ] Release evidence proves the gateway behavior, security floors, and known remaining gaps.

## Deferred or Out of Scope

- OAuth provider-specific registration details remain in
  [OAuth/app registration](../security/oauth-app-registration.md).
- Training backend selection remains in [Training Backend](training-backend.md).
- React Admin Settings implementation remains in
  [Admin Settings React Implementation](../design/admin-settings-react-implementation.md).
- Python worker ingestion, scraping, embedding, and training implementation remain worker-owned.
- Multi-user enterprise deployment packaging is not part of the first gateway build, but the
  boundaries above preserve that path.

## Self-Review

- Spike-proven behaviors are carried forward: typed worker proxy, SSE stream, fail-closed worker
  errors, CORS allowlist, Admin role/CSRF/confirmation gates, and sanitized audit.
- Spike-unproven items are assigned tasks: durable audit, real auth/session/authorization, CSRF
  binding, replay protection, CSP, Ollama streaming, SQLite session persistence, live worker
  integration, production timeouts, and zero-egress evidence.
- The plan keeps the gateway thin and does not move ML, ingestion, scraping, or training into Go.
- The plan records SQLite as the v1 embedded transactional store for gateway-owned app state, not
  AI corpus/training data and not plaintext secret storage.
- The plan uses existing Admin Settings API vocabulary and ADR-0015 operation-registry fields.
- The plan has explicit negative fixtures for the dangerous cases called out by the security docs.

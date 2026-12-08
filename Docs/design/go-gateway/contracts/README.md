---
status: active
date: 2026-07-27
owners: Gateway, Security, Frontend
implemented-by:
  - ../../../../pkg/server/server.go
  - ../../../../pkg/server/cors.go
  - ../../../../pkg/server/middleware.go
  - ../../../../pkg/server/admin_guard.go
  - ../../../../pkg/api/index.go
  - ../../../../pkg/api/health.go
  - ../../../../pkg/api/chat.go
  - ../../../../pkg/api/chat_sessions.go
  - ../../../../pkg/api/local_session.go
  - ../../../../pkg/api/entity.go
  - ../../../../pkg/api/asset.go
  - ../../../../pkg/api/asset.go
  - ../../../../pkg/api/admin_cleaner.go
  - ../../../../pkg/api/admin_nav.go
  - ../../../../pkg/api/admin_roles.go
  - ../../../../pkg/api/shell.go
  - ../../../../pkg/api/user_settings.go
  - ../../../../pkg/authz/authz.go
  - ../../../../pkg/httpx/errors.go
  - ../../../../pkg/llm/ollama.go
  - ../../../../pkg/storage/chat_sessions.go
verified-by:
  - ../../../../pkg/server/server_test.go
  - ../../../../pkg/server/admin_guard_test.go
  - ../../../../pkg/server/admin_routes_test.go
  - ../../../../pkg/server/cors_test.go
  - ../../../../pkg/api/chat_test.go
  - ../../../../pkg/api/admin_cleaner_test.go
  - ../../../../pkg/api/shell_test.go
  - ../../../../pkg/authz/authz_test.go
  - ../../../../pkg/llm/ollama_test.go
  - ../../../../pkg/storage/chat_sessions_test.go
---

# Go Gateway Contracts

The Go gateway is the only browser-exposed backend entrypoint for Patronus Chat and,
later, Admin. It treats frontend traffic as suspicious even when the frontend is local.

## Boundary

The gateway owns:

- Browser HTTP admission.
- Request identity generation.
- Sanitized error envelopes.
- Chat/Admin route separation.
- CORS policy for browser routes.
- Future auth, authorization, CSRF, audit, rate limits, worker mediation, and local runtime mediation.

The gateway must not delegate trust to:

- Browser state.
- Caller-provided request ids.
- Client-selected operation names.
- Client-provided source ids or connector ids without server validation.
- Model output or retrieved corpus text.

## Current Routes

Mirrors the registrations in [`pkg/server/server.go`](../../../../pkg/server/server.go). Where a
method is shown in **bold** it is enforced by the Go 1.22 pattern mux; the rest are matched on path and
check the method inside the handler.

### Chat surface (browser-facing, no admin permission)

| Route | Method | Purpose |
| :-- | :-- | :-- |
| `/` | `GET` | Local developer gateway index — service status, route hints, request id, local session id. |
| `/healthz` | `GET` | Gateway status probe — service status plus configured chat-model availability. |
| `/api/chat` | `POST` | The answer stream. Validates input, runs the **in-process Go RAG** (`pkg/gorag` over `pkg/rag`), validates the structured envelope, and emits SSE `answer`/`done`. Runtime failure or malformed output is fail-closed `runtime_unavailable`. |
| `/api/chat` | `OPTIONS` | Browser preflight; allows only the configured Chat origin. |
| `/api/chat/sessions` | **`POST`** | Create a clean Chat session (issues/reuses the local session cookie). |
| `/api/chat/sessions` | **`GET`** | List the caller's sessions. |
| `/api/chat/sessions/{id}` | **`GET`** | One session's status. |
| `/api/chat/sessions/{id}` | **`DELETE`** | Delete a session the caller owns. |
| `/api/chat/sessions/{id}/messages` | **`GET`** | Server-authoritative message history for a session. |
| `/api/chat/sessions/{id}/archive` | **`POST`** | Archive a session (gzip into `chat_archives`; rehydrated on reopen). |
| `/api/chat/sessions/{id}/dismiss-notice` | **`POST`** | Dismiss the persistent restore banner for a session. |
| `/api/entity` | `GET`/`POST` | Entity disclosure — resolve a cited entity to its panel payload. |
| `/api/asset` | `GET` | Serve a corpus figure by asset id (proxied/validated; never an arbitrary path). |
| `/api/document` | `GET` | Serve/resolve a cited source document. |
| `/*` | Any | Route miss — sanitized `not_found` envelope. |

### User settings (session-scoped)

| Route | Method | Purpose |
| :-- | :-- | :-- |
| `/api/v1/user/settings` | `GET`/`POST` | Read/write the caller's settings and FSE profile. |
| `/api/v1/user/cache/purge` | `POST` | Purge the caller's semantic response cache. |
| `/api/v1/user/threads/bulk` | `POST` | Bulk thread action (archive/delete) over the caller's own sessions. |

### Admin surface — permission-gated, loopback-only

> **Every route below is wrapped in `resolver.RequirePermission(...)`, and the whole `/api/v1/admin/*`
> tree is additionally refused off-loopback by [`admin_guard.go`](../../../../pkg/server/admin_guard.go).**
> The shell routes host a real PTY (RCE by design), which is why the gateway is never bound to the LAN —
> see [`Makefile`](../../../../Makefile) `SERVE` / `SERVE-LAN`.

| Route | Permission | Purpose |
| :-- | :-- | :-- |
| `/api/v1/admin/nav/launcher` | *(nav)* | Admin workspace launcher payload. |
| `/api/v1/admin/nav/escalate` | *(nav)* | Escalate the current session into the Admin surface. |
| `/api/v1/admin/cleaner/status` | `PermCleanerRun` | Cleaner service status. |
| `/api/v1/admin/cleaner/corpus` | `PermCleanerRun` | Corpus statistics (docs/chunks/figures/cases). |
| `/api/v1/admin/cleaner/reingest` | `PermCleanerRun` | Start a re-ingest of the cleaned corpus. |
| `/api/v1/admin/cleaner/reingest/status` | `PermCleanerRun` | Re-ingest progress. |
| `/api/v1/admin/cleaner/reingest/logs` | `PermCleanerRun` | Re-ingest log tail. |
| `/api/v1/admin/cleaner/salesforce` | `PermCleanerRun` | Fetch + clean one Salesforce case. **READ-ONLY** (GET-only client) and SSRF-restricted by `HostPolicy`. |
| `/api/v1/admin/cleaner/parse` | `PermCleanerRun` | Clean a local file, file-server path, or M365/SharePoint URL. |
| `/api/v1/admin/cleaner/batch` | `PermCleanerRun` | Batch clean. |
| `/api/v1/admin/shell/stream` | `PermAdminAccess` | Operator PTY output stream (SSE). |
| `/api/v1/admin/shell/input` | `PermAdminAccess` | Operator PTY keystrokes. |
| `/api/v1/admin/shell/resize` | `PermAdminAccess` | Operator PTY window resize. |
| `/api/v1/admin/roles` | `PermRolesManage` | List roles. |
| `/api/v1/admin/roles/create` | `PermRolesManage` | Create a role. |
| `/api/v1/admin/roles/update` | `PermRolesManage` | Update a role. |
| `/api/v1/admin/roles/delete` | `PermRolesManage` | Delete a role. |

## Request Identity

- The gateway generates its own request id for each request.
- Caller-supplied `X-Request-ID` is not trusted.
- The generated id is returned in the `X-Request-ID` response header and JSON envelopes.
- Future audit records must use the gateway-generated id, not a client-provided value.

## Authentication (ADR-0017)

Four routes, deliberately **outside** `/api/v1/admin/` so they remain reachable off-loopback — a
gateway served over the LAN by `make SERVE-LAN` must still be signable-into, and `admin_guard.go`
refuses the admin tree from any non-loopback address.

| Route | Session required | Notes |
| :-- | :-- | :-- |
| `POST /api/v1/auth/login` | no | One 401 for an unknown email and a wrong password alike. Rate-limited. |
| `POST /api/v1/auth/logout` | no | Idempotent, always 2xx — it must not reveal whether the token was real, and a sign-out that errors after an expiry is a dead end. |
| `GET /api/v1/auth/session` | no | Answers `{authenticated, claimed, claim_available?, user?, password_change_required?}`. Deliberately not gated: the login screen calls it to choose between a sign-in form and a claim form. `expires_in_seconds` is declared but **omitted in practice** — a session is bounded by the network it was opened from, not by a clock, so there is no deadline to count down to. |
| `POST /api/v1/auth/claim` | no | Creates the first Admin on an instance with no accounts. The only remaining use of `PATRONUS_ADMIN_PASSCODE`. Rate-limited. |

**A session ends on a change of network, not on a clock.** `pkg/netid` fingerprints the network behind
the machine's egress route; the value is stored at sign-in and compared on every request, so a session
survives ordinary work indefinitely and is refused once the machine is seen somewhere else. An
undeterminable network on either side means "nothing to compare" and is never a refusal. It is a
convenience boundary, not a security boundary — see [trust-boundary §3](../../../security/trust-boundary.md).

**Every other route requires a signed-in user**, Chat included. `/healthz` is the one exception and
no longer mints or publishes an identity. `POST /api/v1/admin/nav/escalate` is **gone** with passcode
elevation; `/nav/launcher` remains and reports whether the user's ROLE carries `admin.access`.

The user directory lives under the admin tree on `roles.manage`: `GET /api/v1/admin/users` plus
`/users/create`, `/users/{id}/update`, `/users/{id}/password`, `/users/{id}/delete`.

## Local Test Session Cookie — RETIRED

> **Retired 2026-10-05 by [ADR-0017](../../../adr/0017-identity-and-authentication.md).** This
> section described `patronus_local_session` as being for "local multi-user testing only … before
> production auth exists". Production auth exists. The cookie is no longer issued, read, or keyed on
> by anything: identity is a `users` row resolved from the `patronus_auth` bearer cookie, whose
> SHA-256 digest is the stored value. The name survives in one place only, so that login can actively
> expire a stale cookie a returning browser still holds. The text below is kept as the record of what
> it was.

The gateway issues `patronus_local_session` for local multi-user testing only. It lets
different browser cookie jars hold separate local Chat workspaces before production auth exists.

Rules:

- Missing or invalid cookie gets a new opaque `lus_...` value.
- Existing valid cookie is reused.
- `/` returns local route hints and the current value as `local_user_session_id`.
- `/healthz` returns the current value as `local_user_session_id` so the UI can scope
  local storage.
- `/api/chat/sessions` creates a new empty SQLite-backed Chat session for that local
  test user.
- `/api/chat` also ensures the cookie exists before streaming.
- This cookie is not production auth, not authorization, not operator identity, and not
  sufficient for audit identity.

## Runtime Health

`GET /healthz` reports gateway liveness and sanitized local model availability:

```json
{
  "request_id": "req_...",
  "service": "patronus-go-gateway",
  "status": "ok",
  "local_user_session_id": "lus_...",
  "model": {
    "status": "available",
    "chat_model": "ornith:latest"
  }
}
```

Rules:

- `model.status` is `available`, `model_missing`, or `unavailable`.
- `status` is `ok` only when the gateway is live and the configured chat model is available.
- Degraded model health keeps HTTP `200` because `/healthz` still proves gateway reachability.
- The response must not expose the Ollama endpoint, host, port, process details, stack traces, or
  raw transport errors.
- `error_code`, when present, is a sanitized operator hint such as `model_missing` or
  `ollama_unreachable`.

## Chat Session Creation

`POST /api/chat/sessions`

```json
{
  "request_id": "req_...",
  "local_user_session_id": "lus_...",
  "session": {
    "id": "session_...",
    "title": "New support thread",
    "snippet": "No prompt sent yet",
    "created_at": "2026-07-27T12:00:00Z",
    "updated_at": "2026-07-27T12:00:00Z",
    "message_count": 0
  }
}
```

Rules:

- A new chat session always starts with zero messages.
- The session id is generated by the gateway, not the browser.
- Session creation must write to SQLite before returning `201`.
- SQLite failure returns `503` with `sqlite_unavailable`; the UI must not fabricate a
  durable session id when this happens.

## CORS Contract

Current Chat CORS:

- Allowed origin: `config.ChatOrigin`.
- Default local origin: `http://localhost:5173`.
- Route: `/api/chat`.
- Methods: `POST, OPTIONS`.
- Headers: `Content-Type`.

Rules:

- Do not reflect arbitrary origins.
- Do not use wildcard origins for Chat or Admin.
- Admin must receive its own stricter origin/auth policy when implemented.
- CORS is browser admission only; it is not authorization.

## Chat Request Schema

`POST /api/chat`

```json
{
  "session_id": "session-001",
  "message": "Aspen on SN613 has no display after CMOS swap",
  "stream": true,
  "prompt_type": "troubleshoot",
  "verbosity": "standard"
}
```

Validation:

- Request body must be valid JSON.
- `message` must be non-empty after trimming.
- Invalid input returns HTTP `400` with `invalid_chat_request`.
- The gateway does not echo prompt text in runtime-unavailable errors.

## Chat Stream Schema

Successful Chat requests return:

```text
Content-Type: text/event-stream
Cache-Control: no-cache
Connection: keep-alive
```

Runtime-connected stream:

```text
event: answer
data: {"type":"patronus_answer","confidence":"model_only","blocks":[{"type":"summary","text":"Start at the board, not the panel."}],"citations":[]}

event: done
data: {"status":"ready"}
```

Fail-closed stream:

```text
event: error
data: {"code":"runtime_unavailable","message":"The local model runtime did not return a safe structured answer.","safe_next_action":"Check that Ollama is running, the configured chat model is available, and the model follows the answer schema."}

event: done
data: {"status":"blocked"}
```

Current runtime:

- Endpoint: `config.OllamaEndpoint`, default `http://127.0.0.1:11434`.
- Chat model: `config.OllamaChatModel`, default `ornith:latest`.
- Local overrides: `PATRONUS_OLLAMA_ENDPOINT` and `PATRONUS_OLLAMA_CHAT_MODEL`.
- Gateway endpoint called: Ollama `POST /api/generate` with `stream: true`, `think: false`,
  and a JSON schema `format` requiring `patronus_answer`.

Future stream events may add:

- `event: retrieval` with structured source ids and citation metadata.
- typed incremental answer-block events if token-like streaming is reintroduced.

Future events must remain additive. Removing or renaming current events requires
updating the Chat contract and tests in the same change.

## Error Envelope

Non-stream JSON errors use:

```json
{
  "request_id": "req_...",
  "error": {
    "code": "not_found",
    "message": "Route not found.",
    "data_changed": false,
    "safe_next_action": "Check the endpoint path."
  }
}
```

Rules:

- Errors must be sanitized for end users/operators.
- `data_changed` must be explicit.
- `safe_next_action` must be present.
- Raw paths, secrets, stack traces, tokens, prompt text, and connector payloads must not leak.

## Audit Contract

Audit is not implemented in the current skeleton, but every future gateway route must
be designed so audit can be added without changing the browser contract.

Minimum audit fields:

- Gateway-generated request id.
- Authenticated actor id when available.
- Surface: `chat` or `admin`.
- Route and method.
- Decision: `allowed`, `denied`, `blocked`, or `failed`.
- Data-change flag.
- Operation id for typed Admin/MCP actions.
- Connector target for Outlook, Salesforce, or future clients.
- Timestamp and duration.

Audit records must not contain raw prompts, secrets, connector tokens, or full corpus
snippets. Store references or redacted summaries instead.

## Verification

Current evidence:

- `go test ./...` covers local gateway index, health/model availability, request id generation, CORS
  preflight, SQLite chat-session creation, invalid Chat request rejection,
  Ollama structured-answer validation, fail-closed Chat SSE behavior, and sanitized route misses.
- `go vet ./...` passes.
- Local smoke checks confirmed `/healthz` and `/api/chat` through the Vite proxy.

Required future evidence:

- Admin route denies unauthenticated requests before handler execution.
- Audit event emitted for allowed, denied, blocked, failed, and mutating operations.
- Runtime-connected Chat stream does not emit ungrounded answer text without retrieval state.
- CORS rejects untrusted Chat and Admin origins.

---
status: proposed
date: 2026-07-27
deciders: Project Lead
supersedes:
superseded-by:
---

# Admin Settings Backend API Schemas

## Status

`proposed`. Draft backend contract for Admin Settings endpoints. This does not authorize backend
implementation until approved.

## Goal

Define the typed Go gateway API contract that powers Admin Settings while preserving the
Chat/Admin trust boundary and ADR-0015 capability contract.

## Architecture

The browser calls only the Go gateway. The gateway authenticates the operator, enforces CSRF and
per-route authorization, validates request bodies, writes audit events, and calls the Python worker
only for worker-owned data/source/runtime actions. The Python worker is never browser-reachable.

## Global API Rules

- All endpoints live under `/api/admin/settings/*`.
- Every endpoint requires an authenticated operator session.
- Every state-changing request requires CSRF protection.
- Every response includes `request_id`.
- Every mutation response includes `audit_event_id`.
- Secrets are write-only; responses return `configured: true/false`, never secret values.
- Unknown enum values fail validation.
- Unknown or free-form MCP/capability operations fail closed.
- Error responses state whether data changed.

## Shared Enums

```json
{
  "SettingState": [
    "locked_floor",
    "available",
    "blocked_by_posture",
    "needs_auth",
    "running",
    "failed",
    "stale"
  ],
  "RiskClass": [
    "local_read",
    "live_read",
    "draft",
    "outbound",
    "mutation",
    "destructive"
  ],
  "NetworkZone": ["strict", "trusted", "unknown"],
  "Surface": ["chat", "admin"],
  "Role": ["fse", "operator"]
}
```

## Shared Objects

### `AdminSettingControl`

```json
{
  "id": "storage.retention.days",
  "label": "Retention",
  "state": "available",
  "value": 90,
  "value_kind": "number",
  "disabled_reason": null,
  "risk_class": "mutation",
  "confirmation_required": true,
  "audit_event_name": "storage.retention_changed"
}
```

### `AdminJob`

```json
{
  "job_id": "job_01HZX",
  "kind": "source.sync",
  "state": "running",
  "label": "Salesforce historical import",
  "progress": {
    "current": 320,
    "total": 1284,
    "unit": "records"
  },
  "cancel_supported": true,
  "started_at": "2026-07-27T09:30:00Z",
  "finished_at": null,
  "log_ref": "log_01HZX"
}
```

### `AuditEvent`

```json
{
  "audit_event_id": "aud_01HZX",
  "timestamp": "2026-07-27T09:31:12Z",
  "actor": "operator",
  "operation": "source.sync_started",
  "target": "source.salesforce.history",
  "risk_class": "mutation",
  "result": "accepted",
  "sanitized_error": null
}
```

## Endpoint Groups

### Overview

`GET /api/admin/settings/overview`

Returns posture, source summary, storage summary, capability summary, runtime summary, security
summary, and work queue.

```json
{
  "request_id": "req_01",
  "posture": {
    "network_zone": "strict",
    "binding_mode": "localhost",
    "zero_egress": "verified",
    "admin_session_expires_at": "2026-07-27T10:00:00Z",
    "outbound_available": false,
    "last_self_check_at": "2026-07-27T09:20:00Z"
  },
  "summaries": {
    "sources": {"connected": 1, "disabled": 3, "failed_jobs": 0},
    "storage": {"corpus_chunks": 1284, "session_count": 42, "training_examples": 19},
    "capabilities": {"registry_loaded": true, "blocked_operations": 2},
    "runtime": {"ollama": "connected", "gateway": "healthy", "worker": "healthy"},
    "security": {"csrf": "enabled", "csp": "enforced", "admin_auth": "enabled"}
  },
  "work_queue": []
}
```

### Data Sources

- `GET /api/admin/settings/sources`
- `POST /api/admin/settings/sources/{source_id}/test`
- `POST /api/admin/settings/sources/{source_id}/sync`
- `PATCH /api/admin/settings/sources/{source_id}/policy`

`PATCH` mutates policy and must return an audit event id.

### Storage

- `GET /api/admin/settings/storage`
- `POST /api/admin/settings/storage/backup`
- `POST /api/admin/settings/storage/restore/preflight`
- `POST /api/admin/settings/storage/delete/preflight`
- `POST /api/admin/settings/storage/delete/confirm`

Delete confirmation requires a preflight id and object-name confirmation when undo is impossible.

### API and Access

- `GET /api/admin/settings/api-access`
- `PATCH /api/admin/settings/api-access/gateway`
- `PATCH /api/admin/settings/api-access/limits`
- `POST /api/admin/settings/api-access/secrets/{secret_id}/rotate`
- `POST /api/admin/settings/api-access/self-check`

LAN binding, TLS relaxation, route exposure, and secret rotation are high-risk Admin mutations.

### MCP Clients

- `GET /api/admin/settings/mcp-clients`
- `POST /api/admin/settings/mcp-clients/{client_id}/test`
- `PATCH /api/admin/settings/mcp-clients/{client_id}/policy`
- `PATCH /api/admin/settings/mcp-clients/{client_id}/operations/{operation_id}`

Operation enablement consumes the ADR-0015 operation registry shape:

```json
{
  "operation_id": "salesforce.case.read",
  "risk_class": "live_read",
  "allowed_surface": "admin",
  "required_role": "operator",
  "posture_gate": "trusted",
  "parameter_schema": {"type": "object", "required": ["case_id"]},
  "target_provenance": "server_validated_id",
  "confirmation_policy": "confirm_in_strict_or_unknown",
  "audit_event_name": "mcp.operation_invoked"
}
```

### Training

- `GET /api/admin/settings/training`
- `POST /api/admin/settings/training/readiness-check`
- `POST /api/admin/settings/training/runs/preflight`
- `POST /api/admin/settings/training/runs/confirm`
- `POST /api/admin/settings/training/model-promotion/preflight`
- `POST /api/admin/settings/training/model-promotion/confirm`

Training run and model promotion remain blocked until corpus and eval prerequisites pass.

### Infrastructure

- `GET /api/admin/settings/infrastructure`
- `POST /api/admin/settings/infrastructure/services/{service_id}/restart/preflight`
- `POST /api/admin/settings/infrastructure/services/{service_id}/restart/confirm`
- `PATCH /api/admin/settings/infrastructure/server-mode`
- `GET /api/admin/settings/infrastructure/logs/{log_ref}`

Service restart responses must state affected surfaces and degradation behavior.

### Audit

- `GET /api/admin/settings/audit?actor=&operation=&risk_class=&result=&from=&to=`
- `GET /api/admin/settings/audit/{audit_event_id}`

Audit records never include tokens or raw PII.

## Error Envelope

```json
{
  "request_id": "req_01",
  "error": {
    "code": "blocked_by_posture",
    "message": "Live Salesforce reads are disabled in strict zone.",
    "data_changed": false,
    "safe_next_action": "Switch to a trusted zone after network verification."
  }
}
```

## Backend Ownership

| Area | Gateway owns | Worker owns |
| :-- | :-- | :-- |
| Auth/session/CSRF | yes | no |
| Settings validation | yes | validates worker commands too |
| Audit event write | yes | emits worker result metadata |
| Source import/sync execution | orchestrates | yes |
| Storage inspection | session store | corpus/training store |
| MCP operation registry | yes | declares worker-backed operations |
| Training run | orchestrates | yes |
| Runtime service state | gateway state | worker/Ollama state |

## Verification Plan

- Contract tests for every endpoint with unauthenticated, expired, Chat-session, and operator
  session callers.
- CSRF tests for every mutation.
- JSON schema tests for enums and request validation.
- Secret redaction tests proving no endpoint returns token values.
- Operation-registry tests proving unknown/free-form operations fail closed.
- Audit tests proving every mutation returns an audit event id and logs sanitized data only.

## Not in This Plan

- React implementation.
- OAuth provider-specific setup.
- Training backend framework selection.

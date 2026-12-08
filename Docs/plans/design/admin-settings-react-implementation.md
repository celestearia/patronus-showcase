---
status: proposed
date: 2026-07-27
deciders: Project Lead
supersedes:
superseded-by:
---

# Admin Settings React Implementation Plan

## Status

`proposed`. This is the frontend implementation plan for the Admin Settings design. It is not
approved for coding until the Project Lead approves it.

## Goal

Build the Admin Settings React surface described in [admin-settings](admin-settings.md): a dense
operator control room for data sources, storage, APIs, MCP clients, training, infrastructure, and
audit.

## Architecture

The Admin Settings UI is one authenticated Admin area with a settings rail, persistent posture bar,
section detail pane, optional job/audit drawer, and phone sheet flow. The React layer consumes
typed Admin settings APIs and never self-authorizes; the Go gateway remains the enforcement point.

## Tech Stack

- React + Vite SPA, per project conventions.
- CSS variables from the accepted UI design system.
- Heroicons outline, inlined for offline use.
- No remote fonts, images, scripts, or telemetry.

## Global Constraints

- Admin controls never render before operator authentication.
- Chat must not be able to render or call Admin settings routes.
- Untrusted strings render as escaped text or validated structured fields.
- Every disabled control explains the blocker on hover/focus.
- Every mutating, outbound, destructive, posture-relaxing, or model-promoting action routes through
  preflight/confirmation and yields an audit event id.
- Surface tablets and phones need 44px minimum coarse-pointer targets.
- Responsive behavior follows the existing device fleet: 1440p laptop, constrained desktop,
  Surface landscape, Surface portrait, and phone.

## File Structure

When the React app exists, keep the settings surface split by responsibility:

| File / folder | Responsibility |
| :-- | :-- |
| `apps/web/src/admin/settings/SettingsApp.tsx` | Top-level route, auth gate, rail/detail layout. |
| `apps/web/src/admin/settings/settingsTypes.ts` | Frontend TypeScript mirrors of backend settings contracts. |
| `apps/web/src/admin/settings/settingsApi.ts` | Fetch wrappers for Admin settings endpoints. |
| `apps/web/src/admin/settings/PostureBar.tsx` | Persistent posture/status bar. |
| `apps/web/src/admin/settings/SettingsRail.tsx` | Settings navigation. |
| `apps/web/src/admin/settings/OverviewPanel.tsx` | Overview status board and work queue. |
| `apps/web/src/admin/settings/DataSourcesPanel.tsx` | Data source table and source jobs. |
| `apps/web/src/admin/settings/StoragePanel.tsx` | Corpus/session/training storage controls. |
| `apps/web/src/admin/settings/ApiAccessPanel.tsx` | Gateway, worker, Ollama, limits, API access controls. |
| `apps/web/src/admin/settings/McpClientsPanel.tsx` | MCP client registry and exposed operations. |
| `apps/web/src/admin/settings/TrainingPanel.tsx` | Training readiness, eval gate, runs, promotion. |
| `apps/web/src/admin/settings/InfrastructurePanel.tsx` | Service health, process controls, server mode, logs. |
| `apps/web/src/admin/settings/AuditLogPanel.tsx` | Cross-section audit ledger. |
| `apps/web/src/admin/settings/PreflightDrawer.tsx` | Long-running/risky action preflight. |
| `apps/web/src/admin/settings/ConfirmActionDialog.tsx` | Harmful action confirmation only. |
| `apps/web/src/admin/settings/DirtyStateFooter.tsx` | Save/reset/impact summary for editable sections. |
| `apps/web/src/admin/settings/__fixtures__/` | Static fixtures for healthy, blocked, failed, locked states. |
| `apps/web/src/admin/settings/__tests__/` | Component, interaction, a11y, and responsive tests. |

## Implementation Tasks

### Task 1: Typed Contracts and Fixtures

- Define frontend types for posture, settings sections, state classes, actions, jobs,
  confirmations, MCP operations, training runs, service health, and audit events.
- Add fixtures for every section in these states: healthy, blocked by posture, needs auth, failed,
  stale, and locked floor.
- Include malicious display strings in fixtures to prove escaped rendering.

Acceptance:

- TypeScript compilation catches unknown state classes and operation risk classes.
- Fixtures cover every section in [admin-settings](admin-settings.md).

### Task 2: Auth Gate and Page Frame

- Build the Admin-only settings route.
- Render no settings chrome until the operator session is authenticated.
- Add `SettingsRail`, `PostureBar`, and responsive frame behavior.
- On expired session, preserve the current section and disable mutations until re-auth.

Acceptance:

- Unauthenticated Admin route shows only the auth wall.
- Expired session keeps context but disables all mutating actions.
- Keyboard focus moves to the section heading after rail navigation.

### Task 3: Overview and Shared State Components

- Build Overview status bands: sources, storage, capability, runtime, security, work queue.
- Build reusable chips for `locked_floor`, `blocked_by_posture`, `needs_auth`, `running`,
  `failed`, and `stale`.
- Add reasoned disabled tooltip/focus description.

Acceptance:

- Every disabled fixture exposes a precise blocker.
- No state relies on color alone.

### Task 4: Settings Section Panels

- Implement the six required sections plus Audit Log.
- Use dense tables on desktop/tablet and keyed rows on phone.
- Keep detailed edits inside the owning section; overview actions only navigate, retry, or open
  logs/preflights.

Acceptance:

- All six requested control areas are reachable from the rail.
- Phone view shows one full-screen settings sheet at a time.

### Task 5: Dirty State, Preflight, Confirmation, and Audit Feedback

- Add dirty-state footer for ordinary editable settings.
- Add preflight drawer for jobs and risky actions.
- Add confirmation dialog only for destructive, outbound, mutating, posture-relaxing, and model
  promotion actions.
- After success, show audit event id/link.

Acceptance:

- No write/send/delete/posture-relaxing call fires before confirmation.
- Routine edits do not use modal confirmation.

### Task 6: Job and Log Drawers

- Build running/failed/succeeded job rows with retry/cancel/logs actions.
- Cancel appears only when the backend marks cancellation safe.
- Logs render redacted text and never display secrets or raw PII.

Acceptance:

- Job fixtures cover queued, running, succeeded, failed, cancelled, retrying, and needs-operator
  states.

### Task 7: Verification Harness

- Add component tests for all fixtures.
- Add interaction tests for save/reset/preflight/confirm/cancel/audit-link flows.
- Add security route tests proving Chat cannot render or invoke Admin settings controls.
- Add accessibility checks for nav, tables, dialogs/drawers, focus return, reduced motion, and
  disabled-control descriptions.
- Add responsive screenshots/tests at 1440p laptop, constrained desktop, Surface landscape,
  Surface portrait, and phone.

Acceptance:

- Tests prove no untrusted fixture string executes as HTML.
- Tests prove unknown/free-form MCP operations render as blocked.

## Not in This Plan

- Backend implementation of settings endpoints.
- OAuth provider setup.
- Training backend selection.

# Trust boundary — Chat ↔ Admin

**Status**: ACCEPTED (2026-07-26) — the boundary is ratified by
[ADR-0013](../design/architecture/two-surface-frontend.md); the mechanisms below are the
security design to build against, living.
**Relates to**: [ADR-0013 two-surface frontend](../design/architecture/two-surface-frontend.md) ·
[threat-model T3, D3](threat-model.md) · [ADR-0015 capability contract](../adr/0015-llm-capability-contract.md) ·
[ADR-0008 sessions](../adr/0008-dual-lifecycle-sessions.md)

ADR-0013 split the frontend into two surfaces. This document makes that split a **security
boundary** — the authn/authz, session, and request-integrity contract the gateway enforces —
so a compromised or prompt-injected Chat surface can never reach operator capability.

## 1. Why this is a security boundary, not a UI split

| | **Chat surface (FSE)** | **Admin surface (operator)** |
| :-- | :-- | :-- |
| Holds | ask + grounded answers + citations + email drafting | the **scraper** (live Salesforce tokens + PII), corpus/ingest control, guardrail + posture config, eval |
| Users | the field engineer | operator (you / Mika) |
| Blast radius | a bad answer | credential theft, PII exfiltration, corpus poisoning, config tampering |

The operator-accent chrome (design system) is a **cue, not a control**. The real boundary is
**server-side, in the Go gateway**.

## 2. Boundary model

- **Separate surfaces, separate origins.** Chat and Admin are served on distinct origins/ports so
  the browser same-origin policy isolates them; a Chat page cannot script the Admin origin.
- **The Go gateway is the single enforcement point.** All routes pass through it; the UI never
  self-authorizes.
- **Default-deny, per-route authorization.** Admin routes require an authenticated **operator**
  session; anything not on the explicit Chat allowlist is operator-only. A Chat (or absent)
  session hitting an Admin route → `403`, logged.
- **No shared credential.** The Chat surface never holds a token that authorizes Admin
  operations — separate sessions per surface, separate scopes.

## 3. Authentication

- **Every surface is authenticated, Chat included.** Amended 2026-10-04 by
  [ADR-0017](../adr/0017-identity-and-authentication.md). The earlier concession — *"Chat may be
  local-unauthenticated (single FSE on their own machine)"* — is **retired**: a named account is now
  required before any route, because an anonymous cookie cannot carry the audit identity §8 requires.
  Admin being authenticated remains a floor; Chat being authenticated is now one too.
- **Identity is a user record, not a session flag.** A `users` row holds the role; an `auth_sessions`
  row holds the bearer token's sha256 digest, the network it was opened from, and a clock expiry when
  one is set (production sets none — see the next bullet). Authorization resolves
  `role_name` → permissions on **every** request. Passcode elevation is deleted: two mechanisms
  answering "is this an operator?" is a duplicated fact, and the role is the durable one.
  `PATRONUS_ADMIN_PASSCODE` retains exactly one job — gating the first-run *claim* of an unclaimed
  instance.
- **Sessions are revocable.** `SameSite=Strict`, `HttpOnly`, no `MaxAge` so the cookie dies with the
  browser, and a server-side row so logout, suspension and deletion actually end a session. Chat and
  Admin remain distinct **scopes** on one identity
  ([ADR-0008](../adr/0008-dual-lifecycle-sessions.md)); the Admin route tree stays loopback-only
  because it hosts a real PTY.
- **A session is bounded by the network, not the clock.** Amended 2026-10-05. The earlier *absolute
  12 h expiry fixed at login and never slid* is **retired**. A session now ends when the gateway sees
  the machine on a different network (`pkg/netid` fingerprints the egress route's interface prefix,
  stored at sign-in and compared on every request), when it is revoked, or when the per-user cap of 16
  evicts it. The reason is operational: a twelve-hour clock signed an FSE out mid-job although nothing
  about their situation had changed, and the deadline carried no information about risk.
  **What this gives up, stated rather than discovered** — and it is given up deliberately, not as an
  oversight:
  - **A session on a machine that never changes network never expires on its own.** On an unattended
    laptop still at the same site this is strictly weaker than twelve hours. Physical possession of an
    unlocked machine was already outside this boundary (§2), and that is the only reason the trade is
    acceptable; it is not made acceptable by the network check.
  - **The network check is a convenience boundary, not a security boundary.** `192.168.1.0/24` is the
    commonest small-network prefix there is, so two customer sites can present the same one and a move
    between them is not detected. Nothing in this document may be made to rest on it.
  - **"Cannot tell" means "no change".** With no usable route the fingerprint is empty and the session
    is kept, because a dropped Wi-Fi signal must not sign anyone out. A session recorded before this
    feature existed has no network and is likewise never refused for a mismatch.
  - **Enforcement is a refusal, then a collection.** The lookup's `WHERE` clause refuses a session from
    another network immediately; the hourly sweeper deletes the row. A machine that leaves and returns
    before the sweep finds its session working again. Nothing enforces the rule in the sweeper, so a
    sweeper that stopped running is a hygiene failure, never an authentication one.
  - **It is not a replacement for an idle timeout, and none is claimed.** Reinstating a clock cap is one
    constant at one call site (`storage.NoTimeExpiry` → a duration); the mechanism and its tests are
    kept for exactly that reason.

## 4. Authorization enforcement (gateway)

- **Default-deny**: the gateway ships knowing only which routes Chat may call; everything else is
  operator-only. New routes are operator-only until explicitly allowlisted for Chat.
- The gateway validates the session's surface/role on **every** request — not once at login.
- **Capability operations** ([ADR-0015](../adr/0015-llm-capability-contract.md)) are Admin-mediated:
  the human-confirmation gate for outbound/mutating actions lives in the operator context.

## 5. CSRF & request integrity

- **Every state-changing Admin request** (run scraper, ingest, delete, edit config/posture) requires
  CSRF protection: `SameSite=Strict` cookies **plus** a CSRF token (or a custom-header scheme).
  Without it, an injected link the FSE clicks — or any malicious page — could trigger an Admin
  mutation from the operator's authenticated browser.
- Chat answer rendering must never produce a link that targets an Admin route. Entity links are
  built from **retrieval metadata, not model output** (cross-ref the content-security policy) — so
  the model cannot fabricate a link that hits the Admin surface.

## 6. The scraper & live Salesforce tokens (highest sensitivity)

The scraper is **Admin-only** and handles live Salesforce session tokens + customer PII. Carrying
over ADR-0013's "read-only-by-policy, never-persist-token":

- **Tokens live in memory for the session only** — never written to disk, never logged, never sent
  to the model, never exposed to the Chat surface.
- **Least privilege** — read-only Salesforce scope; no write/delete scope requested.
- **Live queries go through the capability contract** ([ADR-0015](../adr/0015-llm-capability-contract.md)):
  allowlisted typed operations, server-validated targets, registry-defined read-confirmation
  policy, and **enabled only on trusted network zones** (threat-model D3). Outbound/mutating
  operations remain human-confirmed floors.

## 7. Network-zone posture — what may relax, what may not

Per [threat-model D3](threat-model.md#d3--network-zone-posture), the posture is operator-configurable
by zone, but this boundary defines **immutable floors** the Admin UI must never let the operator
toggle off:

- **Floors (never relax):** **authenticated identity on every route** (added 2026-10-04, ADR-0017);
  Admin authentication required; per-route default-deny; CSRF on Admin mutations; tokens
  in-memory-only; human-confirm on outbound/mutating capability.
- **Relaxable by zone:** TLS requirement, session TTL strictness, whether the scraper/live queries
  are enabled at all, and read-enrichment auto-run vs. confirm.
- **Fail-safe:** boot in the strictest (untrusted) posture; relax only on positive confirmation of a
  trusted zone.

## 8. Failure modes

- Unknown / expired session → treated as unauthenticated → Admin routes `403` (fail closed).
- Gateway or auth unavailable → **Admin unavailable** (fail closed); Chat may still degrade to
  local-corpus answers.
- **Audit log** — Admin actions (scrape, ingest, delete, config change) are logged locally with
  who/what/when; the log never contains tokens or raw PII.

## 9. Status

Corrected 2026-10-04: four rows below read **To build** long after they shipped, which
[threat-model §Status](threat-model.md) already contradicted. A status table that disagrees with the
built system is worse than no table.

| Control | State |
| :-- | :-- |
| Two-surface split (design) | **Ratified** (ADR-0013) |
| Gateway per-route authz, default-deny | **Built** — `pkg/authz` + `pkg/api/authz_middleware.go`, golden route table pinned in `pkg/server/admin_route_table_test.go` |
| Admin routes refused off-loopback | **Built** — `pkg/server/admin_guard.go`, plus a Vite-edge denylist because a proxy defeats a `RemoteAddr` check |
| Admin authentication (even local) | **Built** — passcode elevation; **being replaced** by named accounts (ADR-0017) |
| Authenticated identity on every route, Chat included | **Planned** — [user-directory-and-authentication.md](../plans/design/user-directory-and-authentication.md) |
| User records + role assignment | **Planned** — same plan. Until it lands, an elevated session maps to `Admin` and every other session to `User` |
| Session revocation (logout / suspend / delete) | **Planned** — same plan. Today's cookie has no server-side record and **cannot be revoked** |
| CSRF on Admin mutations | **Partial** — `SameSite` + exact-match CORS allowlist + the loopback guard; **there is no CSRF token**, and ADR-0017 does not add one |
| Separate origins / sessions per surface | **Built** — separate origins in the CORS allowlist; one identity, two scopes |
| Scraper tokens in-memory-only, read-only scope | **Policy set** (ADR-0013); **to enforce** in the connector |
| Localhost binding by default (retire `0.0.0.0` prototype) | **To build** (threat-model T4) |

## Not in this document

Untrusted-content rendering, CSP, and exfiltration guards → the content-security policy (next).
Capability/action detail → [ADR-0015](../adr/0015-llm-capability-contract.md). The full posture
matrix → [threat-model D3](threat-model.md#d3--network-zone-posture).

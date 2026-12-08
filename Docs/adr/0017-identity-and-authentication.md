---
status: proposed
date: 2026-10-04
deciders: Project Lead
supersedes:
superseded-by:
---

# ADR-0017 — Identity and Authentication: Named Accounts Replace the Anonymous Cookie

## Status

`proposed` — awaiting sign-off. Supersedes Phase 1 of
[`../plans/design/patronus-sharing.md`](../plans/design/patronus-sharing.md) and resolves
its open question #1 (identity depth). Built by
[`../plans/design/user-directory-and-authentication.md`](../plans/design/user-directory-and-authentication.md).

## Context & Problem Statement

Patronus has no users. Identity is an anonymous per-browser cookie —
`patronus_local_session` → `lus_<hex>` — minted on demand in `pkg/api/local_session.go`,
whose own doc comment calls it *"a local/test harness identity cookie, not production
auth."* There is no server-side session record, so nothing can be revoked: `Revoke` exists
in `pkg/api/admin_auth.go` and has zero non-test callers. "Admin" is not a person but a
30-minute passcode **elevation flag** in an in-memory map, so a gateway restart silently
de-elevates every operator and a 256-session cap turns into an indistinguishable lockout.

The driving constraint is that **the authorization vocabulary is already real and the
subject is not**. `pkg/authz` defines 8 permissions and 2 roles, the `roles` table is
enforced per-route, and the Access section of the admin plane ships a card admitting the
gap out loud: *"there is no user directory yet… what is missing is the operator-to-role
mapping, which arrives with the identity layer."* Roles that cannot be attached to a
person are a vocabulary with no referent. Three permissions (`chat.use`,
`entity.disclose`, `settings.manage`) are granted to the `User` role and checked nowhere,
which under the no-overclaiming rule is a defect, not a gap.

This is keystone because it is foundational and expensive to reverse: it re-keys every
per-user table (a MAJOR schema change), it retires a recorded concession in the trust
boundary, and it puts the operator inside a threat model that currently states the
adversary is *content*, not the operator.

## Decision Drivers

- The `roles` machinery exists and is enforced, but nothing maps a person to a role.
- A cookie that cannot be revoked cannot carry audit identity — `Docs/design/go-gateway/contracts/README.md`
  already says so in as many words.
- Deployment intent on record is a **multi-user enterprise Linux server**
  ([ADR-0003](0003-service-topology.md) decision driver), and the dissent there explicitly
  accepted Go's cost "for the enterprise scaling path." This is that path arriving.
- An implementer (customer IT) must be able to point the login at their own SSO — Duo,
  Microsoft 365, Okta — without forking the gateway.
- Local and private stays the default. Identity must not require a cloud call.
- `Docs/conventions.md` Rule 9: no abstraction ahead of a second real implementation.
- Zero orphan rows. Per-user data must belong to a durable subject, not a cookie jar.

## Considered Options

1. **Named-account directory with a lightweight bind** — pick a name from a list, no
   secret. What `patronus-sharing.md` originally proposed.
2. **Local password accounts, SSO-pluggable** — real credentials in SQLite, a
   server-side session table, and a later OIDC mode for the implementer's IdP.
3. **Full enterprise auth now** — OIDC/SAML as the primary and only path.
4. **Keep the cookie; add a `users` table beside it** — bind `lus_<hex>` to a user row
   without re-keying the per-user tables.

## Decision

Chosen: **local password accounts, SSO-pluggable (option 2)**, with per-user data
**re-keyed to `user_id`** and the user's **role replacing passcode elevation**.

Option 1 fails the audit-identity driver outright: a login screen with no credential is
theater, and the trust boundary's "who acted" claims would be unbacked. Option 3 fails the
local-and-private driver — it makes a cloud IdP a hard dependency of opening the app, on a
product whose README promises no cloud call on any path — and it cannot be verified
without a tenant, so it could only ship as a `PLANNED` claim. Option 4 preserves the
wart it was meant to remove: data still belongs to a cookie jar, so the same person in a
second browser gets an empty workspace, and `fse_profiles` stays a user record in
everything but ownership.

Because the role now identifies the person, **passcode elevation is deleted rather than
layered**. With Chat authenticated, the elevation flag was the only thing the passcode
bought, and two mechanisms answering "is this an operator?" is the duplicate-fact defect
`admin-plane-information-architecture.md` rules against. `PATRONUS_ADMIN_PASSCODE` keeps
exactly one job: gating the first-run **claim** of an unclaimed instance.

**Rule 9 is honored by sequencing, not by a seam.** No `PATRONUS_AUTH_MODE` key, no
`user_identities` table and no `provider` column ships until OIDC is a real second
implementation. A config switch with one legal value is the abstraction the rule forbids.

## Consequences

- 🟢 Roles finally have a subject; `chat.use` and `entity.disclose` become enforceable
  for the first time, closing a documented overclaim.
- 🟢 Real revocation. A server-side `auth_sessions` row means logout, suspension and
  deletion actually end a session — the capability `Revoke` has promised and never had.
- 🟢 Zero orphans by construction: `ON DELETE CASCADE` from `users` reaches sessions,
  messages, archives, prefs and profiles, enforced by the schema rather than by Go.
- 🟢 The restart-de-elevates and 256-session-lockout failure modes are deleted, not fixed.
- 🟡 **Session lifetime is bounded by the network, not by a clock** (decided 2026-10-05, after this
  ADR's first draft specified an absolute 12 h expiry). A session ends when the gateway sees the
  machine on a different network — `pkg/netid` fingerprints the egress route's interface prefix, the
  value is stored at sign-in and compared in the session lookup's `WHERE` clause, and the hourly
  sweeper collects rows that no longer match. The driver was operational: a twelve-hour deadline signed
  an FSE out mid-job although nothing about their situation had changed, and the deadline carried no
  information about risk. **This is a net loss of strength against a stolen session and is recorded as
  one.** A machine that never changes network holds its session indefinitely, where twelve hours
  previously bounded it; `192.168.1.0/24` is common enough that two customer sites can look identical,
  so a move between them goes undetected; and an unreadable routing table is read as "no change", so
  the session survives having no network at all. It is a **convenience boundary, not a security
  boundary**, nothing in the trust model rests on it, and the residual risk is the one already accepted
  in `trust-boundary.md` §2 — physical possession of an unlocked machine. The mechanism for a clock cap
  is kept and still tested, so reinstating one is a single constant at a single call site
  (`storage.NoTimeExpiry` → a duration) rather than a feature to rebuild.
- 🔴 **A MAJOR schema change that purges existing threads, settings and profiles.** The
  Project Lead accepted this explicitly: the goal is no orphan sessions once the registry
  exists, and a backfill would invent an owner for rows that never had one.
- 🔴 The threat model changes shape. The operator enters it (credential theft, privilege
  escalation, lateral access between users' threads), so `threat-model.md` §1's "single
  trusted user… the adversary is *content*, not the operator" must be revised and a new
  threat row added.
- 🔴 `trust-boundary.md`'s concession that "Chat may be local-unauthenticated" is retired.
  That was a permission, not a floor, but it was load-bearing in three documents.
- 🔴 The operator terminal (`cmd/patronus-tui`) authenticates via `/nav/escalate` and must
  learn to log in; three of its tests pin the old path.
- ⚪ CSRF remains **partial** — SameSite, exact-match CORS and the loopback guard, with no
  token. `trust-boundary.md` lists a token as a floor still to build and this ADR does not
  close it. Saying otherwise would be an overclaim.
- ⚪ Phase 3 (OIDC) will break the zero-egress claim for the login path only. It must be
  opt-in, off by default, identity-only egress, and both `README.md` and threat-model D4
  need amending rather than a quiet exception.
- ⚪ Password hashing uses stdlib `crypto/pbkdf2` (HMAC-SHA256, 600k iterations) rather
  than argon2id, to hold the 5-direct-dependency line and to avoid a memory-hard
  allocation per login on a machine also running Ollama. Revisit if the deployment stops
  being single-machine.

## Notes & Links

- Related: [ADR-0003](0003-service-topology.md) (multi-user enterprise server as a driver),
  [ADR-0005](0005-storage-split-lancedb-sqlite.md) (the SQLite this re-keys),
  [ADR-0008](0008-dual-lifecycle-sessions.md) (session lifecycle this re-owns),
  [ADR-0015](0015-llm-capability-contract.md) (required-role on privileged ops).
- Security contracts amended: [`../security/trust-boundary.md`](../security/trust-boundary.md),
  [`../security/threat-model.md`](../security/threat-model.md),
  [`../security/inter-service-contract.md`](../security/inter-service-contract.md) §4.
- Build plan: [`../plans/design/user-directory-and-authentication.md`](../plans/design/user-directory-and-authentication.md)
- Validated by / pending: `PLANNED` at proposal. No implementation or readiness claim
  depends on this record until the build plan's evidence packet lands in `../evidence/`.

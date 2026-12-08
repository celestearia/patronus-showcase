---
status: approved
date: 2026-10-04
deciders: Project Lead
supersedes: plans/design/patronus-sharing.md (Phase 1 only)
superseded-by:
---

# User Directory & Authentication — build plan

## Status

`approved` by the Project Lead, 2026-10-04. Ratified as
[ADR-0017](../../adr/0017-identity-and-authentication.md). Supersedes **Phase 1 only** of
[patronus-sharing.md](patronus-sharing.md) and resolves its open question #1; Phases 2–4
of that document (the sharing hub itself) are untouched and remain `proposed`.

Evidence level at authoring: **PLANNED**. Nothing here may be cited as a readiness claim
until the closing packet lands in `../../evidence/`.

## Why

Patronus has no users. Identity is an anonymous per-browser cookie
(`patronus_local_session` → `lus_<hex>`, `pkg/api/local_session.go`) with no server-side
record, so nothing can be revoked — `Revoke` in `pkg/api/admin_auth.go` has zero non-test
callers. "Admin" is a 30-minute passcode elevation flag in an in-memory map, not a person.

Meanwhile the *authorization* side is real: `pkg/authz` defines 8 permissions and 2 roles
and the `roles` table is enforced per route. The Access section of the admin plane ships a
card saying what is missing out loud — *"there is no user directory yet… what is missing
is the operator-to-role mapping, which arrives with the identity layer"* — and
[admin-plane-information-architecture.md](../../design/ux/admin-plane-information-architecture.md)
records the same hole. Three permissions (`chat.use`, `entity.disclose`,
`settings.manage`) are granted to `User` and checked nowhere, which the no-overclaiming
rule makes a defect rather than a gap.

**Outcome:** real user records; an auth screen gating the whole app; roles attached to
people; per-user data owned by `user_id`; real revocation; and a seam an implementer can
point at their own SSO.

## Ratified decisions

| # | Decision |
| :-- | :-- |
| 1 | The auth screen gates the **whole app, Chat included** — superseding the concession in [trust-boundary.md](../../security/trust-boundary.md) §"Admin auth is mandatory, even locally". |
| 2 | Per-user data is **re-keyed to `user_id`**; cookie-keyed rows are **purged, not backfilled**. Operator config and the corpus are untouched. |
| 3 | A user's **role replaces passcode elevation**. `PATRONUS_ADMIN_PASSCODE` keeps one job: gating the first-run *claim*. |
| 4 | **Phases 1–2 are local password auth only.** OIDC is Phase 3. |
| 5 | The first admin comes from a **first-run claim screen** gated by the existing passcode. |

### Explicitly out of scope

- **No `PATRONUS_AUTH_MODE`, no `user_identities` table, no `provider` column** until
  OIDC is a real second implementation. A switch with one legal value is the
  abstraction-ahead-of-a-second-implementation that `conventions.md` Rule 9 forbids.
- **No CSRF token.** [threat-model.md](../../security/threat-model.md) already records
  CSRF as *partial* and [trust-boundary.md](../../security/trust-boundary.md) lists a
  token as a floor still to build. This plan keeps the existing compensating controls
  (SameSite, exact-match CORS allowlist, loopback admin guard) and **must not claim the
  floor is met**.
- **No password reset, no email verification, no invites.** Admin-set passwords only.
- **No per-request `last_seen_at` write.** Set at login only: a read-path write on a
  `SetMaxOpenConns(1)` database serializes every request behind a write lock.

## Measured corrections to the first reading

Each of these was wrong in the initial design pass and each one changed the plan. All
verified directly in source, not inferred.

| # | What was assumed | What is actually true |
| :-- | :-- | :-- |
| 1 | `PRAGMA foreign_keys` is off | **On, deliberately**, in the DSN (`pkg/storage/chat_sessions.go` `storeDSN`) with a measured rationale: *"PER-CONNECTION, and it defaults to OFF (measured)… In the DSN it cannot lapse."* Existing CASCADEs are live. |
| 2 | Rebuild a table via `ALTER TABLE … RENAME` | **Would silently break the FK graph.** Since SQLite 3.25 a rename rewrites `REFERENCES chat_sessions(session_id)` inside `chat_messages` and `chat_archives`; and `PRAGMA foreign_keys` is a documented **no-op inside a transaction**, so the usual escape hatch is unavailable in the one-`BeginTx` idiom. |
| 3 | Add `user_id TEXT NOT NULL DEFAULT ''` with an FK | **Illegal.** SQLite requires a NULL default for an added `REFERENCES` column, and `NOT NULL` forbids one — so this route would have left `chat_sessions` the one orphan-prone table, defeating the purpose. |
| 4 | The rate limiter protects the gateway | **It guards exactly one path** — `rateLimitedPath = "/api/chat"` (`pkg/httpx/limiter.go`). Login would be an unthrottled guessing oracle at ~200 ms KDF CPU per attempt. Worse, `sessionKey`'s `RemoteAddr` fallback **includes the ephemeral port**, so a new connection gets a fresh bucket and the IP fallback never throttles. |
| 5 | The observability allowlist blocks PII in `actor` | **It does not.** `enumShape` is `^[A-Za-z0-9/][A-Za-z0-9_.:@/+-]{0,95}$` and `KindID` checks only that, so `obs.ID("actor", "a.person@example.com")` is **logged**. The allowlist is not a net; only call-site discipline is. |
| 6 | TEXT timestamps are safe to range-query | **`pkg/storage/chat_archive.go` already carries the bug.** It compares `updated_at < ?` against `formatSQLiteTime` (RFC3339Nano), which trims trailing fractional zeros — so `…T00:00:00Z` byte-sorts *after* `…T00:00:00.5Z`. Cosmetic for retention; an **authentication bypass** for session expiry. |

Plus a scope miss: **`cmd/patronus-tui` authenticates via `/nav/escalate`**
(`pkg/tui/client.go`, pinned by `pkg/tui/client_test.go`). Deleting elevation strands the
operator terminal, so it gains a `Login` method in the same slice.

## Phase 1 — Identity replaces elevation

One indivisible slice: an auth model cannot be half-replaced.

### The flow

```mermaid
flowchart TD
    A[Browser loads the app] --> B[AuthGate: GET /api/v1/auth/session]
    B --> C{authenticated?}
    C -- yes --> D[Render the app, Chat or Admin by role]
    C -- no --> E{any user exists?}
    E -- no --> F[ClaimScreen: passcode + email + name + password]
    E -- yes --> G[LoginScreen: email + password]
    F --> H[POST /api/v1/auth/claim]
    G --> I[POST /api/v1/auth/login]
    H --> J[INSERT ... WHERE NOT EXISTS: first Admin wins]
    I --> K[Verify PBKDF2, then check status]
    J --> L[Mint token, insert auth_sessions row, set cookie]
    K --> L
    L --> D
    D --> M[RequireUser resolves cookie to user on every request]
    M --> N{route needs a permission?}
    N -- yes --> O[RequirePermission: role to permissions, 403 on deny]
    N -- no --> P[Handler runs with user_id in context]
    O --> P
```

### 1a. Migration v8 — `pkg/storage/chat_sessions.go`

Follows `migrateV3ControlPlane`: a count-guard on `schema_migrations` **before**
`BeginTx`, a `statements := []string{…}` slice whose last entry stamps its own version,
one transaction with `defer tx.Rollback()`. **Chained from the tail of `migrate()`**, never
nested — the existing comment there records the bug where nesting silently skipped a
migration on every pre-existing database.

New tables:

```sql
CREATE TABLE IF NOT EXISTS users (
    user_id       TEXT PRIMARY KEY,               -- usr_ + hex(16); opaque, non-enumerable
    email         TEXT NOT NULL,                  -- as typed; display only, never in a WHERE
    email_folded  TEXT NOT NULL,                  -- strings.ToLower(TrimSpace(email))
    display_name  TEXT NOT NULL,
    role_name     TEXT NOT NULL REFERENCES roles(name) ON DELETE RESTRICT,
    password_hash TEXT NOT NULL,                  -- no default: a forgotten bind must fail loudly
    status        TEXT NOT NULL DEFAULT 'active', -- active | suspended; NOT a CHECK, per house rule
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    last_login_at TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS users_email_folded ON users(email_folded);
CREATE INDEX IF NOT EXISTS idx_users_role ON users(role_name);

CREATE TABLE IF NOT EXISTS auth_sessions (
    token_sha256 TEXT PRIMARY KEY,                -- hex sha256 of the bearer token; raw never stored
    user_id      TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    expires_at   INTEGER NOT NULL,                -- unix NANOS, deliberately not TEXT: correction 6
                                                 -- ZERO means "no clock expiry", which is what
                                                 -- production stores; see the session-mechanics note
    network_id   TEXT NOT NULL DEFAULT '',       -- added in v11; '' means "was not determinable"
    created_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_user ON auth_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires ON auth_sessions(expires_at);
```

Three field choices that need their rationale in the source comment, or someone will
"fix" them back:

- **`email_folded` + UNIQUE index, not `COLLATE NOCASE`.** SQLite's `NOCASE` folds ASCII
  A–Z only, so `Ärger@x.de` and `ärger@x.de` would become two accounts for one human. Use
  Go's Unicode-aware `strings.ToLower` — **case mapping, not `cases.Fold`**, which maps
  ß→ss and would merge two real mailboxes. Do not strip Gmail dots or `+tags`: that is
  provider policy, and guessing it merges real mailboxes.
- **`password_hash` has no default, and empty string is not a sentinel.** A `''` sentinel
  fails *open* if any one guard is missed, and with `NOT NULL DEFAULT ''` an INSERT that
  forgets the hash succeeds and creates a passwordless account. There is no "no local
  password" state in this slice; Phase 3 adds a table, not a sentinel.
- **`expires_at INTEGER`** deviates from the all-TEXT timestamp convention on purpose.
  That convention is for human-readable stamps that are never range-queried; this column
  exists only to be range-queried, and correction 6 proves RFC3339Nano byte-order is not
  chronological order.

`role_name` carries a real FK because "block deleting a role users still hold" is a
cross-row invariant, and this repo has already written down that those belong in the
database (see the `corpora` partial-unique-index rationale in the same file). A Go-level
`SELECT COUNT` then `DELETE` is a TOCTOU that `MaxOpenConns(1)` narrows but does not
close. The failure mode of a dangling `role_name` is severe and silent: `Can` → `GetRole`
→ not-found → `false`, so the user is 403'd out of *every* route including chat, with logs
saying only "permission denied". Add `ErrRoleInUse` and `isForeignKeyViolation` beside the
existing `isUniqueViolation` in `pkg/storage/roles.go` so the FK enforces and Go explains;
map to **409** in `pkg/api/admin_roles.go`.

Purge and re-key, same transaction, order load-bearing:

| # | Statement | Why here |
| :-- | :-- | :-- |
| 1–6 | create `users`, `auth_sessions`, their indexes | `users` must exist before anything `REFERENCES` it |
| 7–8 | `DELETE FROM chat_archives`, then `chat_messages` | children first, so v8's effect is independent of the FK pragma's state |
| 9 | `DROP INDEX IF EXISTS idx_chat_sessions_local_user_updated` | redundant (step 10 takes it) but kept so a reader need not know that |
| 10–11 | `DROP TABLE` then `CREATE TABLE chat_sessions` **under the same name** | SQLite resolves FK parents by name at prepare time, so the children's clauses survive; sidesteps corrections 2 and 3 entirely |
| 12 | `CREATE INDEX idx_chat_sessions_user_updated ON chat_sessions(user_id, updated_at DESC)` | replaces the cookie-keyed index |
| 13–16 | `DROP` + `CREATE` `user_settings`, `fse_profiles` with `user_id TEXT PRIMARY KEY REFERENCES users ON DELETE CASCADE` | SQLite cannot change a PK in place |
| 17 | `INSERT OR IGNORE INTO schema_migrations … VALUES (8, …)` | last statement of the same transaction |

- **Five tables are purged; three are re-keyed.** `chat_messages` and `chat_archives`
  reach the user through `chat_sessions.session_id`; a `user_id` there would be redundant
  denormalization.
- **Statement 11 must restate `chat_sessions` in full**, including v2's `compressed`,
  `compressed_at` and `restore_notice`. That is the one real cost of this approach, and it
  is why the fresh-vs-upgraded schema comparison below is **mandatory, not optional**.
- Statements 11/14/16 are bare `CREATE TABLE` with no `IF NOT EXISTS`: each follows its
  own `DROP`, so if the table exists somebody has been in the database by hand and the
  migration should stop loudly rather than reuse an unknown shape.
- **Left intact:** `roles`, `instance_settings`, `corpora`, `source_activations`,
  `storage_paths`. The LanceDB corpus, exported snapshot, table containers and taxonomy
  live outside this database and are not touched at all.
- **Every statement goes through `tx.ExecContext`.** With `SetMaxOpenConns(1)` a stray
  `store.db.QueryRowContext` between `BeginTx` and `Commit` waits forever for the
  connection the transaction holds — a boot hang with no log line. That is why every
  existing `migrateVN` does its version check before `BeginTx`.
- Because statement 17 is the last statement of the same transaction, "stamped" and
  "actually applied" are one fact: a half-migrated database that reports itself migrated
  cannot exist.

**The payoff:** deleting a user cascades to sessions → messages → archives, plus prefs,
profile and auth sessions. No orphans anywhere, enforced by the schema rather than by Go.

Per `conventions.md` §5.1 this is a **MAJOR** version bump (breaking schema change).

### 1b. Backend

| File | Work |
| :-- | :-- |
| `pkg/auth/password.go` *(new)* | Stdlib `crypto/pbkdf2` (present in go1.27), HMAC-SHA256, 600k iterations, 16-byte per-call salt, 32-byte key. Self-describing PHC-style hash `$pbkdf2-sha256$i=600000$<b64 salt>$<b64 key>` so the iteration count can move without locking out existing users; verify with the **stored** `i`, re-hash on login when below current. Parse strictly: 5 fields, exact algorithm label, `i` bounded to [100k, 10M] (a hostile row must not set 1, nor 10⁹ for a one-request DoS), exact salt/key lengths. Any deviation is `false` — **never** "no password set". `subtle.ConstantTimeCompare`. |
| `pkg/storage/users.go` *(new)* | CRUD, `CountUsers`, `FindByFoldedEmail`. `ErrUserExists` as a typed sentinel over the UNIQUE index, never raw constraint text. |
| `pkg/storage/auth_sessions.go` *(new)* | Create / lookup / delete / delete-for-user / prune. `maxSessionsPerUser = 16`, evicting **oldest** in SQL inside the login transaction — this is where the bounded-resource guarantee `maxElevatedSessions` provided has to go, or it is lost. |
| `pkg/api/auth.go` *(new)* | `login`, `logout`, `session`, `claim`. `MaxBytesReader(4<<10)` + `DisallowUnknownFields` — the latter specifically so no future field lets a client set its own role. |
| `pkg/api/auth_session.go` *(new)* | Token mint, `AuthGate.RequireUser`, context accessor. |
| `pkg/api/authz_middleware.go` | **Delete** `sessionRole`, `elevationWouldGrant`, `DenialElevationRequired`, the `auth` field. `NewPermissionResolver` loses a parameter; `Can`'s second argument becomes `roleName string`. Rewrite the package doc, which currently promises `sessionRole` is the seam. |
| `pkg/api/admin_auth.go` | Strip to `ClaimPasscode` — keep `passcodeHash`, `enabled`, `Enabled()`, `verify()`. **Delete** `Escalate`, `IsElevated`, `ElevationExpiresIn`, `Revoke`, `pruneLocked`, `adminElevationTTL`, `maxElevatedSessions` and the map, which also deletes the restart-de-elevates and 256-session-lockout failure modes. |
| `pkg/api/admin_nav.go` | Delete `HandleEscalate`. Rewrite `HandleLauncher` to derive `is_admin` from the role, or delete it — its whole payload is elevation state. |
| `pkg/api/local_session.go` | Delete the identity minting. **Keep and rename** the cookie-policy block → `ConfigureAuthCookie`, but give it a per-gateway field instead of mutable package globals, as `pkg/api/admin_cleaner.go` chose for the same bug class. `LocalSessionCookieName` survives only so login can clear the stale cookie. |
| `pkg/api/health.go`, `pkg/api/index.go` | **Both currently mint a session cookie as a side effect** — a monitoring probe creates identity. Stop touching auth; stop publishing `local_user_session_id`. |
| `pkg/httpx/limiter.go` | **Extend the limiter to `/api/v1/auth/login` and `/claim`** — mandatory per correction 4. Fix `sessionKey` to strip the port from the `RemoteAddr` fallback, or it never throttles an anonymous caller. Second hardcoded copy of the cookie name lives here too. |
| `pkg/api/admin_users.go` *(new)* | Directory CRUD + role assignment under `PermRolesManage`. **In this phase**, so the instance is not left holding one user with no way to add a second. |
| `pkg/server/sweeper.go` | Add `PruneExpiredAuthSessions` to the **existing** boot+hourly sweep; no second ticker. Rename `runChatSweep`→`runSweep`, `chatSweepInterval`→`sweepInterval`; factor the body so a test calls it directly rather than sleeping. |
| `pkg/obs/allowlist.go` | Tighten `KindID` from "enum-shaped" to a positive id shape, so an email becomes *impossible* to log as an actor (correction 5). Note this rejects the existing `session_fallback_…` / `lus_fallback_…` counter ids — another reason to drop those fallbacks. Fix the now-false `session_id` comment. Add `auth.login` / `auth.logout` / `auth.claim` action tokens. |
| `pkg/tui/client.go`, `cmd/patronus-tui/main.go` | `Escalate` → `Login(ctx, email, password)`, keeping the three-way `ErrAdminDisabled` / `ErrWrongPasscode` / `ErrUnreachable` UX shape. |
| `pkg/config/instance.go` | `AdminPasscode`'s locked-floor description documents a mechanism that no longer exists. |
| `pkg/server/server.go` | New public `/api/v1/auth/*` tier; `RequireUser` in the composition loop; an `authSessionReader` typed-nil-safe adapter beside `roleReader`; cookie-policy rename. |

**Session mechanics.**

- **Token:** 32 bytes `crypto/rand`, hex, `pas_` prefix, shape-checked before it becomes a
  DB query. **No counter fallback.** Every other id in this codebase has one because those
  ids are *names*, where collision is the only risk; this is a credential, and a
  predictable token is a total authentication bypass — a failed CSPRNG must refuse to
  issue rather than issue weak. `newUserID` drops its fallback too, since
  `usr_fallback_…` breaks the id shape the allowlist tightening depends on.
- ~~**Absolute 12 h expiry, fixed at login, never slid.**~~ **SUPERSEDED 2026-10-05 by a
  network-change check**, at the Project Lead's instruction: *"user session expires only when change
  of network is detected, otherwise session is conserved."* The stated cost of the 12 h rule — an
  operator cut off mid-PTY at hour 12 — was judged the wrong trade for a field engineer mid-job, and
  `expires_in_seconds` was never going to make an arbitrary deadline less arbitrary. What ships:
  `pkg/netid` fingerprints the network behind the machine's egress route (a UDP connect to TEST-NET-1,
  which sends no packet but makes the kernel pick a source address — the naive "hash every interface"
  version flapped on VM bridges and rotating IPv6 privacy addresses, measured); `CreateAuthSession`
  stores it; the lookup refuses a session whose stored network differs from the current one; the hourly
  sweeper collects the row. `Lifetime: NoTimeExpiry` is what production passes, and the clock mechanism
  is kept and tested so reinstating a cap is one constant.
  **Three limits, all load-bearing on how this must be described:** it is a *convenience* boundary, not
  a security one (two sites on `192.168.1.0/24` are indistinguishable); a machine that never moves holds
  its session indefinitely, which is weaker than the 12 h it replaced; and "cannot tell" means "no
  change", so a dropped Wi-Fi signal keeps the session rather than ending it. Recorded in
  `trust-boundary.md`, threat-model T8 and ADR-0017's consequences rather than left to be found.
- **Cookie:** `SameSite=Strict` unconditionally (Lax is right for a workspace id, not for
  a cookie authorizing a PTY), `HttpOnly`, `Secure` from the network zone as today, and
  **no `MaxAge`** so it dies with the browser — the server-side `expires_at` is the
  authority.
- **Fixation:** mint fresh on every login; delete the presented token's row in the same
  transaction (otherwise logging in as B while holding A's session leaves A alive in a
  browser that now looks like B); and actively clear the stale `patronus_local_session`
  with `MaxAge: -1`.
- **One query, one zero value.** `LookupAuthSession(ctx, token, now, networkID)` is a single JOIN
  with `(expires_at = 0 OR expires_at > ?) AND u.status = 'active'` and the three-clause network
  comparison (`network_id = '' OR ? = '' OR network_id = ?` — two of those clauses exist so that an
  unrecorded network on either side means "nothing to compare" rather than a refusal; collapsing them
  into one equality logs out every pre-existing session and every request made while the routing table
  is unreadable). It returns the zero value and a nil error
  for *every* flavour of no — unknown, malformed, expired, deleted, suspended — because
  they are all conditions in one WHERE, so there is no branch to time or log differently.
  A two-query version has a window where the user vanishes between queries and yields a
  blank `RoleName`, which anyone "defaulting" to `RoleUser` turns into chat access for a
  deleted user. `now` is a parameter so the expiry boundary is testable without sleeping.
- **Logout is the one deliberate exception to indistinguishability:** idempotent, always
  2xx, never 401 — otherwise the sign-out button errors after an expiry.
- **`SuspendUser` deletes the user's sessions in the same transaction**, or suspension is
  advisory only.

**Login must not leak account existence.** Unknown-email and wrong-password both return
`401 {"ok":false,"error":"Invalid email or password","code":"invalid_credentials"}` with no
`Set-Cookie`, identical audit (`denied` / `invalid_credentials`, **no actor**), and the
unknown-email path verifies against a package-level dummy hash so it spends the same 600k
iterations — returning early is a ~1000× timing oracle. The `status` check happens **after**
the KDF, not in the lookup's WHERE, or a suspended account answers at unknown-email speed
and leaks both facts. Honest limit: this equalizes the **dominant** timing term, not every
term. The index hit-vs-miss and `strings.ToLower` still differ by microseconds, orders of
magnitude below network jitter. Say "dominant timing term equalized", never "constant time".

**Claim** wins the one-admin race in SQL, not Go:
`INSERT … SELECT … WHERE NOT EXISTS (SELECT 1 FROM users)`, `RowsAffected() == 0` → 409.
`MaxOpenConns(1)` makes a Go-level check very hard to *fail* today, which is exactly why
it must be written correctly — the day the pool grows it becomes a live double-admin bug
with no test to catch it. Refuse when `AdminPasscode == ""` (403, same body shape the
TUI's `ErrAdminDisabled` maps), and mint a session on success so claiming logs you in.

**The re-seam.** `RequireUser` is middleware setting a context value, composed **outside**
`RequirePermission`:

```go
mux.HandleFunc(route.pattern(), gate.RequireUser(resolver.RequirePermission(route.Perm, route.Handler)))
```

One DB round-trip per request (the handler needs `user_id` for its own queries anyway —
the pattern `local_session.go` already established); session-scoped routes get identity
without inventing a no-op permission; and 401 stays distinguishable from 403, which the UI
needs for "show the login screen" versus "ask your admin". `DenialElevationRequired` is
deleted because with role-based auth the answer to "would re-authenticating help?" is
always no. `RequirePermission` **must deny when the context value is absent** — that is a
wiring bug, and treating it as `RoleUser` would grant chat to an anonymous caller with
every structural test still green.

**Route tiers.** None of the four auth routes may sit under `/api/v1/admin/`, or
`pkg/server/admin_guard.go` 403s them off-loopback and breaks `make SERVE-LAN`.

| Route | Tier | Session required |
| :-- | :-- | :-- |
| `POST /api/v1/auth/claim` | public | no — refuses once any user exists |
| `POST /api/v1/auth/login` | public | no |
| `POST /api/v1/auth/logout` | public | no — idempotent, must not 401 |
| `GET /api/v1/auth/session` | public, authenticated *inside* | no — returns `{authenticated, claimed, user?, expires_in_seconds?}` so the gate can choose login versus claim; a 401 is a worse answer than a 200 saying "not logged in" |

Everything else is retiered: all `/api/v1/admin/*` → `RequireUser` + `RequirePermission`;
`/api/v1/user/*` → `RequireUser`, with the four `EnsureLocalUserSession` calls in
`user_settings.go` becoming `UserFromContext`; all `/api/chat*` plus `/api/asset` and
`/api/document` → `RequireUser`, since otherwise an unauthenticated caller still reads
corpus documents by guessing a doc id. `/healthz` stays public for liveness but stops
minting a cookie.

**Honesty fix, same slice.** `chat.use` and `entity.disclose` are granted to the `User`
role in `pkg/authz/authz.go` and enforced nowhere — a documented claim with no
implementation. This is the first slice in which they *can* be real: wrap the chat and
entity routes in `RequirePermission` as well as `RequireUser`.

### 1c. Frontend

**Gate at `apps/web/src/main.tsx`, not inside `App()`.** `App()` has five mount effects
that fire before its single `return` — `/healthz`, user settings, the admin launcher, the
session list, and a `POST /api/chat/sessions` that *creates a row*. An early return inside
`App` would run all of that for an unauthenticated visitor.

| File | Work |
| :-- | :-- |
| `AuthGate.tsx` *(new)* | Calls `GET /api/v1/auth/session`; renders `LoginScreen`, `ClaimScreen` or `<App/>`; owns the 401 → back-to-login transition. |
| `LoginScreen.tsx`, `ClaimScreen.tsx` *(new)* | Copy the form idiom from `AdminEscalationModal.tsx`: `settings-label` / `settings-input` / `settings-hint` / `settings-note-error` with `role="alert"` / `settings-save`, `aria-invalid`, `aria-describedby`, disabled-until-valid submit, a `"Signing in…"` busy label. Error text replaces the hint; never both. |
| `surfaces.ts` | Delete `escalating`, `escalated`, `elevationExpired`, `cancelEscalation`; the reducer shrinks to the Chat/Admin switch. |
| `AdminEscalationModal.tsx` | **Deleted**, with its test. |
| `api.ts` | Delete `adminFetch`'s `elevation_required` branch and the `onElevationLost` listener set; a 401 now means return to login. Fix `writeRole` to route through `adminFetch` like every other admin write — do not copy that gap into user CRUD. |
| `App.tsx` | Drop the elevation timer and the escalation branch; re-key the `localStorage` namespace off the user id rather than `health.local_user_session_id`. Add no new display code — the file's own header declares it closed to it. |
| `styles.css` | A new `.auth-*` block with a banner comment. The screen renders outside `.app-shell`, so it needs its own `var(--bg)` ground. |

Design-system constraints that specifically bite here — the detector hook runs after every
UI edit and every finding must be fixed or classified aloud, never silenced inline:

- **`input` is not in the global `:focus-visible` rule** (it covers `button, textarea,
  .inline-entity`), so auth inputs need their own
  `outline: 2px solid var(--accent-text); outline-offset: 2px`.
- 44 px coarse targets are **opt-in per class** and have shipped missed before.
- `prefers-reduced-motion` → `animation: none`; `prefers-reduced-transparency` → solid
  `var(--bg)` + `backdrop-filter: none`.
- **`--fs-*` and `--fw-*` tokens do not exist** despite being documented in
  [typography.md](../../design/ui/typography.md). Copy literal values from the nearest
  `.settings-*` sibling (12 px label, 13 px body, 14 px input, 600 weight).
- A reveal animation must enhance an already-visible default, never gate visibility on an
  animation completing.

## Phase 2 — The directory surface

Lands in the admin plane's **Access** section, which already asks the right question
("Who can do what?").

1. Extend `AccountsSection` with the user list and create / edit / suspend / delete plus a
   role select. **Delete the "Assigning people" placeholder card and the test pinning its
   sentence** — leaving it is an overclaim in reverse.
2. This is the codebase's **first `.admin-table`**.
   [components.md](../../design/ui/components.md) specifies it (scoped headers, uppercase
   micro labels, tabular figures, right-aligned numerics, status chips, per-row actions,
   horizontal scroll under 720 px) but no such class exists. Build from `.canvas-table`:
   an `overflow-x: auto` wrapper with `role="region"` and `tabIndex={0}`,
   `<th scope="col">`, sticky header, zebra rows.
3. Refuse deleting the last Admin; surface `ErrRoleInUse` as a real message.
4. **Kill the second source of truth.** `COLLEAGUES` in `apps/web/src/patronus.ts` is a
   hardcoded 5-person demo fixture rendered live by `SharePopover`, whose own comment says
   *"in the real build this comes from `GET /api/users`"*. Point it at a non-admin listing
   (display name + role, no emails) and delete the fixture.
5. Update [admin-plane-information-architecture.md](../../design/ux/admin-plane-information-architecture.md):
   "nothing maps a person to a role yet" stops being true.

## Phase 3 — SSO (not built by this plan)

Duo SSO, Microsoft 365 / Entra ID, Okta and Google Workspace are **all OIDC**, so this is
one relying-party plus per-provider presets, not four connectors. Add `coreos/go-oidc` and
`golang.org/x/oauth2`, introduce `PATRONUS_AUTH_MODE` now that a second mode genuinely
exists, match the IdP's verified email to `users.email_folded`, and make provisioning
policy explicit (match-only versus auto-create). Two risks carried forward:

- **`SameSite=Strict` blocks the OIDC callback**, which arrives as a cross-site top-level
  navigation. The flow needs its own short-lived `Lax` state cookie.
- **It breaks the zero-egress claim.** `README.md` says "100% on-device… there is no cloud
  call on any path" and [threat-model.md](../../security/threat-model.md) ratifies
  *verifiable zero-egress* (D4) with CSP `connect-src 'self'`. SSO must be opt-in and off
  by default, the egress is identity-only, and both the README and D4 need amending — not
  a quiet exception.

## Documents this change must amend

`conventions.md` §1.1 is a Build-Entry Gate: trust boundaries are recorded **before** code.

| Document | Amendment |
| :-- | :-- |
| [patronus-sharing.md](patronus-sharing.md) | Phase 1 superseded; open question #1 resolved. Its audit section is also stale — it claims `chat_messages` has "no insert/read path", which is false since `AppendMessage`/`ListRecentMessages` went live. |
| [trust-boundary.md](../../security/trust-boundary.md) | The "Chat may be local-unauthenticated" concession is retired; the Status table is already drifted against the threat model and should be fixed in the same pass. |
| [threat-model.md](../../security/threat-model.md) | Revise §1 "single trusted user… the adversary is *content*, not the operator"; add a threat row for account compromise / privilege escalation / credential brute force. Note [mathematical-gateway-architecture.md](../infra/mathematical-gateway-architecture.md) justifies light rate limiting by "the current single-user deployment". |
| [go-gateway contracts](../../design/go-gateway/contracts/README.md) | Retire §Local Test Session Cookie, written as a placeholder "before production auth exists"; add the auth routes. |
| [server-side-session-persistence.md](../infra/server-side-session-persistence.md) | Every signature, index and "never cross-user" rule is written against `local_user_session_id`; re-key. |
| [user_settings_and_admin_navigation.md](user_settings_and_admin_navigation.md) | The profile sheet becomes a view of the directory, not its own store; its "Admin Passcode / OAuth Escalation" model is withdrawn. |
| [admin-plane-information-architecture.md](../../design/ux/admin-plane-information-architecture.md) | The Access section's "Assigning people" statement becomes a surface. |
| `README.md` (repo root) | Multi-user; the operator surface is no longer passcode-elevated. |

**Flag, do not send:**
[sf-external-client-app-request.md](../security/sf-external-client-app-request.md)
describes Patronus to Salesforce as "a local, **single-user** field-service assistant" and
is marked *ready to send*. Sending it after this lands would misrepresent the integration.

Two pre-existing doc defects worth raising rather than inheriting: there is **no
plan/design template** in [`../../templates/`](../../templates/README.md) although
`Docs/README.md` mandates starting from one, and `conventions.md` cites "§3" for doc
discipline where the taxonomy is now §4.

## Verification — the dunk

The standard: assume it is wrong, and treat a first-try green run as **suspect**. Gates:
`make go-test` (`go test -race ./...`), `make go-vet`, `make web-test`,
`make web-test-shuffle`, `make check`, `make web-build` for `tsc`.

### Migration — the destructive part, tested hardest

1. **Against a seeded v7 database** — the path every existing database takes. Build v1–v7
   from a pinned DDL copy, stamp 1–7, reopen so `migrate()` runs only v8. Seed all five
   per-user tables **plus** a custom role, `instance_settings`, a corpus with
   `role='primary'`, a `source_activation`, and a `storage_path` with `credential_env`.
   Assert the five are empty and **every operator-config row survives byte-identically**.
   *Catches:* a stray `DELETE`, a `DROP` typo'd onto the wrong name, or a rebuild that
   loses `corpora`'s partial unique indexes — silently allowing two primary corpora.
2. **Schema matches a fresh database** — compare
   `SELECT type, name, sql FROM sqlite_master ORDER BY type, name` between fresh v1→v8 and
   upgraded v7→v8. **This is what makes the drop-and-recreate approach safe**: it catches
   a forgotten `compressed_at`, a lost CHECK, a dropped `DEFAULT '[]'`, a missing index.
3. **Idempotent across two `migrate()` calls** — exactly one row per version, seeded rows
   intact. *Catches:* a statement escaping the version guard — specifically
   `DROP TABLE IF EXISTS user_settings` followed by a bare `CREATE`, where a second run
   deletes the live table. Worst blast radius in the migration, cheapest possible test.
4. **Rolls back entirely on a failed statement** — version 8 absent *and* pre-existing
   rows still present. *Catches:* a missing `defer tx.Rollback()`, a statement issued on
   `store.db` instead of `tx`, or the version stamp committed separately.
5. **Does not deadlock** — `OpenSQLiteChatSessionStore` completes inside a timeout.
   *Catches:* the `MaxOpenConns(1)` trap, whose production symptom is a gateway that hangs
   at boot with no log line at all.
6. **Foreign keys actually enforced** — a bad `user_id` is rejected on all four child
   tables; `DELETE FROM users` removes every dependent row. *Catches:* someone
   "simplifying" `storeDSN` and dropping `foreign_keys(1)`, which would silently evaporate
   the whole orphan-prevention design with nothing else in the suite noticing.
7. **`DeleteRole` refuses a role a user holds** — `ErrRoleInUse`, not nil, and not raw
   constraint text reaching the admin UI.

### Auth, password, concurrency

Every lookup failure indistinguishable (unknown / garbage / empty / wrong-length /
expired-by-1 ns / deleted / suspended → zero value and nil error). Expiry boundary on both
sides, **plus a case with `expires_at` at `.000000000` and `now` at `.500000000`** — that
single case is the whole justification for the INTEGER column. No write on read
(`PRAGMA data_version` unchanged over 100 lookups). User deleted mid-flight under `-race`
yielding only a full valid session or the exact zero value, never a blank role. Logout
revokes for real and is idempotent. Login does not adopt a caller-supplied token, revokes
the caller's prior session, and clears the stale `lus_` cookie. Sessions capped per user
evicting **oldest** — an `ASC`/`DESC` typo logs the user out the instant they log in.
Prune keeps live rows, and the sweeper actually calls it (catching a dead function that
passes its own unit test while the table grows forever).

Password: every malformed stored hash rejected — `""`, too-few-fields, `i=0`, `i=1`,
`i=10¹²`, bad base64, wrong lengths, an argon2 string, one flipped bit — with the
bounded-`i` cases returning in under ~1 ms to prove rejection preceded hashing.
Unknown-email versus wrong-password identical in status, **body bytes**, headers and
timing (20 samples, medians within 25 %, with the tolerance and its reason in a comment or
it becomes a flake someone deletes). A suspended user times like a valid one. Cost in band
(50 ms–1 s) so an iteration-count regression cannot pass unnoticed. Salt unique per call.
Every input bounded: email 2/3/254/255 plus no-`@`, two-`@`, leading space, embedded
newline; password 11/12/256/257; display name 0/1/128/129 plus `\x00` and `\r\n`. Oversize
body → 413; unknown field → 400.

Concurrency and wiring: concurrent claims under `-race` yield exactly one Admin — assert
on the **result**, noting `MaxOpenConns(1)` makes it hard to fail today, which is why the
assertion must outlive a pool change. Concurrent `CreateUser` with emails differing only
in case, **including `Ärger@x.de` / `ärger@x.de`**, which is the concrete proof of the
folded-column choice. `RequirePermission` denies when `RequireUser` did not run. **Every
declared admin route returns 401 with no cookie**, extending the golden route table (which
pins `/nav/escalate` and will fail by name until edited) — this is what makes "the auth
screen gates the whole app" an invariant rather than an intention. The same sweep over all
`/api/chat*` routes plus `/api/asset`, `/api/document` and `/api/v1/user/*`, which is the
most likely way this lands half-done. And `permit("actor", "a@example.com")` must be
**false**, which fails until the allowlist is tightened — converting call-site discipline
into a test.

Tests that will fail by name and must be edited in the same commit:
`pkg/api/admin_auth_internal_test.go` (whole file), `pkg/api/authz_middleware_test.go`
(the elevation-window test and every `NewPermissionResolver(auth, …)` call site),
`pkg/api/admin_nav_test.go` (5 escalate tests), `pkg/server/admin_routes_test.go`,
`pkg/server/admin_route_table_test.go`, `pkg/tui/client_test.go`.

### Frontend

`fireEvent`, not `user-event` (not installed). `vi.stubGlobal("fetch", …)` returning real
`Response`s, not `vi.mock` of `api.ts`. `resetAppStorage()`, not `localStorage.clear()`.
Any `render(<App/>)` needs `Element.prototype.scrollTo` stubbed and
`window.innerWidth = 1440`.

No session → `LoginScreen`; zero users → `ClaimScreen`; valid session → `App`; mid-flight
401 → back to login; directory list / create / role-change / delete. And **assert the boot
fetches do not fire before auth** — stub `fetch` and check `/healthz` and
`POST /api/chat/sessions` were never called pre-login. That is the landmine the gate
placement exists to avoid.

### Prove each guard is load-bearing

Temporarily delete the `if applied > 0 { return nil }` early return and confirm test 3
goes red; drop `foreign_keys(1)` from `storeDSN` and confirm test 6 goes red; remove the
`if !ok` guard in `RequirePermission` and confirm the ordering test goes red. The dunk
standard says a first-try green run is suspect; for a destructive migration the only way
to earn the green is to break each guard once. Record it in the PR description, not in the
code.

### End to end

`make SERVE` → claim the instance → sign out → sign in → confirm threads persist and
belong to the user → create a second user in Access → sign in as them and confirm they see
none of the first user's threads. Then `make SERVE-LAN` → login works over the LAN while
`/api/v1/admin/*` stays denied at the Vite edge. Then `make tui` → the operator terminal
can log in.

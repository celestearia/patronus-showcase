# Salesforce External Client App — access request (for the org admin)

**Status**: ready to send. **Date**: 2026-07-31.
**Relates to**: [oauth-app-registration.md](oauth-app-registration.md) (the governing OAuth plan) ·
`prototype/salesforce_explorer/` (the client that uses it — git-ignored, so it exists only in a working copy).

This is a hand-to-your-Salesforce-admin request to register a **read-only OAuth External Client App**,
so the local field-service assistant can authenticate the sanctioned way (OAuth Authorization Code +
PKCE, riding the org's Duo SSO) instead of a recovered session cookie. Fill the `〈…〉` placeholders and
send §5 to whoever administers Salesforce.

## 1. What is being requested (plain language)

A **read-only**, OAuth-based API integration for a **local, single-user field-service assistant**. The
tool runs on the engineer's own machine and builds a private, searchable knowledge base from **Case**
records (and related service objects) so the engineer can look up prior cases faster. It **only reads**
data (REST GETs and SOQL `SELECT`s — never creates, updates, or deletes) and stores nothing outside the
engineer's machine. Login happens through the org's normal **Duo SSO**; the app never sees a password.

## 2. Exact settings to configure

Create an **External Client App** (Setup → App Manager → New External Client App; on older orgs, a
**Connected App**), with OAuth enabled and these settings:

| Setting | Value |
| :-- | :-- |
| App name | `Patronus FSE Assistant (read-only)` (or your naming convention) |
| Enable OAuth | **Yes** |
| Callback / Redirect URL | `http://localhost:8787/oauth/callback` |
| OAuth scopes | `api`, `refresh_token` (a.k.a. *"Access the API"* + *"Perform requests at any time"*) |
| Require PKCE | **Yes** |
| Require a client secret for the auth-code flow | **No** — public client; PKCE replaces the secret |
| Refresh-token policy | Rotation **on**; idle/absolute TTL per your standard |
| Permitted users | Admin-approved users only (pre-authorize `〈engineer's SF username〉`) |
| IP relaxation | As per policy — the app runs from the engineer's machine (`〈note if IP allowlisting applies〉`) |

Everything else can stay at your secure defaults. No "full", write, or admin scopes are needed or wanted.

## 3. What I need back

- The app's **Consumer Key** (the OAuth `client_id`) — this is not secret under PKCE.
- The **My Domain login host** to authorize against (e.g. `〈yourcompany〉.my.salesforce.com`).
- Confirmation the `〈engineer's SF username〉` is authorized to use the app.

(The **Consumer Secret is not needed** — please don't send it; the flow is a public PKCE client.)

## 4. Security posture (why this is low-risk)

- **Read-only by design** — GET / SOQL `SELECT` only; the connector performs no writes.
- **Least privilege** — `api` + `refresh_token` scopes only; no data-modification or admin scopes.
- **Tokens in memory only** — never written to disk, never shown in the UI, never logged.
- **No egress** — data stays on the engineer's machine; nothing is sent to any third party or model API.
- **Revocable anytime** — you can revoke the app or the user's authorization from Setup and access stops.
- **Auditable** — access shows up under the app in Setup; PKCE + refresh-token rotation per 2026 guidance.

## 5. Copy-paste request

> **Subject:** Read-only Salesforce OAuth app for a local field-service assistant
>
> Hi 〈admin name〉,
>
> I'd like to request a **read-only** OAuth integration so a local tool I use can look up my Case
> history through the API instead of me copying data manually. It only reads (no writes), runs on my
> machine, stores nothing off-device, and logs in through our normal Duo SSO.
>
> Could you register an **External Client App** with: OAuth enabled; callback URL
> `http://localhost:8787/oauth/callback`; scopes `api` and `refresh_token`; **PKCE required**; **no
> client secret** (public client); and my user pre-authorized? Then send me the **Consumer Key** and
> our **My Domain** login host.
>
> Happy to hop on a call to walk through it. Thanks!
> 〈your name〉

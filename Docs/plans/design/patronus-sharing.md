---
status: proposed
date: 2026-08-14
deciders: Project Lead
supersedes:
superseded-by: plans/design/user-directory-and-authentication.md (Phase 1 only)
---

# Patronus Sharing — carry a prompt + answer to a colleague

## Status

`proposed`. **Phase 0** — a client-side *simulated* prototype — is built to demonstrate the
interaction and let us feel the metaphor before committing backend work. The real multi-user
backend (**Phases 1–4**) is **not** authorized by this document; it is a forward plan. The two
must not be confused: Phase 0 fakes delivery entirely in the browser (see
[§ The prototype](#the-prototype-phase-0--whats-real-vs-simulated)).

## The idea

A field engineer finds a grounded answer that a colleague needs — the SBC-reseat sequence for an
Aspen, the meaning of an error code, the case that matches the symptom in front of them. Instead of
copy-pasting into a chat app (leaking the answer out of Patronus, stripped of its citations and
provenance), they **send a Patronus**: the prompt and its answer, carried to a named colleague.

The metaphor is literal. In the receiver's Chats list a Patronus **arrives** — a shimmering,
silvery-white entry that names the **sender** and the **title of the prompt**. The receiver can
**accept it and open** the carried Q+A, which sends a quiet **receipt** back to the sender ("your
Patronus reached Auria H."). If it is never accepted, no receipt returns — the Patronus was, in
effect, **rejected**, and the sender simply never hears back. Silence is the signal, exactly as a
Patronus that doesn't return tells you it never found its recipient.

## Context & problem statement

Today Patronus is **single-user, per-browser** (confirmed by audit, 2026-08-14):

- Identity is an anonymous local-session cookie (`patronus_local_session` → `lus_<hex>`,
  [`pkg/api/local_session.go`](../../../pkg/api/local_session.go)) — *"a local/test harness identity
  cookie, not production auth."* There is **no users table, no named accounts**.
- "Admin" is a TTL-bounded **passcode elevation flag** on a session id
  ([`pkg/api/admin_auth.go`](../../../pkg/api/admin_auth.go)), not a distinct user one could address.
- ~~Conversations live **only in the browser**~~ — **stale as of 2026-10-04.** This bullet described
  the 2026-08-14 audit; `AppendMessage` and `ListRecentMessages`
  ([`pkg/storage/chat_sessions.go`](../../../pkg/storage/chat_sessions.go)) are now live and wired
  through [`pkg/api/chat.go`](../../../pkg/api/chat.go), so sessions and messages **are**
  server-authoritative. Phase 2 below is largely landed; treat this section as a historical audit,
  not current state.
- The only server→client push is the **request-scoped** answer SSE inside `POST /api/chat`. There is
  no standing per-user channel, no inbox, no fan-out.

So there is no "other user" to send a Patronus to, no server-authoritative copy of an answer to
carry, and no channel to carry it on. Sharing is therefore **not** a small UI addition — it is the
feature that turns Patronus from a single-user tool into a multi-user one. That is a deliberate
architectural step, planned here in phases so each slice is independently valuable and testable.

## Interaction design (the behavior)

**Sender side.**
1. Every answer card carries a **Send a Patronus** control (the share glyph) beside *Copy answer*
   ([`MessageBubble` answer-actions](../../../apps/web/src/App.tsx)).
2. Clicking it opens a **recipient popover** below the button: the colleague directory (name + role),
   searchable, excluding oneself.
3. Choosing a recipient dispatches the Patronus (prompt + answer payload + a short title derived from
   the prompt). The card shows a brief **"sent"** flourish; the answer stays put.
4. When (if) the receiver accepts, a **receipt** returns: an unobtrusive toast, "Your Patronus
   reached <name>." No receipt ever means it wasn't accepted — the sender is told nothing, by design.

**Receiver side.**
1. An incoming Patronus appears at the top of the **Chats list** as a distinct, **flashing
   silvery-white** entry: *"◈ A Patronus from <sender> — "<prompt title>"."* It shimmers to draw the
   eye; it is not a normal conversation row.
2. Two actions: **Accept & open** or dismiss. Accepting materializes the carried Q+A as a **read-only
   conversation** (the sender's prompt + Patronus's grounded answer, citations intact) and fires the
   receipt back to the sender.
3. Dismissing (or never acting) sends nothing back — the Patronus fades.

**Why grounded provenance matters.** Because the carried answer keeps its citations and entities, the
receiver gets the *cited* answer, not a lossy paste — the whole point of a RAG-first assistant.

## Architecture — the real build (Phases 1–4)

### 1. Identity & user directory (Phase 1) — SUPERSEDED

> **Superseded 2026-10-04** by
> [user-directory-and-authentication.md](user-directory-and-authentication.md), ratified as
> [ADR-0017](../../adr/0017-identity-and-authentication.md). The shipped design goes further than
> this section proposed: real password authentication gating the whole app, per-user data **re-keyed**
> to `user_id` rather than bound to the cookie, and the user's role replacing passcode elevation.
> The sketch below is kept for traceability — **do not build from it.** Phases 2–4 are unaffected.

Introduce **named accounts**, replacing the anonymous cookie as the *addressable* identity while
keeping the cookie as the transport.

- New `users` table: `id`, `display_name`, `role_label`, `email` (optional), `created_at`.
- Bind a local session to a user: a lightweight **"sign in as / create"** step (a directory pick, not
  enterprise auth — see [Governing constraints](#governing-constraints)). The session cookie continues
  to carry the request; it now resolves to a stable `user_id`.
- `GET /api/users` — the directory the recipient picker reads (id + display name + role, never email
  to the client unless needed).

### 2. Server-side message persistence (Phase 2)

A Patronus carries a **server-authoritative** copy of an answer, so the answer must exist on the
server. This folds directly into the existing infra plan
[`server-side-session-persistence.md`](../infra/server-side-session-persistence.md) (make the gateway
the durable owner of sessions + messages; the `chat_messages` table is currently dead). Sharing is a
**consumer** of that work — it does not re-invent persistence. A share references a persisted
`message_id` (+ its prompt) rather than duplicating answer text where avoidable.

### 3. The share / grant model (Phase 3)

- New `shares` table: `id`, `sender_user_id`, `recipient_user_id`, `title`, `prompt_text`,
  `answer_json` (the structured answer envelope + citations, denormalized so a share is
  self-contained even if the source message is later deleted), `status`
  (`pending` | `accepted` | `dismissed`), `created_at`, `delivered_at`, `accepted_at`.
- Authorization: a recipient may read a share addressed to them; a sender may read the status of
  shares they sent. Nothing else. The gateway remains the authorization boundary — the client never
  self-authorizes (same rule as Admin).
- API:
  - `POST /api/shares` `{recipient_user_id, message_id | {prompt, answer}, title}` → creates a
    `pending` share, notifies the recipient's channel.
  - `GET /api/shares/inbox` → the recipient's pending Patronuses (poll fallback).
  - `POST /api/shares/{id}/accept` → `accepted`; notifies the sender (receipt).
  - `POST /api/shares/{id}/dismiss` → `dismissed`; sends **no** receipt (rejection = silence).
  - `GET /api/shares/sent` → sender's shares + statuses (for receipts / history).

### 4. Delivery channel + receipts (Phase 3)

Real-time arrival ("it flashes as it lands") needs a **standing per-user push**, which does not exist
today. Build a small **concurrency-safe fan-out hub**:

- `GET /api/shares/stream` — a per-user SSE the client holds open; the hub keeps a
  `map[user_id] → set[connection]` guarded by a mutex, pushes `patronus.incoming` to the recipient and
  `patronus.received` (receipt) to the sender, and cleans up on disconnect. This mirrors the existing
  worker-SSE plumbing and **must** be hardened to the dunk standard: hammered from many goroutines,
  run under `-race`, with connect/disconnect/redelivery and double-accept tests.
- **Polling fallback** (`GET /api/shares/inbox` every N s) if we choose to defer the hub — same UX,
  a few seconds of latency, far less concurrency surface. Recommended as the Phase-3a first cut, with
  the SSE hub as Phase-3b once the model is proven.

### Data model (summary)

```
users(id PK, display_name, role_label, email?, created_at)
shares(id PK, sender_user_id FK, recipient_user_id FK, title, prompt_text,
       answer_json, status, created_at, delivered_at?, accepted_at?)
  index (recipient_user_id, status, created_at DESC)   -- inbox
  index (sender_user_id, created_at DESC)              -- sent / receipts
```

## Security & PII

A shared answer can contain **customer PII** and case detail. Sharing is an *outbound-within-the-app*
action and must respect the existing trust model
([`security/trust-boundary.md`](../../security/trust-boundary.md),
[`threat-model.md`](../../security/threat-model.md) T5 — PII at rest):

- **Recipients are authenticated app users only.** A Patronus never leaves Patronus. No email, no
  external link — that would be the very leak sharing is meant to prevent.
- **PII posture is inherited, not re-derived.** The carried answer already passed the worker's output
  scrub (staff names full; customer contacts abbreviated; emails removed; phones OK — per project
  PII policy). Sharing copies the already-scrubbed answer; it never re-fetches raw context.
- **Audit trail.** Every share is a row with sender, recipient, and timestamps — a durable record of
  who sent which answer to whom, available to the Admin surface (operator oversight).
- **Least authority.** A share is readable only by its two parties; the directory exposes display
  name + role, not contact details, to the picker.
- **Consent / receipts.** The receipt tells the sender their answer was *opened*, not the recipient's
  actions thereafter. Rejection is silent — no presence or read-state leaks beyond the single accept.

## Governing constraints

- **Local & private stays the default.** Sharing is user-to-user *inside the deployment*, never an
  external send. This preserves the app's core ethos.
- ~~**No enterprise-auth yak-shave.**~~ **Amended 2026-10-04** by
  [ADR-0017](../../adr/0017-identity-and-authentication.md): identity is real local password
  authentication, with OIDC SSO as a later phase. The constraint this replaced was the right call for
  a sharing plan and the wrong one for an audit boundary. (The sanctioned Salesforce OAuth path
  remains separate, per [`security/oauth-app-registration.md`](../security/oauth-app-registration.md).)
- **Gateway is the authorization boundary.** UI never self-authorizes a read of another user's share.
- **Dunk standard for the hub.** Any shared-state delivery structure is race-tested and fail-closed.

## Phased rollout

| Phase | Scope | Depends on | Deliverable |
| :-- | :-- | :-- | :-- |
| **0** | **Prototype (simulated)** — the full interaction, faked client-side | nothing | *Built now* — demo the metaphor |
| **1** | ~~Identity & user directory~~ — **superseded** by [user-directory-and-authentication.md](user-directory-and-authentication.md) | — | Real recipients to pick |
| **2** | Server-side message persistence | [server-side-session-persistence](../infra/server-side-session-persistence.md) | Answers exist server-side |
| **3a** | Shares model + **polling** inbox + accept/dismiss + receipts | 1, 2 | Real delivery (seconds latency) |
| **3b** | SSE fan-out hub (real-time arrival) | 3a | Instant, flashing arrival |
| **4** | Polish — the silvery Patronus, presence, sent-history | 3 | The finished experience |

## The prototype (Phase 0) — what's real vs simulated

Phase 0 ships **now** to validate the interaction. It is honest about being a simulation:

**Real (client-side):**
- The **Send a Patronus** control + recipient popover, reading a **seeded colleague directory**.
- The **silvery, flashing arrival** in the Chats list, naming sender + prompt title.
- **Accept & open** → the carried Q+A renders as a **read-only conversation** (citations intact).
- **Receipt** toast to the sender; **dismiss** = silence.
- A **seeded incoming Patronus** so the receive side is demonstrable in one window.

**Simulated (explicitly not real yet):**
- Recipients are **seeded fixtures**, not real accounts (no `users` table).
- Delivery is **faked in the browser** — sending schedules the receipt; the incoming Patronus is
  seeded. Nothing crosses a network or reaches another person's client.
- No server-side share/inbox rows; nothing is persisted beyond the local browser.

The prototype's job is to prove the *feel* of the metaphor and de-risk the UX before Phases 1–4 build
the plumbing behind the same surface.

## Open questions

1. ~~**Identity depth (Phase 1).**~~ **Resolved 2026-10-04:** real authentication. The Project Lead
   chose local password accounts with a server-side session table, gating the whole app, with SSO
   (OIDC — Duo, Microsoft 365, Okta) as a later phase. A login screen with no credential cannot carry
   audit identity, which the trust boundary requires. See
   [ADR-0017](../../adr/0017-identity-and-authentication.md).
2. **Delivery transport (Phase 3).** Start with polling (3a) and add the SSE hub (3b), or build the
   hub first? Polling-first is lower risk and demonstrably enough.
3. **Denormalize vs. reference.** Store `answer_json` in the share (self-contained, survives source
   deletion) vs. reference `message_id` (single source of truth, but needs read-through auth). Leaning
   denormalized for shares.
4. **Revocation & expiry.** Can a sender recall an un-accepted Patronus? Do pending Patronuses expire?
   Not required for Phase 0; decide before Phase 3.
5. **Group / broadcast.** One recipient only (this plan) vs. sending one Patronus to several. Start
   with one.

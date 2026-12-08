> **Re-keyed 2026-10-05 by [ADR-0017](../../adr/0017-identity-and-authentication.md).** Every
> signature, index and ownership rule below is written against `local_user_session_id`, the anonymous
> per-browser cookie. That cookie is retired: ownership is now `user_id`, a foreign key to a real
> `users` row with `ON DELETE CASCADE`, and the index is
> `idx_chat_sessions_user_updated(user_id, updated_at DESC)`. Migration v8 purged the cookie-keyed
> rows rather than backfilling them, because they had no owner to adopt them.
>
> The plan's SUBSTANCE is unaffected and still accurate — the gateway owns sessions and messages, a
> mismatched or absent owner is a 404 and never another user's data, and the per-user answer cache is
> scoped the same way. Read `local_user_session_id` as `user_id` throughout. Its stated non-goal,
> "multi-user auth", is the one line that no longer holds.

# Server-side session + message persistence — requirements

**Status**: proposed (awaiting approval). **Date**: 2026-07-31.
**Relates to**: [ADR-0008 dual-lifecycle sessions](../../adr/0008-dual-lifecycle-sessions.md) (what each
turn must capture) · [ADR-0005 storage split](../../adr/0005-storage-split-lancedb-sqlite.md) ·
[trust-boundary](../../security/trust-boundary.md) · [threat-model T5](../../security/threat-model.md)
(PII at rest) · [gateway-hardening-backlog](gateway-hardening-backlog.md) (reuse the hardening patterns).

Make the gateway the durable owner of chat sessions + messages, replacing the browser-`localStorage`
store. This is the live half of the ADR-0008 dual lifecycle (SQLite live capture → later a curation
ETL to a LanceDB training table — the ETL is **out of scope here**).

## 1. Current state (what exists vs. what's missing)

**Already built:**
- SQLite schema (migration v1) with the **full ADR-0008 field set**: `chat_sessions`
  (title, snippet, timestamps, message_count, archived, pinned, training_capture_enabled,
  outcome_signal, pii_flags) and `chat_messages` (role, content, prompt_type, verbosity,
  `retrieved_chunk_ids_json`, `citations_json`, outcome_signal, edited_text, pii_flags, created_at;
  FK to sessions `ON DELETE CASCADE`). Indexed by `(local_user_session_id, updated_at DESC)`.
- Store methods: `CreateChatSession`, `GetChatSession`. Gateway route: `POST /api/chat/sessions`.

**Missing (the gap this closes):**
- The gateway **never writes a message** — `chat_messages` is empty. Messages live only in the
  browser (`localStorage`, keyed `patronus.chat.conversations.<local_user_session_id>`), so they're
  lost on cache-clear, invisible to the training lifecycle, and not portable.
- No endpoints to **list** sessions, **load** a session's messages, or **mutate** (rename/archive/
  pin/delete) them server-side — the client does all of that locally.
- No **outcome-signal** capture (accepted/edited/thumbs) — ADR-0008's highest-value training label.

## 2. Goals / non-goals

**Goals:** gateway is the source of truth for sessions + messages; every turn is persisted with its
ADR-0008 fields at interaction time; the client loads/saves through the gateway; sessions are scoped
to their `local_user_session_id`; a one-time import lifts existing `localStorage` conversations. Plus
a **per-user semantic answer cache** (§4) so a repeated question returns a **consistent** answer and
skips regeneration.

**Non-goals (this doc):** the curation ETL / LanceDB `training_examples` table; multi-user auth
(sessions stay scoped to the local-session cookie); cross-device sync; the Admin surface.

## 3. Requirements

### 3.1 Storage layer (`pkg/storage`)
- `AppendMessage(ctx, msg) ` — insert a `chat_messages` row; within a tx, bump the session's
  `message_count`, `snippet`, `updated_at`.
- `ListSessions(ctx, localUserSessionID, {includeArchived})` — ordered by `updated_at DESC` (uses the
  existing index).
- `GetSessionMessages(ctx, sessionID)` — ordered by `created_at ASC`.
- `UpdateSession(ctx, sessionID, patch)` — title / archived / pinned.
- `DeleteSession(ctx, sessionID)` — cascades to messages.
- `SetMessageOutcome(ctx, messageID, signal, editedText?)` — ADR-0008 training signal.
- Every method takes/filters by `local_user_session_id` (or verifies ownership) so a caller can only
  touch its own rows.

### 3.2 Persistence point — the gateway writes turns during `/api/chat`
Per ADR-0008 ("captured at interaction time, cannot be backfilled"), the **gateway** persists both
turns as part of the chat request (it already has the `session_id`, prompt, prompt_type/verbosity,
and — from the worker — the answer, citations, and `retrieved_chunk_ids`). This means wiring the
store into the Chat handler. The user turn is written on receipt; the assistant turn on completion
(with citations + retrieved chunk ids); a blocked/refused turn is persisted too (outcome = the
block reason) so failures are visible to curation. Persistence failure must **not** break the live
answer — log and continue (the answer is the priority; capture is best-effort but logged).

### 3.3 Endpoints (gateway; reuse the hardening patterns)
| Method + path | Purpose |
| :-- | :-- |
| `GET /api/chat/sessions` | list the caller's sessions (add GET to the existing route) |
| `GET /api/chat/sessions/{id}` | session + its messages (ownership-checked) |
| `PATCH /api/chat/sessions/{id}` | rename / archive / pin |
| `DELETE /api/chat/sessions/{id}` | delete (cascades) |
| `POST /api/chat/sessions/{id}/import` | one-time bulk import of localStorage messages |
| `PATCH /api/chat/messages/{id}` | record outcome signal (accepted/edited/thumbs + edited_text) |

All: `MaxBytesReader` + `DisallowUnknownFields`, typed payloads, ownership scoped to the
`local_user_session_id` cookie (a caller never sees another session), fail-closed (503 on store
unavailable), no PII/token in logs.

### 3.4 Client (`apps/web`)
- On boot: load sessions from `GET /api/chat/sessions`; open the active one via `GET .../{id}`.
- Send: the gateway persists the turn during `/api/chat`; the client no longer needs to write
  messages itself (it still holds them in React state for the live view).
- Rename/archive/pin/delete/undo → call the PATCH/DELETE endpoints (the undo toast becomes a delayed
  DELETE, or a soft-delete + restore — see open questions).
- Outcome signal: editing a prompt / a future thumb calls `PATCH /api/chat/messages/{id}`.
- `localStorage` demoted to an **offline cache** (last-known sessions for gateway-offline), not the
  source of truth. One-time import on first load when the gateway has no sessions but localStorage does.

## 4. Semantic answer cache (per-user, consistency-first)

**Goal:** *same question → same answer* (consistency), and skip LLM generation on near-duplicate
repeats. Retrieval from LanceDB is cheap (~10–50 ms); **LLM generation is the ~seconds cost and the
source of variance** — so the cache keys **question → answer**, not question → chunks, and serves the
frozen answer on a hit.

**Match = embedding cosine, not keyword.** The requirement — *catch rephrasings, and hit only above
~80%* — is inherently semantic: keyword/BM25 matching has no clean percentage and misses paraphrases.
bge-m3 **cosine similarity** gives a 0–1 score and catches "Aspen won't boot" ≈ "no display after the
CMOS swap". `0.80` is a **"same question" (near-duplicate)** bar — deliberately stricter than the
0.45 retrieval-confidence floor (which asks the different question "is any case relevant?").

**Schema** — per-user, cascade-purged with its chat:

```sql
chat_answer_cache(
  id                     TEXT PRIMARY KEY,
  local_user_session_id  TEXT NOT NULL,   -- lookup scope (the user)
  session_id             TEXT NOT NULL REFERENCES chat_sessions(session_id) ON DELETE CASCADE,
  question               TEXT NOT NULL,
  question_embedding     BLOB NOT NULL,    -- bge-m3 vector (float32 array)
  answer_json            TEXT NOT NULL,    -- the full answer envelope (blocks, citations, entities)
  corpus_version         INTEGER NOT NULL, -- invalidation stamp
  created_at             TEXT NOT NULL
)
```

**Hit/miss flow** (gateway, on `/api/chat`, before asking the worker to generate):

1. Embed the question (bge-m3).
2. Cosine-compare against **this user's** cached `question_embedding`s (small N → an in-code loop; no
   vector index needed).
3. `max cosine ≥ 0.80` **and** `corpus_version == current` → **hit**: return the cached `answer_json`
   verbatim — consistent, and it skips both generation and the LanceDB call.
4. Otherwise → **miss**: run the normal RAG turn (worker retrieve + generate), then upsert
   `{question, embedding, answer, corpus_version}`.

**Scoping + lifecycle:** the lookup is scoped to the **user** (`local_user_session_id`) across their
non-deleted chats — so the same question in a *new* chat still returns the consistent answer; a chat
delete purges that chat's entries via the FK cascade. Never cross-user.

**Invalidation:** each entry is stamped with the current `corpus_version`; an ingest bumps the
version, so all prior entries miss and are re-answered fresh. Net semantics: *same question → same
answer, until the underlying corpus actually changes* — consistency without going stale.

**Where the embedding comes from (design detail):** the gateway (Go) doesn't own bge-m3 — the Python
worker does — so it needs the query vector to run the cosine check *before* deciding to generate.
Recommended: a small worker endpoint `POST /api/embed` (query → vector); the gateway embeds, runs the
cosine over its SQLite cache, and on a miss calls `/api/ask` as today. The **cache + cosine live in
the gateway** (it owns SQLite + orchestration); the worker stays a stateless ML service.

## 5. Security & governance
- **Ownership scoping** is the core control: every read/mutate filters by the caller's
  `local_user_session_id`; a mismatched/absent session → 404, never another user's data.
- Reuse `/api/chat` hardening: body caps, strict decode, fail-closed, worker-auth unaffected.
- **PII at rest** (threat-model T5): messages hold customer queries/answers; they stay in the local
  gateway SQLite (FileVault baseline), never egress, and `pii_flags` are captured per row. `data/` is
  gitignored. No message content in logs.
- CORS: the new browser-reachable routes join the allowlist (route-set-driven, per the hardening work).

## 6. Phasing
1. **Persist + read (MVP).** Store methods (append/list/get-messages) + gateway writes turns during
   `/api/chat` + `GET` list/detail + client loads from the gateway. Sessions survive a cache clear.
2. **Mutations.** PATCH/DELETE (rename/archive/pin/delete) + the undo toast wired to a delayed/soft
   delete + one-time localStorage import.
3. **Outcome capture.** `PATCH /api/chat/messages/{id}` for accepted/edited/thumbs — completes the
   ADR-0008 live-capture contract and sets up the (separate) curation ETL.
4. **Semantic answer cache (§4).** Worker `POST /api/embed` + `chat_answer_cache` table + the
   embed→cosine→hit/miss short-circuit in the Chat handler + corpus-version invalidation on ingest.

## 7. Open questions (for review)
1. **Undo semantics:** soft-delete (`archived`/`deleted_at` + restore) vs. a client-side delayed hard
   DELETE that only fires after the 6s undo window. Soft-delete is safer and audit-friendly.
2. **Import trigger:** auto-import localStorage on first gateway-empty load, or an explicit "import my
   local history" action? Auto is smoother; explicit is clearer about the one-way move.
3. **Retrieved-chunk ids on the stream path:** the worker returns citations on the answer event; does
   it also need to return `retrieved_chunk_ids` for capture, or are citations sufficient for v1?
4. **Message content size cap** per turn (guard a pathological paste) — 32 KB?
5. **Cache-miss double-embed:** accept the cheap ~ms re-embed on a miss (embed for the cosine check,
   then `/api/ask` embeds again), or thread the precomputed vector into `/api/ask` from day one?
6. **Cache threshold + hits:** confirm `0.80` cosine; and does a hit re-verify the corpus version
   only, or also a short TTL, as a belt-and-suspenders against a missed invalidation?

---
status: active
date: 2026-07-27
owners: Product, Frontend, Gateway
implemented-by:
  - ../../../../apps/web/src/App.tsx
  - ../../../../apps/web/src/ThreadView.tsx
  - ../../../../apps/web/src/Composer.tsx
  - ../../../../apps/web/src/RightPanel.tsx
  - ../../../../apps/web/src/HistoryPanel.tsx
  - ../../../../apps/web/src/envelope.ts
  - ../../../../apps/web/src/api.ts
  - ../../../../apps/web/src/panels.ts
  - ../../../../apps/web/src/types.ts
verified-by:
  - ../../../../apps/web/src/App.test.tsx
  - ../../../../apps/web/src/api.test.ts
  - ../../../../apps/web/src/panels.test.ts
  - ../../../../apps/web/src/answer-blocks.test.ts
  - ../../../../apps/web/src/figures.test.ts
  - ../../../../apps/web/src/ChatAesthetics.test.tsx
---

# Chat Contracts

The Chat surface is the user-facing Patronus assistant for field service users.
It is a professional work surface, not an Admin surface and not a marketing page.

## Boundary

The Chat component owns only:

- Conversation history and active-thread selection.
- The central chat transcript, composer, answer-state rendering, and answer actions.
- Entity disclosure for instruments, cases, and parts.
- Browser-side interpretation of the gateway Chat stream.

The Chat component must not own:

- Admin settings, ingestion, scraping, corpus control, model training control, or server control.
- Secret handling, Salesforce or Outlook authorization flows, source credentials, or connector tokens.
- Trust decisions beyond displaying gateway-provided state.

All browser traffic is treated as suspicious by the Go gateway. The Chat UI can improve
operator ergonomics, but it cannot be the authority for identity, authorization, data
integrity, or outbound side effects.

## Runtime Inputs

| Input | Source | Contract |
| :-- | :-- | :-- |
| `Conversation[]` | Local UI state, later gateway/session API | Archived conversations are hidden from the active list. Deleting the active conversation selects the next available conversation or the empty-thread state. |
| `DisclosureData` | Local fixture now, later gateway-backed entity lookup | Entity ids are structured values. Labels render as text and open only known disclosure records. |
| `/healthz` status | Go gateway | `2xx` means the gateway responded; `status: ok` with `model.status: available` means the local chat model is connected. Degraded model status renders as visible runtime state. Network failure means offline. |
| `/healthz.local_user_session_id` | Go gateway local/test cookie | Scopes browser `localStorage` conversations for local multi-user testing. This is not auth and must not be used as production identity. |
| `/healthz.model` | Go gateway local runtime check | Renders configured model availability as `Ollama connected`, `Model missing`, or `Ollama offline` without exposing endpoint/host details. |
| `/api/chat/sessions` | Go gateway + SQLite | Creates a clean, empty Chat session for a local test user. The UI uses this when no scoped local workspace exists and when the user starts a new conversation. |
| `/api/chat` stream | Go gateway | Browser receives server-sent events and renders answer state from event names plus JSON payloads. |

## Local Test Sessions

During local development and testing, the gateway issues a `patronus_local_session`
cookie. The UI reads the corresponding `local_user_session_id` from `/healthz` and
stores conversations under `patronus.chat.conversations.<local_user_session_id>`.
Different browser profiles or cleared/new cookies therefore get separate local user
workspaces without adding a visible switcher.

When there is no scoped workspace in browser storage, the UI must call
`POST /api/chat/sessions` and render the returned empty session. It must not seed
the active thread with an old sample conversation. The sample prompt may remain a
deliberate user action in the empty state.

This is a test/development convenience only. It is not authentication, authorization,
operator identity, audit identity, or a production session contract.

## Chat Request

The UI sends `POST /api/chat` through the gateway with JSON:

```json
{
  "session_id": "session-001",
  "message": "Aspen on SN613 has no display after CMOS swap",
  "stream": true,
  "prompt_type": "troubleshoot",
  "verbosity": "standard"
}
```

Rules:

- `message` must be non-empty after trimming.
- `stream` is always `true` for the Chat surface.
- `prompt_type` is one of `standard`, `troubleshoot`, or `email_draft`.
- `verbosity` is one of `brief`, `standard`, or `verbose`.
- The UI does not send connector tokens, corpus paths, source credentials, or Admin policy values.

## Stream Events

The UI accepts server-sent event blocks from the gateway. The gateway validates
local Ollama output into a structured answer envelope before anything becomes
display text, then ends the response with `done`.

Known events:

| Event | Required data | UI effect |
| :-- | :-- | :-- |
| `answer` | `{ "type": "patronus_answer", "confidence": "model_only" | "low" | "high" | "refusal", "blocks": [{ "type": "summary" | "step" | "note" | "escalation", "title": "...", "text": "..." }], "citations": [] }` | Render typed blocks as React text nodes and show the confidence state. |
| `error` | `{ "code": "...", "message": "...", "safe_next_action": "..." }` | Render a blocked answer, show the code chip, and display the safe next action. |
| `done` | `{ "status": "ready" | "blocked" }` | Finalize the active answer as ready unless it is already blocked. |

Unknown events are ignored. Invalid `answer` envelopes render as a blocked answer,
not as raw fallback prose. Invalid non-answer JSON remains readable as text only
where an error path explicitly permits it; it must never be executed or inserted
as HTML.

## Rendering Contract

- Model output, source snippets, entity labels, and citation labels render as React text nodes.
- Rich answer layout comes from the structured envelope, not Markdown parsing.
- `dangerouslySetInnerHTML` is prohibited for untrusted answer or corpus content.
- Entities are opened through structured `EntityRef` values, not by parsing arbitrary links.
- Citations are displayed only as structured source labels until source-opening is backed by a gateway route.
- Copy action copies displayed answer text only; it does not include hidden metadata.

## Layout Contract

First render shows a centered, capped chat box only: no full-width chat pane, no
history pane, no disclosure pane, and no pinned popout. Auxiliary surfaces are
discovered by action so the user can build the model: click the hamburger to
reveal Chats; click a structured entity in the answer to reveal the supporting
disclosure panel. The chat pane docks aside from this centered default, so panel
reveal is a small spatial transition instead of a full-page resize.

Breakpoints follow `Docs/design/ui/layout.md`:

| Width | Contract |
| :-- | :-- |
| `>= 1360px` | History, chat, and disclosure may be visible together. Pane gap is `10px`. |
| `768px - 1359px` | Side panes remain beside chat, but history and disclosure are mutually exclusive. Opening one closes the other. Pane gap is `10px`. |
| `< 768px` | Only one auxiliary sheet is visible at a time. Sheets cover the viewport above the chat shell. |

Auxiliary panels are revealed beside the chat pane and must not stack below the chat
pane except in the explicit phone sheet model.

## Interaction Contract

- `Enter` sends the prompt.
- `Shift+Enter` inserts a newline.
- `ArrowUp` in an empty composer loads the last user prompt for editing.
- The history button toggles history.
- The new-conversation button calls `POST /api/chat/sessions` before adding the
  empty session to the UI.
- Entity buttons open the disclosure panel or phone sheet.
- Closing a secondary surface keeps the active conversation and draft intact.
- Coarse pointer targets must be at least `44px`.
- While a prompt is sending/generating, the answer card is `aria-busy` and the `working`
  indicator blinks so the user can tell the page has not frozen.

## Required States

- Seeded/populated conversation.
- Empty thread.
- Gateway/model online, degraded, and offline status.
- Sending/generating answer and validated structured answer display.
- Fail-closed blocked answer.
- History visible/hidden.
- Disclosure visible/hidden.
- Compact mutual exclusion.
- Phone one-sheet behavior.

## Verification

Current evidence:

- `npm test` covers seeded rendering, gateway structured-answer/error rendering, SSE parsing,
  clean local-session boot, gateway-backed new conversations, and panel reducer
  behavior.
- `npm run build` covers TypeScript and Vite production bundling.
- Local smoke checks confirmed the Vite app, gateway proxy, and `/api/chat` SSE stream.

Missed evidence to add when browser automation is available:

- Visual screenshots at 1440p laptop, Surface landscape, Surface portrait, constrained
  desktop window, and phone width.
- Keyboard focus-return checks for auxiliary panel close.
- Malicious text fixture proving script-like model/source/entity content stays inert.

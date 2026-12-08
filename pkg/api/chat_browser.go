package api

// Server-side session browser: list a user's past chats and load one's messages, so a conversation survives a
// cleared browser (the data lives in the gateway SQLite, not localStorage).
//
// Business purpose: back the history panel from the server. Criticality: MED - read-only, strictly ownership-
// scoped. Interconnections: pkg/storage (via api.ChatPersistence), pkg/httpx.
import (
	"encoding/json"
	"net/http"

	"patronus/pkg/httpx"
)

// ChatSessionListItem is one row of the session browser (enough to render + badge + reopen a past chat).
type ChatSessionListItem struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Snippet       string `json:"snippet"`
	UpdatedAt     string `json:"updated_at"`
	MessageCount  int    `json:"message_count"`
	Compressed    bool   `json:"compressed"`
	Archived      bool   `json:"archived"`
	RestoreNotice bool   `json:"restore_notice"`
}

// ChatSessionListResponse is the browser listing (newest first).
type ChatSessionListResponse struct {
	Sessions []ChatSessionListItem `json:"sessions"`
}

// ChatSessionMessageItem is one turn re-rendered in a reopened thread. Citations pass through as the stored
// JSON (same shape the SSE answer used), so the client maps them the same way.
type ChatSessionMessageItem struct {
	Role      string          `json:"role"`
	Text      string          `json:"text"`
	Citations json.RawMessage `json:"citations"`
	CreatedAt string          `json:"created_at"`
}

// ChatSessionMessagesResponse is one session's turns for display, oldest-first.
type ChatSessionMessagesResponse struct {
	ID       string                   `json:"id"`
	Messages []ChatSessionMessageItem `json:"messages"`
}

// ListChatSessions handles GET /api/chat/sessions: the signed-in user's sessions, newest first. A missing store
// is 503 (so the client falls back to its local cache rather than treating it as "no history").
func ListChatSessions(persistence ChatPersistence) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		user, authenticated := UserFromContext(request)
		if !authenticated {
			// Unreachable behind RequireUser, and asserted rather than assumed: listing with no owner
			// would otherwise be one missing WHERE value away from returning every user's threads.
			_ = httpx.WriteError(response, request, http.StatusUnauthorized, httpx.ErrorDetail{
				Code: DenialUnauthenticated, Message: "Sign in to continue.", SafeNextAction: "Sign in and retry.",
			})
			return
		}
		if persistence == nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Session history is unavailable.", SafeNextAction: "Retry shortly.",
			})
			return
		}
		sessions, err := persistence.ListChatSessions(request.Context(), user.UserID, 0)
		if err != nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Could not list your chats.", SafeNextAction: "Retry shortly.",
			})
			return
		}
		items := make([]ChatSessionListItem, 0, len(sessions))
		for _, session := range sessions {
			items = append(items, ChatSessionListItem{
				ID:            session.ID,
				Title:         session.Title,
				Snippet:       session.Snippet,
				UpdatedAt:     formatAPITime(session.UpdatedAt),
				MessageCount:  session.MessageCount,
				Compressed:    session.Compressed,
				Archived:      session.Archived,
				RestoreNotice: session.RestoreNotice,
			})
		}
		_ = httpx.WriteJSON(response, http.StatusOK, ChatSessionListResponse{Sessions: items})
	}
}

// ChatSessionMessages handles GET /api/chat/sessions/{id}/messages: an owned session's turns for display,
// read from cold storage WITHOUT rehydrating (viewing an archived chat must not un-archive it). 404 for a
// foreign/unknown session (no leak).
func ChatSessionMessages(persistence ChatPersistence) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		session, ok := ownedSession(persistence, response, request)
		if !ok {
			return
		}
		messages, err := persistence.ReadSessionMessages(request.Context(), session.ID)
		if err != nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Could not load this chat.", SafeNextAction: "Retry shortly.",
			})
			return
		}
		items := make([]ChatSessionMessageItem, 0, len(messages))
		for _, message := range messages {
			items = append(items, ChatSessionMessageItem{
				Role:      message.Role,
				Text:      message.Content,
				Citations: rawJSONArray(message.CitationsJSON),
				CreatedAt: message.CreatedAt,
			})
		}
		_ = httpx.WriteJSON(response, http.StatusOK, ChatSessionMessagesResponse{ID: session.ID, Messages: items})
	}
}

// rawJSONArray passes a stored *_json column through as-is, defaulting a blank to an empty array so the client
// always receives valid JSON.
func rawJSONArray(stored string) json.RawMessage {
	if stored == "" {
		return json.RawMessage("[]")
	}
	return json.RawMessage(stored)
}

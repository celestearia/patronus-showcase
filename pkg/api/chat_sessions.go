package api

import (
	"context"
	"net/http"
	"time"

	"patronus/pkg/audit"
	"patronus/pkg/httpx"
	"patronus/pkg/storage"
)

// maxSessionBodyBytes bounds the (empty) POST body so an oversized upload is rejected up front
// (review: bound request sizes on every handler). This route carries no request body.
const maxSessionBodyBytes = 4 * 1024

// ChatSessionStore creates gateway-owned chat session records.
type ChatSessionStore interface {
	CreateChatSession(ctx context.Context, userID string) (storage.ChatSession, error)
}

// CreateChatSessionResponse is returned when a clean chat session is opened.
//
// It no longer echoes an identity. The old local_user_session_id field existed because the cookie was
// the only identity the client had, and it keyed the browser's localStorage off it; the client now
// learns who it is from GET /api/v1/auth/session, which is the one place that answer belongs.
type CreateChatSessionResponse struct {
	RequestID string              `json:"request_id"`
	Session   ChatSessionResponse `json:"session"`
}

// ChatSessionResponse is the browser-safe chat session shape.
type ChatSessionResponse struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Snippet      string `json:"snippet"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	MessageCount int    `json:"message_count"`
}

// CreateChatSession handles POST /api/chat/sessions.
func CreateChatSession(store ChatSessionStore) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		if request.ContentLength > maxSessionBodyBytes {
			_ = httpx.WriteError(response, request, http.StatusRequestEntityTooLarge, httpx.ErrorDetail{
				Code:           "request_too_large",
				Message:        "The request body is too large.",
				DataChanged:    false,
				SafeNextAction: "Retry without a request body.",
			})
			return
		}
		request.Body = http.MaxBytesReader(response, request.Body, maxSessionBodyBytes)
		user, authenticated := UserFromContext(request)
		if !authenticated {
			_ = httpx.WriteError(response, request, http.StatusUnauthorized, httpx.ErrorDetail{
				Code: DenialUnauthenticated, Message: "Sign in to continue.", SafeNextAction: "Sign in and retry.",
			})
			return
		}
		session, err := store.CreateChatSession(request.Context(), user.UserID)
		if err != nil {
			audit.Record(audit.Event{
				Action: "chat.session.create", Actor: user.UserID, Outcome: "error",
				RequestID: httpx.RequestID(request), Reason: "sqlite_unavailable",
			})
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code:           "sqlite_unavailable",
				Message:        "SQLite could not create a new chat session.",
				DataChanged:    false,
				SafeNextAction: "Check the configured SQLite path and gateway logs.",
			})
			return
		}

		audit.Record(audit.Event{
			Action: "chat.session.create", Actor: user.UserID, Outcome: "ok",
			RequestID: httpx.RequestID(request), Session: session.ID,
		})
		_ = httpx.WriteJSON(response, http.StatusCreated, CreateChatSessionResponse{
			RequestID: httpx.RequestID(request),
			Session:   toChatSessionResponse(session),
		})
	}
}

func toChatSessionResponse(session storage.ChatSession) ChatSessionResponse {
	return ChatSessionResponse{
		ID:           session.ID,
		Title:        session.Title,
		Snippet:      session.Snippet,
		CreatedAt:    formatAPITime(session.CreatedAt),
		UpdatedAt:    formatAPITime(session.UpdatedAt),
		MessageCount: session.MessageCount,
	}
}

func formatAPITime(value time.Time) string {
	return value.UTC().Format(time.RFC3339Nano)
}

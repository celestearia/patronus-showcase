package api

// Delete + archive for a chat session, ownership-scoped.
//
// Business purpose: the session browser's Delete and Archive must be DURABLE — a deleted or archived thread
// must stay that way across a reload. The client updates locally for instant feedback; these routes make it
// authoritative in SQLite.
// Criticality: MED — destructive (delete) + a persisted flag (archive), both strictly ownership-scoped so a
// caller can never touch (or even confirm the existence of) another local user's session.
// Interconnections: pkg/storage (via api.ChatPersistence, ownedSession), pkg/httpx.
import (
	"encoding/json"
	"net/http"

	"patronus/pkg/httpx"
)

// maxManageBodyBytes bounds the tiny archive body (untrusted browser POST).
const maxManageBodyBytes = 1024

// DeleteChatSessionHandler handles DELETE /api/chat/sessions/{id}: permanently remove a session the local user
// owns (and all its turns). An unknown or foreign id returns 404 via ownedSession — existence never leaks.
func DeleteChatSessionHandler(persistence ChatPersistence) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		session, ok := ownedSession(persistence, response, request)
		if !ok {
			return
		}
		if err := persistence.DeleteChatSession(request.Context(), session.ID); err != nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Could not delete the conversation.", SafeNextAction: "Retry shortly.",
			})
			return
		}
		_ = httpx.WriteJSON(response, http.StatusOK, map[string]string{"status": "deleted"})
	}
}

// ArchiveChatSession handles POST /api/chat/sessions/{id}/archive with {"archived": bool}: set or clear a
// session's archived flag (persisted) for a session the local user owns. The client sends the desired state.
func ArchiveChatSession(persistence ChatPersistence) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		session, ok := ownedSession(persistence, response, request)
		if !ok {
			return
		}
		var body struct {
			Archived bool `json:"archived"`
		}
		request.Body = http.MaxBytesReader(response, request.Body, maxManageBodyBytes)
		decoder := json.NewDecoder(request.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			_ = httpx.WriteError(response, request, http.StatusBadRequest, httpx.ErrorDetail{
				Code: "bad_request", Message: "Expected a JSON body {\"archived\": boolean}.", SafeNextAction: "Send a valid body.",
			})
			return
		}
		if err := persistence.SetChatSessionArchived(request.Context(), session.ID, body.Archived); err != nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Could not update the conversation.", SafeNextAction: "Retry shortly.",
			})
			return
		}
		_ = httpx.WriteJSON(response, http.StatusOK, map[string]bool{"archived": body.Archived})
	}
}

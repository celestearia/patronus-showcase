package api

// Cold-storage status + banner dismissal for a chat session.
//
// Business purpose: the client needs, on opening a chat, to know whether it was moved to cold storage (to show
// the persistent "restored from cold storage" banner) and to clear that banner once acknowledged.
// Criticality: MED - reads/writes one owned session flag; strictly ownership-scoped.
// Interconnections: pkg/storage (via api.ChatPersistence), pkg/httpx.
import (
	"net/http"
	"strings"

	"patronus/pkg/httpx"
	"patronus/pkg/storage"
)

// ChatSessionStatusResponse is the browser-safe cold-storage status of a session.
type ChatSessionStatusResponse struct {
	ID            string `json:"id"`
	Compressed    bool   `json:"compressed"`     // messages currently in cold storage (restored on next open)
	RestoreNotice bool   `json:"restore_notice"` // show the persistent "moved to cold storage" banner
	MessageCount  int    `json:"message_count"`
}

// ChatSessionStatus handles GET /api/chat/sessions/{id}: the owning user's cold-storage status for a session.
// A missing store, an unknown id, or a FOREIGN owner all return 404 — never leak another user's session.
func ChatSessionStatus(persistence ChatPersistence) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		session, ok := ownedSession(persistence, response, request)
		if !ok {
			return
		}
		_ = httpx.WriteJSON(response, http.StatusOK, ChatSessionStatusResponse{
			ID:            session.ID,
			Compressed:    session.Compressed,
			RestoreNotice: session.RestoreNotice,
			MessageCount:  session.MessageCount,
		})
	}
}

// DismissChatSessionNotice handles POST /api/chat/sessions/{id}/dismiss-notice: clear the restore banner for a
// session the local user owns.
func DismissChatSessionNotice(persistence ChatPersistence) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		session, ok := ownedSession(persistence, response, request)
		if !ok {
			return
		}
		if err := persistence.DismissRestoreNotice(request.Context(), session.ID); err != nil {
			_ = httpx.WriteError(response, request, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Could not update the session.", SafeNextAction: "Retry shortly.",
			})
			return
		}
		_ = httpx.WriteJSON(response, http.StatusOK, map[string]string{"status": "dismissed"})
	}
}

// ownedSession resolves the {id} path value to a session the caller owns, writing a 404 and returning ok=false
// otherwise (store down, blank/unknown id, no identity, or a session belonging to another user — all
// indistinguishable to the caller so existence never leaks).
//
// Ownership is now a user_id rather than a cookie, which is what makes a thread follow the person instead of
// the browser. The 404-for-everything rule is unchanged and is the important half: a 403 here would confirm
// that somebody else's session id exists.
func ownedSession(persistence ChatPersistence, response http.ResponseWriter, request *http.Request) (session storage.ChatSession, ok bool) {
	user, authenticated := UserFromContext(request)
	sessionID := strings.TrimSpace(request.PathValue("id"))
	if persistence == nil || sessionID == "" || !authenticated {
		_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
		return session, false
	}
	found, err := persistence.GetChatSession(request.Context(), sessionID)
	if err != nil || found.UserID != user.UserID {
		_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
		return session, false
	}
	return found, true
}

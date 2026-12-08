// Package api provides HTTP handlers for the Patronus API Gateway.
//
// BUSINESS PURPOSE: Expose HTTP API endpoints for User Settings management (Profile Info,
// Session Cache settings, Memory Settings, and Mass Deletion/Archival of Chat Threads).
//
// CRITICALITY LEVEL: HIGH - API Gateway user settings and thread management endpoints.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Patronus User Shell Frontend.
//   - Session Package: pkg/api/local_session.go.
//   - Audit Package: pkg/audit for logging bulk thread actions.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"patronus/pkg/audit"
	"patronus/pkg/httpx"
	"patronus/pkg/llm"
	"patronus/pkg/storage"
)

// Validation bounds for user-settable numeric fields (NASA bounded-input rule). The old handler wrote
// the request through verbatim, accepting negative cache sizes and unbounded context windows.
const (
	minCacheMB      = 0
	maxCacheMB      = 8192
	minContextToks  = 1024
	maxContextToks  = 131072
	maxProfileField = 256
)

var validRetention = map[string]bool{"24h": true, "7d": true, "never": true}
var validDisclosureLevel = map[string]bool{"full": true, "anonymized": true}

// UserProfile is the RESPONSE shape: who the engineer is, plus the two fields they own.
//
// The first three come from their ACCOUNT and are read-only on this route — see profileUpdate. They are
// still sent, because the sheet's whole job is to show the engineer their identity; what changed is that
// it now SHOWS it rather than asking them to retype what the gateway already knows.
//
// Configured is false until they save, which drives the onboarding prompt. It describes JobTitle and
// Location only: the identity exists from the moment the account does.
type UserProfile struct {
	DisplayName string `json:"display_name"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	JobTitle    string `json:"job_title"`
	Location    string `json:"location"`
	Configured  bool   `json:"configured"`
}

// profileUpdate is the REQUEST shape, and it is a DIFFERENT type on purpose: it can express only what
// this route may write. Reusing UserProfile would have accepted a display_name or an email and quietly
// dropped it, which is the worst of the three options — an engineer would believe they had renamed
// themselves. With the strict decoder below, sending one is a 400 that says where names are changed.
type profileUpdate struct {
	JobTitle string `json:"job_title"`
	Location string `json:"location"`
}

// ProfileStore persists the FSE's profile AND cache/memory prefs per USER (implemented by
// storage.SQLiteChatSessionStore). Kept as an interface so the handler stays testable with a fake.
type ProfileStore interface {
	GetFSEProfile(ctx context.Context, userID string) (storage.FSEProfile, error)
	UpsertFSEProfile(ctx context.Context, userID string, p storage.FSEProfile) error
	GetUserPrefs(ctx context.Context, userID string) (storage.UserPrefs, error)
	UpsertUserPrefs(ctx context.Context, userID string, prefs storage.UserPrefs) error
	// Thread management (the Threads tab operates on the user's REAL chat_sessions, ownership-scoped).
	ListChatSessions(ctx context.Context, userID string, limit int) ([]storage.ChatSession, error)
	GetChatSession(ctx context.Context, sessionID string) (storage.ChatSession, error)
	SetChatSessionArchived(ctx context.Context, sessionID string, archived bool) error
	DeleteChatSession(ctx context.Context, sessionID string) error
	ReadSessionMessages(ctx context.Context, sessionID string) ([]storage.DisplayMessage, error)
}

// ExportedThread is one thread's content in a bulk export (the user's OWN chat data).
type ExportedThread struct {
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Messages []ExportedMessage `json:"messages"`
}

// ExportedMessage is one turn in an exported thread.
type ExportedMessage struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

// toThreadMetadata maps a stored session to the Threads-tab summary shape.
func toThreadMetadata(s storage.ChatSession) ChatThreadMetadata {
	return ChatThreadMetadata{ID: s.ID, Title: s.Title, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, MessageCnt: s.MessageCount, IsArchived: s.Archived}
}

// ResponseCache is the semantic answer cache the chat path checks/stores and the settings govern
// (size/retention/purge). Implemented by cache.SemanticCache; an interface so a nil cache degrades gracefully
// and tests can fake it.
type ResponseCache interface {
	Get(bucket, query string) (llm.Answer, bool)
	Put(bucket, query string, answer llm.Answer)
	Configure(maxSize, maxBytes int, ttl time.Duration)
	Purge() time.Time
}

// cacheConfigFromPrefs translates the user's cache prefs into the cache's knobs: a fixed entry safety-cap, a
// byte budget from the MB setting, and a TTL from the retention ("never" => 0 = no expiry).
func cacheConfigFromPrefs(p storage.UserPrefs) (maxSize, maxBytes int, ttl time.Duration) {
	maxBytes = p.CacheMaxMB * 1024 * 1024
	switch p.CacheRetention {
	case "24h":
		ttl = 24 * time.Hour
	case "never":
		ttl = 0
	default: // "7d"
		ttl = 7 * 24 * time.Hour
	}
	return 2000, maxBytes, ttl
}

// toAPICache / toAPIMemory / prefs mapping between the wire shapes and the stored UserPrefs.
func toAPICache(p storage.UserPrefs) UserCacheSettings {
	return UserCacheSettings{MaxCacheMB: p.CacheMaxMB, Retention: p.CacheRetention, LastPurgedAt: p.CacheLastPurged}
}

func toAPIMemory(p storage.UserPrefs) UserMemorySettings {
	return UserMemorySettings{SemanticMemoryEnabled: p.SemanticMemoryEnabled, EntityDisclosureLevel: p.EntityDisclosureLevel, ContextWindowTokens: p.ContextWindowTokens}
}

// toAPIProfile / toStoreProfile map between the wire shapes and the storage row. They are asymmetric
// because the route is: identity comes OUT of the account, and only job title and location go IN.
func toAPIProfile(p storage.FSEProfile) UserProfile {
	return UserProfile{
		DisplayName: p.DisplayName, Username: p.Username, Email: p.Email,
		JobTitle: p.JobTitle, Location: p.Location, Configured: p.Configured,
	}
}

func toStoreProfile(p profileUpdate) storage.FSEProfile {
	return storage.FSEProfile{JobTitle: p.JobTitle, Location: p.Location}
}

// UserCacheSettings represents local session cache configuration.
type UserCacheSettings struct {
	MaxCacheMB   int    `json:"max_cache_mb"`
	Retention    string `json:"retention"` // "24h" | "7d" | "never"
	LastPurgedAt string `json:"last_purged_at"`
}

// UserMemorySettings represents conversational memory and disclosure settings.
//
// NOTE: EntityDisclosureLevel is currently a STORED PREFERENCE ONLY — it is validated and persisted
// but NOT yet enforced by the retrieval/disclosure path, so "anonymized" does not yet anonymize
// customer entities. Enforcement in the entity-disclosure flow is a tracked follow-up; until then the
// UI must not present this as an active privacy control. (Do not claim behavior the code lacks.)
type UserMemorySettings struct {
	SemanticMemoryEnabled bool   `json:"semantic_memory_enabled"`
	EntityDisclosureLevel string `json:"entity_disclosure_level"` // "full" | "anonymized" (stored, not yet enforced)
	ContextWindowTokens   int    `json:"context_window_tokens"`
}

// validateSettingsUpdate checks any provided sections against enum/bounds before they are applied.
// nil sections are skipped (partial update). Returns a human-readable reason on the first violation.
func validateSettingsUpdate(profile *profileUpdate, cache *UserCacheSettings, memory *UserMemorySettings) error {
	if profile != nil {
		for _, f := range []string{profile.JobTitle, profile.Location} {
			if len(f) > maxProfileField {
				return fmt.Errorf("profile field exceeds %d characters", maxProfileField)
			}
		}
	}
	if cache != nil {
		if cache.MaxCacheMB < minCacheMB || cache.MaxCacheMB > maxCacheMB {
			return fmt.Errorf("max_cache_mb must be between %d and %d", minCacheMB, maxCacheMB)
		}
		if !validRetention[cache.Retention] {
			return fmt.Errorf("retention must be one of 24h, 7d, never")
		}
	}
	if memory != nil {
		if !validDisclosureLevel[memory.EntityDisclosureLevel] {
			return fmt.Errorf("entity_disclosure_level must be 'full' or 'anonymized'")
		}
		if memory.ContextWindowTokens < minContextToks || memory.ContextWindowTokens > maxContextToks {
			return fmt.Errorf("context_window_tokens must be between %d and %d", minContextToks, maxContextToks)
		}
	}
	return nil
}

// ChatThreadMetadata represents a chat thread summary for bulk management.
type ChatThreadMetadata struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	MessageCnt int       `json:"message_count"`
	IsArchived bool      `json:"is_archived"`
}

// BulkThreadActionRequest represents a bulk delete, archive, or export request payload.
type BulkThreadActionRequest struct {
	ThreadIDs []string `json:"thread_ids"`
	Action    string   `json:"action"` // "archive" | "delete" | "export"
}

// BulkThreadActionResponse represents the HTTP response for bulk thread operations.
type BulkThreadActionResponse struct {
	OK            bool             `json:"ok"`
	Error         string           `json:"error,omitempty"`
	Action        string           `json:"action"`
	AffectedCount int              `json:"affected_count"`
	ThreadIDs     []string         `json:"thread_ids,omitempty"`
	Export        []ExportedThread `json:"export,omitempty"` // populated for action "export" (the client downloads it)
}

// userAudit records a user-settings event attributed to the authenticated user and the request id.
//
// The actor is the OPAQUE USER ID and never the email or display name, both of which this handler has
// in hand. pkg/obs permits any enum-shaped token for a KindID, and an email is enum-shaped, so a
// well-meant "attribute it to the person" would write an address into the audit stream rather than have
// it dropped.
//
// `reason` is a token from a closed set, not free text — see pkg/audit on why the old free-form Detail
// was removed rather than re-documented.
func userAudit(r *http.Request, action, outcome, reason string) {
	actor := ""
	if user, ok := UserFromContext(r); ok {
		actor = user.UserID
	}
	audit.Record(audit.Event{
		Action:    action,
		Actor:     actor,
		Outcome:   outcome,
		RequestID: httpx.RequestID(r),
		Reason:    reason,
	})
}

// userAuditCount records a bulk action's magnitude. A count is a magnitude, not an identifier: it says
// how much was touched without naming any of it.
func userAuditCount(r *http.Request, action, outcome string, count int) {
	actor := ""
	if user, ok := UserFromContext(r); ok {
		actor = user.UserID
	}
	audit.Record(audit.Event{
		Action:    action,
		Actor:     actor,
		Outcome:   outcome,
		RequestID: httpx.RequestID(r),
		Count:     count,
	})
}

// callerID returns the authenticated user's id, writing a 401 and reporting false when there is none.
//
// Every handler here runs behind RequireUser, so the false branch is a wiring check rather than an
// expected path. It is still written: these routes read and MUTATE one user's threads, prefs and
// profile, and an empty owner reaching the store would be one missing WHERE value away from touching
// somebody else's.
func (h *UserSettingsHandler) callerID(w http.ResponseWriter, r *http.Request) (string, bool) {
	user, ok := UserFromContext(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "error": "Sign in to continue.", "code": DenialUnauthenticated,
		})
		return "", false
	}
	return user.UserID, true
}

// UserSettingsHandler handles User Settings HTTP API endpoints. Profile AND cache/memory prefs are persisted
// per local user session via the store; the cache is (re)configured + purged through this handler. (The Threads
// tab remains the in-memory demo — a tracked separate cleanup, since the real threads live in chat_sessions.)
type UserSettingsHandler struct {
	profiles ProfileStore
	cache    ResponseCache
}

// NewUserSettingsHandler initializes the handler with the per-user store and the response cache it governs
// (cache may be nil — the settings still persist, they just don't reconfigure a cache).
func NewUserSettingsHandler(profiles ProfileStore, cache ResponseCache) *UserSettingsHandler {
	return &UserSettingsHandler{profiles: profiles, cache: cache}
}

// HandleSettings dispatches GET /api/v1/user/settings (read) and POST (update) on the single route,
// so the server mux can register one pattern. Any other method gets 405.
func (h *UserSettingsHandler) HandleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.HandleGetSettings(w, r)
	case http.MethodPost:
		h.HandleUpdateSettings(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleGetSettings handles GET /api/v1/user/settings.
func (h *UserSettingsHandler) HandleGetSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setSecureHeaders(w)
	lus, ok := h.callerID(w, r)
	if !ok {
		return
	}
	prefs := h.loadPrefs(r.Context(), lus)

	json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"profile": h.loadProfile(r.Context(), lus),
		"cache":   toAPICache(prefs),
		"memory":  toAPIMemory(prefs),
		"threads": h.loadThreads(r.Context(), lus), // the user's REAL chat_sessions
	})
}

// loadThreads returns the user's real chat sessions as Threads-tab summaries (newest first, ownership-scoped by
// the store's per-session query). Empty on a nil store / error — the tab just shows no threads.
func (h *UserSettingsHandler) loadThreads(ctx context.Context, lus string) []ChatThreadMetadata {
	if h.profiles == nil {
		return []ChatThreadMetadata{}
	}
	sessions, err := h.profiles.ListChatSessions(ctx, lus, 200)
	if err != nil {
		return []ChatThreadMetadata{}
	}
	out := make([]ChatThreadMetadata, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, toThreadMetadata(s))
	}
	return out
}

// loadProfile returns the caller's per-session profile, or a zero (unconfigured) profile when nothing is saved
// or the store is unavailable — fail-safe, so the client just shows the "set up your profile" prompt.
func (h *UserSettingsHandler) loadProfile(ctx context.Context, lus string) UserProfile {
	if h.profiles == nil {
		return UserProfile{}
	}
	p, err := h.profiles.GetFSEProfile(ctx, lus)
	if err != nil {
		return UserProfile{}
	}
	return toAPIProfile(p)
}

// loadPrefs returns the caller's per-session cache/memory prefs, or defaults when nothing is saved / no store.
func (h *UserSettingsHandler) loadPrefs(ctx context.Context, lus string) storage.UserPrefs {
	if h.profiles == nil {
		return storage.DefaultUserPrefs()
	}
	prefs, err := h.profiles.GetUserPrefs(ctx, lus)
	if err != nil {
		return storage.DefaultUserPrefs()
	}
	return prefs
}

// HandleUpdateSettings handles POST /api/v1/user/settings.
func (h *UserSettingsHandler) HandleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setSecureHeaders(w)

	var payload struct {
		Profile *profileUpdate      `json:"profile,omitempty"`
		Cache   *UserCacheSettings  `json:"cache,omitempty"`
		Memory  *UserMemorySettings `json:"memory,omitempty"`
	}

	// STRICT, so writing a name here fails loudly. profileUpdate cannot express display_name/email, and
	// a tolerant decoder would accept one and drop it — leaving somebody convinced they had renamed
	// themselves while the account, the directory and their email sign-off all still said otherwise.
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"ok": false,
			"error": "Invalid request body. Name, username and email belong to your account — change them in Operator › Access › People."})
		return
	}

	// Reject out-of-range / invalid enums BEFORE mutating stored state.
	if err := validateSettingsUpdate(payload.Profile, payload.Cache, payload.Memory); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		userAudit(r, "user.settings.update", "denied", "invalid_input")
		return
	}

	lus, ok := h.callerID(w, r)
	if !ok {
		return
	}
	savedProfile := h.loadProfile(r.Context(), lus)
	if payload.Profile != nil {
		if h.profiles == nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "profile store unavailable"})
			userAudit(r, "user.settings.update", "error", "profile_store_unavailable")
			return
		}
		if err := h.profiles.UpsertFSEProfile(r.Context(), lus, toStoreProfile(*payload.Profile)); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "could not save profile"})
			userAudit(r, "user.settings.update", "error", "profile_persist_failed")
			return
		}
		// Re-read rather than echo the request: the response has to carry the ACCOUNT identity the
		// request never contained, and a hand-assembled reply is how a response drifts from what was
		// actually stored.
		savedProfile = h.loadProfile(r.Context(), lus)
	}

	prefs := h.loadPrefs(r.Context(), lus)
	if payload.Cache != nil || payload.Memory != nil {
		if payload.Cache != nil {
			// LastPurgedAt is server-owned (set by the purge endpoint) — never taken from the client payload.
			prefs.CacheMaxMB = payload.Cache.MaxCacheMB
			prefs.CacheRetention = payload.Cache.Retention
		}
		if payload.Memory != nil {
			prefs.SemanticMemoryEnabled = payload.Memory.SemanticMemoryEnabled
			prefs.EntityDisclosureLevel = payload.Memory.EntityDisclosureLevel
			prefs.ContextWindowTokens = payload.Memory.ContextWindowTokens
		}
		if h.profiles != nil {
			if err := h.profiles.UpsertUserPrefs(r.Context(), lus, prefs); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "could not save settings"})
				userAudit(r, "user.settings.update", "error", "prefs_persist_failed")
				return
			}
		}
		h.reconfigureCache(prefs) // apply the new size/retention to the live cache immediately
	}

	userAudit(r, "user.settings.update", "ok", "settings_updated")

	json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"profile": savedProfile,
		"cache":   toAPICache(prefs),
		"memory":  toAPIMemory(prefs),
	})
}

// reconfigureCache pushes the user's cache prefs onto the live cache (no-op when there is no cache).
func (h *UserSettingsHandler) reconfigureCache(prefs storage.UserPrefs) {
	if h.cache == nil {
		return
	}
	maxSize, maxBytes, ttl := cacheConfigFromPrefs(prefs)
	h.cache.Configure(maxSize, maxBytes, ttl)
}

// HandlePurgeCache handles POST /api/v1/user/cache/purge.
func (h *UserSettingsHandler) HandlePurgeCache(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setSecureHeaders(w)
	lus, ok := h.callerID(w, r)
	if !ok {
		return
	}

	// Actually EMPTY the semantic response cache (single-user local instance), then record when.
	purgedAt := time.Now()
	if h.cache != nil {
		purgedAt = h.cache.Purge()
	}
	stamp := purgedAt.Format(time.RFC3339)

	// Persist the purge time on the user's prefs so "Last purged" survives a reload (best-effort; the purge
	// itself already happened).
	if h.profiles != nil {
		prefs := h.loadPrefs(r.Context(), lus)
		prefs.CacheLastPurged = stamp
		_ = h.profiles.UpsertUserPrefs(r.Context(), lus, prefs)
	}

	userAudit(r, "user.cache.purge", "ok", "cache_purged")

	json.NewEncoder(w).Encode(map[string]any{
		"ok":             true,
		"last_purged_at": stamp,
	})
}

// HandleBulkThreadAction handles POST /api/v1/user/threads/bulk (Mass Deletion & Archival).
func (h *UserSettingsHandler) HandleBulkThreadAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setSecureHeaders(w)

	var req BulkThreadActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.ThreadIDs) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(BulkThreadActionResponse{OK: false, Error: "Missing or invalid 'thread_ids' in JSON payload"})
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "delete" && action != "archive" && action != "export" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(BulkThreadActionResponse{OK: false, Error: "Action must be 'delete', 'archive', or 'export'"})
		return
	}

	lus, ok := h.callerID(w, r)
	if !ok {
		return
	}
	affectedCount := 0
	var exported []ExportedThread
	for _, id := range req.ThreadIDs {
		if h.profiles == nil {
			break
		}
		// Ownership: only act on sessions that belong to THIS user — a foreign/unknown id is silently skipped
		// (never mutated, never confirmed to exist), mirroring the 404-scoped session routes.
		s, err := h.profiles.GetChatSession(r.Context(), id)
		if err != nil || s.UserID != lus {
			continue
		}
		switch action {
		case "archive":
			if err := h.profiles.SetChatSessionArchived(r.Context(), id, true); err == nil {
				affectedCount++
			}
		case "delete":
			if err := h.profiles.DeleteChatSession(r.Context(), id); err == nil {
				affectedCount++
			}
		case "export":
			exported = append(exported, h.exportThread(r.Context(), s))
			affectedCount++
		}
	}

	// Detail is a PII-free count, not the raw thread ids (audit.go: callers must keep Detail PII-free,
	// and client-supplied ids are free text).
	userAuditCount(r, "user.threads.bulk_"+action, "ok", affectedCount)

	json.NewEncoder(w).Encode(BulkThreadActionResponse{
		OK:            true,
		Action:        action,
		AffectedCount: affectedCount,
		ThreadIDs:     req.ThreadIDs,
		Export:        exported,
	})
}

// exportThread gathers one owned session's turns into a downloadable shape (the user's own chat data).
func (h *UserSettingsHandler) exportThread(ctx context.Context, s storage.ChatSession) ExportedThread {
	et := ExportedThread{ID: s.ID, Title: s.Title}
	msgs, err := h.profiles.ReadSessionMessages(ctx, s.ID)
	if err != nil {
		return et
	}
	for _, m := range msgs {
		et.Messages = append(et.Messages, ExportedMessage{Role: m.Role, Content: m.Content, CreatedAt: m.CreatedAt})
	}
	return et
}

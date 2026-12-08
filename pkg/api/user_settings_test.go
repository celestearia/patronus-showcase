// Package api_test provides unit tests for API Gateway handlers.
//
// BUSINESS PURPOSE: Validate User Settings HTTP API endpoints, Profile Info, Session Cache purge,
// Memory settings updates, and Mass Thread Deletion/Archival.
//
// CRITICALITY LEVEL: HIGH - API Gateway test suite.
package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"patronus/pkg/authz"
	"strings"
	"testing"
	"time"

	"patronus/pkg/api"
	"patronus/pkg/storage"
)

// fakeProfileStore is an in-memory api.ProfileStore for handler tests.
type fakeProfileStore struct {
	profiles  map[string]storage.FSEProfile
	prefs     map[string]storage.UserPrefs
	sessions  map[string]storage.ChatSession
	messages  map[string][]storage.DisplayMessage
	getErr    error
	upsertErr error
}

func newFakeProfileStore() *fakeProfileStore {
	return &fakeProfileStore{
		profiles: map[string]storage.FSEProfile{},
		prefs:    map[string]storage.UserPrefs{},
		sessions: map[string]storage.ChatSession{},
		messages: map[string][]storage.DisplayMessage{},
	}
}

func (f *fakeProfileStore) ListChatSessions(_ context.Context, userID string, _ int) ([]storage.ChatSession, error) {
	var out []storage.ChatSession
	for _, s := range f.sessions {
		if s.UserID == userID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeProfileStore) GetChatSession(_ context.Context, id string) (storage.ChatSession, error) {
	if s, ok := f.sessions[id]; ok {
		return s, nil
	}
	return storage.ChatSession{}, errNotFound
}

func (f *fakeProfileStore) SetChatSessionArchived(_ context.Context, id string, archived bool) error {
	s, ok := f.sessions[id]
	if !ok {
		return errNotFound
	}
	s.Archived = archived
	f.sessions[id] = s
	return nil
}

func (f *fakeProfileStore) DeleteChatSession(_ context.Context, id string) error {
	delete(f.sessions, id)
	return nil
}

func (f *fakeProfileStore) ReadSessionMessages(_ context.Context, id string) ([]storage.DisplayMessage, error) {
	return f.messages[id], nil
}

var errNotFound = errors.New("not found")

func (f *fakeProfileStore) GetFSEProfile(_ context.Context, lus string) (storage.FSEProfile, error) {
	if f.getErr != nil {
		return storage.FSEProfile{}, f.getErr
	}
	return f.profiles[lus], nil
}

// UpsertFSEProfile writes ONLY the fields the real store has columns for. It used to replace the whole
// row, which no real upsert can do since v12 moved identity to `users` — and a fake that can do what the
// store cannot is how a test stays green over a broken contract (the lesson from the TUI's stub).
func (f *fakeProfileStore) UpsertFSEProfile(_ context.Context, lus string, p storage.FSEProfile) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	saved := f.profiles[lus] // keeps the identity, which this route may not touch
	saved.JobTitle, saved.Location, saved.Configured = p.JobTitle, p.Location, true
	f.profiles[lus] = saved
	return nil
}

func (f *fakeProfileStore) GetUserPrefs(_ context.Context, lus string) (storage.UserPrefs, error) {
	if p, ok := f.prefs[lus]; ok {
		return p, nil
	}
	return storage.DefaultUserPrefs(), nil
}

func (f *fakeProfileStore) UpsertUserPrefs(_ context.Context, lus string, prefs storage.UserPrefs) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	prefs.Configured = true
	f.prefs[lus] = prefs
	return nil
}

// postSettings marshals the update payload and runs it through HandleUpdateSettings.
func postSettings(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(payload)
	req := ownerCookie(httptest.NewRequest(http.MethodPost, "/api/v1/user/settings", bytes.NewReader(body)))
	rec := httptest.NewRecorder()
	asOwner(api.NewUserSettingsHandler(newFakeProfileStore(), nil).HandleUpdateSettings)(rec, req)
	return rec
}

// Regression: the old handler wrote request values through verbatim (negative cache, unbounded
// context window, arbitrary enums). Each invalid section must now be rejected with 400.
func TestUserSettings_UpdateRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name    string
		payload map[string]any
	}{
		{"negative cache", map[string]any{"cache": map[string]any{"max_cache_mb": -5, "retention": "7d"}}},
		{"cache over cap", map[string]any{"cache": map[string]any{"max_cache_mb": 99999, "retention": "7d"}}},
		{"bad retention enum", map[string]any{"cache": map[string]any{"max_cache_mb": 100, "retention": "forever"}}},
		{"bad disclosure enum", map[string]any{"memory": map[string]any{"entity_disclosure_level": "sometimes", "context_window_tokens": 16384}}},
		{"context tokens too low", map[string]any{"memory": map[string]any{"entity_disclosure_level": "full", "context_window_tokens": 10}}},
		{"context tokens too high", map[string]any{"memory": map[string]any{"entity_disclosure_level": "full", "context_window_tokens": 10000000}}},
	}
	for _, c := range cases {
		rec := postSettings(t, c.payload)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d", c.name, rec.Code)
		}
	}
}

func TestUserSettings_UpdateAcceptsValidPartial(t *testing.T) {
	rec := postSettings(t, map[string]any{
		"cache": map[string]any{"max_cache_mb": 250, "retention": "24h"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid partial update should be 200, got %d", rec.Code)
	}
}

func TestUserSettings_HandleGetSettings(t *testing.T) {
	handler := api.NewUserSettingsHandler(newFakeProfileStore(), nil)

	req := ownerCookie(httptest.NewRequest(http.MethodGet, "/api/v1/user/settings", nil))
	rec := httptest.NewRecorder()

	asOwner(handler.HandleGetSettings)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if resp["ok"] != true {
		t.Errorf("expected ok true, got %v", resp["ok"])
	}
}

func TestUserSettings_HandlePurgeCache(t *testing.T) {
	handler := api.NewUserSettingsHandler(newFakeProfileStore(), nil)

	req := ownerCookie(httptest.NewRequest(http.MethodPost, "/api/v1/user/cache/purge", nil))
	rec := httptest.NewRecorder()

	asOwner(handler.HandlePurgeCache)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if resp["last_purged_at"] == "" {
		t.Errorf("expected valid last_purged_at string")
	}
}

const bulkOwner = "usr_owner0123456789abcdef01234567"

// settingsToken is shape-valid so the gate's pre-filter lets it through to the fake reader.
const settingsToken = "pas_" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// asOwner wraps a user-settings handler behind a REAL auth gate resolving to bulkOwner.
//
// These routes read and MUTATE one person's threads, so driving them through the gate rather than
// injecting an id keeps the ownership scoping honest: if the gate stopped resolving, these tests would
// fail rather than quietly testing a handler nothing reaches.
func asOwner(h http.HandlerFunc) http.HandlerFunc {
	gate := api.NewAuthGate(fakeAuthSessions{user: storage.AuthSession{
		UserID: bulkOwner, RoleName: authz.RoleUser, DisplayName: "Owner", ExpiresAt: time.Now().Add(time.Hour),
	}}, false)
	return gate.RequireUser(h)
}

func ownerCookie(req *http.Request) *http.Request {
	req.AddCookie(&http.Cookie{Name: api.AuthCookieName, Value: settingsToken})
	return req
}

// postBulk runs a bulk thread action as the owner and returns the decoded response.
func postBulk(t *testing.T, h *api.UserSettingsHandler, action string, ids []string) api.BulkThreadActionResponse {
	t.Helper()
	body, _ := json.Marshal(api.BulkThreadActionRequest{ThreadIDs: ids, Action: action})
	req := ownerCookie(httptest.NewRequest(http.MethodPost, "/api/v1/user/threads/bulk", bytes.NewReader(body)))
	rec := httptest.NewRecorder()
	asOwner(h.HandleBulkThreadAction)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk %s: status %d", action, rec.Code)
	}
	var resp api.BulkThreadActionResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp
}

// Bulk delete acts on the caller's REAL sessions and is OWNERSHIP-SCOPED: a thread owned by another local
// session is never deleted (or even confirmed to exist).
func TestUserSettings_BulkThreadAction_DeleteOwnershipScoped(t *testing.T) {
	store := newFakeProfileStore()
	store.sessions["mine"] = storage.ChatSession{ID: "mine", UserID: bulkOwner, Title: "Mine"}
	store.sessions["theirs"] = storage.ChatSession{ID: "theirs", UserID: "usr_other0123456789abcdef01234567", Title: "Theirs"}
	h := api.NewUserSettingsHandler(store, nil)

	resp := postBulk(t, h, "delete", []string{"mine", "theirs"})
	if resp.AffectedCount != 1 {
		t.Errorf("only the owned thread should be deleted, affected=%d", resp.AffectedCount)
	}
	if _, ok := store.sessions["mine"]; ok {
		t.Error("the owned thread must be deleted")
	}
	if _, ok := store.sessions["theirs"]; !ok {
		t.Error("a foreign thread must NOT be deleted (ownership scoping)")
	}
}

// Bulk archive flags the real session; export returns the thread's actual messages for download.
func TestUserSettings_BulkThreadAction_ArchiveAndExport(t *testing.T) {
	store := newFakeProfileStore()
	store.sessions["s1"] = storage.ChatSession{ID: "s1", UserID: bulkOwner, Title: "T1"}
	store.messages["s1"] = []storage.DisplayMessage{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}}
	h := api.NewUserSettingsHandler(store, nil)

	if resp := postBulk(t, h, "archive", []string{"s1"}); resp.AffectedCount != 1 || !store.sessions["s1"].Archived {
		t.Errorf("archive must set the flag on the real session, resp=%+v archived=%v", resp, store.sessions["s1"].Archived)
	}

	resp := postBulk(t, h, "export", []string{"s1"})
	if len(resp.Export) != 1 || resp.Export[0].ID != "s1" || len(resp.Export[0].Messages) != 2 {
		t.Errorf("export must return the thread's real messages, got %+v", resp.Export)
	}
}

// THE REPORTED GAP, at the route: User settings showed blank Name/Email/Role boxes asking for details
// the gateway already held, while the operator directory showed different values — two identities per
// person, and the one that signed customer email drafts was the copy nobody had filled in.
//
// The route now READS identity from the account and WRITES only what the engineer owns. Both halves are
// asserted, because either one alone leaves the duplication reachable.
func TestUserSettings_ProfileIdentityIsReadOnlyAndComesFromTheAccount(t *testing.T) {
	store := newFakeProfileStore()
	// What the account says. The fake returns this composed view, as the real store's LEFT JOIN against
	// `users` does.
	store.profiles[bulkOwner] = storage.FSEProfile{
		DisplayName: "Aria Celeste", Username: "aceleste", Email: "aria@example.test",
	}
	handler := api.NewUserSettingsHandler(store, nil)

	// GET carries the identity even though no profile was ever saved.
	rec := httptest.NewRecorder()
	asOwner(handler.HandleGetSettings)(rec, ownerCookie(httptest.NewRequest(http.MethodGet, "/api/v1/user/settings", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"display_name":"Aria Celeste"`, `"username":"aceleste"`, `"email":"aria@example.test"`} {
		if !strings.Contains(body, want) {
			t.Errorf("GET response is missing %s: %s", want, body)
		}
	}
	if strings.Contains(body, `"configured":true`) {
		t.Error("an unsaved profile must report configured=false, so the onboarding prompt still fires")
	}

	// A write that tries to set a NAME is refused, not silently dropped — the one outcome that would
	// leave somebody believing they had renamed themselves.
	rec = updateSettings(t, store, `{"profile":{"display_name":"Someone Else","job_title":"FSE","location":"EMEA"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("writing display_name = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Access") {
		t.Errorf("the refusal does not say where names ARE changed: %s", rec.Body.String())
	}
	if store.profiles[bulkOwner].JobTitle != "" {
		t.Errorf("a refused write still reached the store: %#v", store.profiles[bulkOwner])
	}

	// The engineer's own fields save, and the response carries the account identity back.
	rec = updateSettings(t, store, `{"profile":{"job_title":"Field Service Engineer","location":"EMEA / POD-1"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	saved := store.profiles[bulkOwner]
	if saved.JobTitle != "Field Service Engineer" || saved.Location != "EMEA / POD-1" {
		t.Errorf("the engineer's fields did not persist: %#v", saved)
	}
	if saved.DisplayName != "Aria Celeste" {
		t.Errorf("the upsert disturbed the account identity: %#v", saved)
	}
}

// updateSettings posts a RAW body (not a marshalled map) against a caller-supplied store, so a test can
// send a field the request type cannot express and watch it be refused.
func updateSettings(t *testing.T, store api.ProfileStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := ownerCookie(httptest.NewRequest(http.MethodPost, "/api/v1/user/settings", bytes.NewReader([]byte(body))))
	rec := httptest.NewRecorder()
	asOwner(api.NewUserSettingsHandler(store, nil).HandleUpdateSettings)(rec, req)
	return rec
}

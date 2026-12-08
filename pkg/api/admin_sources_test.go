// Brutal table over the Admin sources endpoint, written as "assume it is wrong".
//
// Two properties carry the weight. A provider with NO CONNECTOR must be refused at the moment an operator
// asks, with a sentence saying what it would take — not accepted and then failed later by a fetch that
// cannot explain itself. And an activation must not be able to widen outbound reach by writing a row: the
// base URL is held to the provider's host policy before it is stored.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"patronus/pkg/source"
	"patronus/pkg/storage"
)

type stubSourceStore struct {
	rows     map[string]storage.SourceActivation
	readErr  error
	written  []storage.SourceActivation
	writeErr error
}

func newStubSourceStore() *stubSourceStore {
	return &stubSourceStore{rows: map[string]storage.SourceActivation{}}
}

func (s *stubSourceStore) SourceActivations(context.Context) (map[string]storage.SourceActivation, error) {
	return s.rows, s.readErr
}

func (s *stubSourceStore) SetSourceActivation(_ context.Context, id string, active bool, baseURL string) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	s.written = append(s.written, storage.SourceActivation{ProviderID: id, Active: active, BaseURL: baseURL})
	s.rows[id] = storage.SourceActivation{ProviderID: id, Active: active, BaseURL: baseURL}
	return nil
}

func getSources(t *testing.T, h *AdminSourcesHandler) (*httptest.ResponseRecorder, SourcesResponse) {
	t.Helper()
	recorder := httptest.NewRecorder()
	h.HandleSources(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/sources", nil))
	var page SourcesResponse
	_ = json.Unmarshal(recorder.Body.Bytes(), &page)
	return recorder, page
}

func activate(t *testing.T, h *AdminSourcesHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/sources/activate", strings.NewReader(body))
	h.HandleActivate(recorder, request)
	return recorder
}

func viewOf(page SourcesResponse, id string) (SourceView, bool) {
	for _, view := range page.Sources {
		if view.ID == id {
			return view, true
		}
	}
	return SourceView{}, false
}

// TestSources_ListsEveryProviderIncludingTheUnbuiltOnes: an operator should be able to see what the system
// is designed to take, not only what happens to be finished.
func TestSources_ListsEveryProviderIncludingTheUnbuiltOnes(t *testing.T) {
	_, page := getSources(t, NewAdminSourcesHandler(newStubSourceStore()))
	for _, id := range []string{"document", "salesforce", "outlook", "zendesk", "zammad", "glpi"} {
		view, ok := viewOf(page, id)
		if !ok {
			t.Fatalf("provider %q missing from the listing", id)
		}
		if view.Label == "" || view.Kind == "" {
			t.Errorf("provider %q is unrenderable: %+v", id, view)
		}
		if view.ChunkSources == nil || view.HostSuffixes == nil {
			t.Errorf("provider %q serialises a null slice the client would have to guard", id)
		}
	}
	// The four ticketing systems must share a kind, which is what lets them share every retrieval rule.
	for _, id := range []string{"salesforce", "zendesk", "zammad", "glpi"} {
		view, _ := viewOf(page, id)
		if view.Kind != "case" {
			t.Errorf("provider %q has kind %q, want case", id, view.Kind)
		}
	}
	// An unbuilt provider says so, and says what it would take.
	zendesk, _ := viewOf(page, "zendesk")
	if zendesk.Implemented {
		t.Error("zendesk reports a connector it does not have")
	}
	if !strings.Contains(zendesk.Reason, "connector") {
		t.Errorf("zendesk reason = %q, want it to explain what is missing", zendesk.Reason)
	}
	salesforce, _ := viewOf(page, "salesforce")
	if !salesforce.Implemented || salesforce.Reason != "" {
		t.Errorf("salesforce should be activatable: %+v", salesforce)
	}
}

// TestSources_ActivatingSomethingUnbuiltIsRefusedNow is the point of Activatable: the refusal happens where
// it can be explained, not inside a connector that does not exist.
func TestSources_ActivatingSomethingUnbuiltIsRefusedNow(t *testing.T) {
	store := newStubSourceStore()
	handler := NewAdminSourcesHandler(store)
	recorder := activate(t, handler, `{"id":"zendesk","active":true}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d, want 400", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "connector") {
		t.Errorf("body = %s, want it to say a connector is missing", recorder.Body.String())
	}
	if len(store.written) != 0 {
		t.Fatalf("a refused activation was written anyway: %+v", store.written)
	}
}

// TestSources_DeactivationIsNeverBlocked: switching something OFF must not be gated by the check that stops
// you switching it on, or a row written by an older build becomes impossible to clear.
func TestSources_DeactivationIsNeverBlocked(t *testing.T) {
	store := newStubSourceStore()
	store.rows["zendesk"] = storage.SourceActivation{ProviderID: "zendesk", Active: true}
	recorder := activate(t, NewAdminSourcesHandler(store), `{"id":"zendesk","active":false}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("HTTP %d deactivating an unbuilt provider, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if len(store.written) != 1 || store.written[0].Active {
		t.Fatalf("deactivation not recorded: %+v", store.written)
	}
}

// TestSources_BaseURLCannotWidenOutboundReach. An activation writes a row; it must not be a way to point a
// vendor connector at a host its policy forbids.
func TestSources_BaseURLIsHeldToTheHostPolicy(t *testing.T) {
	cases := []struct {
		name, body string
		wantStatus int
		wantIn     string
	}{
		{"a vendor provider may use its own domain", `{"id":"salesforce","active":true,"base_url":"https://acme.my.salesforce.com"}`, http.StatusOK, ""},
		{"a vendor provider with no url uses the vendor host", `{"id":"salesforce","active":true}`, http.StatusOK, ""},
		{"a vendor provider may NOT be redirected elsewhere", `{"id":"salesforce","active":true,"base_url":"https://evil.example.com"}`, http.StatusBadRequest, "allow-list"},
		{"http is refused for a real host", `{"id":"salesforce","active":true,"base_url":"http://acme.my.salesforce.com"}`, http.StatusBadRequest, "https"},
		{"an ip literal is refused", `{"id":"salesforce","active":true,"base_url":"https://10.0.0.5"}`, http.StatusBadRequest, "ip literal"},
		{"a file scheme is refused", `{"id":"salesforce","active":true,"base_url":"file:///etc/passwd"}`, http.StatusBadRequest, "scheme"},
		{"an unknown provider is refused", `{"id":"jira","active":true}`, http.StatusBadRequest, "No such source"},
		{"malformed json is refused", `{`, http.StatusBadRequest, "Invalid JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newStubSourceStore()
			recorder := activate(t, NewAdminSourcesHandler(store), tc.body)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("HTTP %d, want %d: %s", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
			if tc.wantIn != "" && !strings.Contains(recorder.Body.String(), tc.wantIn) {
				t.Errorf("body = %s, want it to mention %q", recorder.Body.String(), tc.wantIn)
			}
			if tc.wantStatus != http.StatusOK && len(store.written) != 0 {
				t.Errorf("a refused activation was written: %+v", store.written)
			}
		})
	}
}

// TestSources_SelfHostedNeedsItsInstanceURL covers the case the vendor-suffix model cannot: Zammad and GLPI
// have no vendor domain, so the operator's declared instance IS the pin. This also guards the bug that an
// empty allowlist means "allow nothing" — a self-hosted provider validated against a nil policy could never
// be activated with a real host at all.
func TestSources_SelfHostedNeedsItsInstanceURL(t *testing.T) {
	page := func() SourcesResponse {
		_, p := getSources(t, NewAdminSourcesHandler(newStubSourceStore()))
		return p
	}()
	for _, id := range []string{"zammad", "glpi"} {
		view, _ := viewOf(page, id)
		if !view.SelfHosted {
			t.Errorf("%q must be flagged self-hosted: an operator has to know a URL is required", id)
		}
	}
	salesforce, _ := viewOf(page, "salesforce")
	if salesforce.SelfHosted {
		t.Error("salesforce is vendor-hosted and must not ask for an instance URL")
	}
	// The shape check itself: these are exercised through the validator directly because the providers have
	// no connector yet, so activation refuses before the URL is ever reached.
	zammad := mustProvider(t, "zammad")
	if err := validateSourceBaseURL(zammad, ""); err == nil {
		t.Error("a self-hosted provider with no URL must be refused — there is nothing to pin to")
	}
	if err := validateSourceBaseURL(zammad, "https://support.acme.com"); err != nil {
		t.Errorf("a real self-hosted instance must be accepted, got %v", err)
	}
	for _, bad := range []string{"http://support.acme.com", "https://10.0.0.9", "ftp://x.com", "https://", "not a url"} {
		if err := validateSourceBaseURL(zammad, bad); err == nil {
			t.Errorf("validateSourceBaseURL(zammad, %q) = nil, want it refused", bad)
		}
	}
}

func TestSources_FailsClosedAndRejectsWrongMethods(t *testing.T) {
	recorder, page := getSources(t, NewAdminSourcesHandler(nil))
	if recorder.Code != http.StatusServiceUnavailable || page.OK {
		t.Errorf("a nil store = HTTP %d ok=%v, want 503", recorder.Code, page.OK)
	}
	if code := activate(t, NewAdminSourcesHandler(nil), `{"id":"salesforce","active":true}`).Code; code != http.StatusServiceUnavailable {
		t.Errorf("activate with a nil store = HTTP %d, want 503", code)
	}

	store := newStubSourceStore()
	store.readErr = errors.New("disk gone")
	recorder, page = getSources(t, NewAdminSourcesHandler(store))
	if recorder.Code != http.StatusBadGateway || page.OK {
		t.Errorf("an unreadable store = HTTP %d ok=%v, want 502", recorder.Code, page.OK)
	}

	handler := NewAdminSourcesHandler(newStubSourceStore())
	post := httptest.NewRecorder()
	handler.HandleSources(post, httptest.NewRequest(http.MethodPost, "/api/v1/admin/sources", nil))
	if post.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST to the listing = HTTP %d, want 405", post.Code)
	}
	get := httptest.NewRecorder()
	handler.HandleActivate(get, httptest.NewRequest(http.MethodGet, "/api/v1/admin/sources/activate", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET to activate = HTTP %d, want 405 — a mutation must not be reachable by a read", get.Code)
	}
}

// TestSources_ActivationIsReflectedBack is the loop the whole feature rests on: the TUI writes, the web UI
// reads, and both see the same thing because both read this one endpoint.
func TestSources_ActivationIsReflectedBack(t *testing.T) {
	store := newStubSourceStore()
	handler := NewAdminSourcesHandler(store)
	if code := activate(t, handler, `{"id":"salesforce","active":true,"base_url":"https://acme.my.salesforce.com"}`).Code; code != http.StatusOK {
		t.Fatalf("activation failed: HTTP %d", code)
	}
	_, page := getSources(t, handler)
	view, _ := viewOf(page, "salesforce")
	if !view.Active || view.BaseURL != "https://acme.my.salesforce.com" {
		t.Fatalf("the activation did not reflect back: %+v", view)
	}
	// Everything else stays off — activating one source must not switch on its neighbours.
	for _, id := range []string{"zendesk", "zammad", "glpi"} {
		if other, _ := viewOf(page, id); other.Active {
			t.Errorf("activating salesforce also activated %q", id)
		}
	}
}

func mustProvider(t *testing.T, id string) source.Provider {
	t.Helper()
	provider, ok := source.ByID(id)
	if !ok {
		t.Fatalf("provider %q is not registered", id)
	}
	return provider
}

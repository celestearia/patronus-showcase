package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"patronus/pkg/api"
	"patronus/pkg/config"
	"patronus/pkg/llm"
)

const localSessionCookieName = "patronus_local_session"

func TestHealthzReturnsGatewayStatusWithGeneratedRequestID(t *testing.T) {
	t.Parallel()

	statusChecker := &fakeModelStatus{
		health: llm.ModelHealth{Status: "available", ChatModel: "ornith:latest"},
	}
	handler := NewWithRuntimeAndStatus(testConfig(t), api.UnavailableChatRuntime{}, statusChecker)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	request.Header.Set("X-Request-ID", "caller-controlled")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("X-Request-ID") == "" {
		t.Fatalf("missing generated response request id")
	}
	if response.Header().Get("X-Request-ID") == "caller-controlled" {
		t.Fatalf("trusted caller-supplied request id")
	}

	var body struct {
		RequestID          string `json:"request_id"`
		Service            string `json:"service"`
		Status             string `json:"status"`
		LocalUserSessionID string `json:"local_user_session_id"`
		Model              struct {
			Status    string `json:"status"`
			ChatModel string `json:"chat_model"`
		} `json:"model"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.RequestID == "" || body.RequestID != response.Header().Get("X-Request-ID") {
		t.Fatalf("request id mismatch: body=%q header=%q", body.RequestID, response.Header().Get("X-Request-ID"))
	}
	if body.Service != "patronus-go-gateway" || body.Status != "ok" {
		t.Fatalf("unexpected body: %#v", body)
	}
	if body.Model.Status != "available" || body.Model.ChatModel != "ornith:latest" {
		t.Fatalf("unexpected model health: %#v", body.Model)
	}
	// Assert against the CONFIGURED default, not a hard-coded name: healthz must report on whichever model the
	// gateway will actually answer with, so changing the default (spike_29 §9.5) must not need a test edit.
	if statusChecker.requestModel != config.Default().OllamaChatModel {
		t.Fatalf("healthz checked %q, want the configured default %q",
			statusChecker.requestModel, config.Default().OllamaChatModel)
	}
	// ADR-0017 INVERTED THIS ASSERTION. /healthz used to publish local_user_session_id and set a cookie
	// to match, which meant a monitoring probe created an identity as a side effect and an
	// unauthenticated endpoint disclosed it. Both are now defects rather than features, so the test
	// asserts their absence.
	if body.LocalUserSessionID != "" {
		t.Fatalf("/healthz published an identity (%q); it is an unauthenticated liveness probe", body.LocalUserSessionID)
	}
	if cookies := response.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("/healthz issued %d cookie(s): %#v", len(cookies), cookies)
	}
}

// TestHealthzReusesExistingLocalSessionCookie is GONE, not ported. It asserted that /healthz echoed an
// existing patronus_local_session cookie back and did not replace it -- behaviour that only made sense
// while that cookie was the identity. There is nothing left to reuse: the route no longer reads or
// writes a cookie at all, which TestHealthzReportsModelHealth above now pins directly.

func TestHealthzReportsDegradedWhenModelIsMissing(t *testing.T) {
	t.Parallel()

	handler := NewWithRuntimeAndStatus(testConfig(t), api.UnavailableChatRuntime{}, &fakeModelStatus{
		health: llm.ModelHealth{Status: "model_missing", ChatModel: "ornith:latest", ErrorCode: "model_missing"},
	})
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}

	var body struct {
		Status string `json:"status"`
		Model  struct {
			Status    string `json:"status"`
			ChatModel string `json:"chat_model"`
			ErrorCode string `json:"error_code"`
		} `json:"model"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "degraded" || body.Model.Status != "model_missing" || body.Model.ErrorCode != "model_missing" {
		t.Fatalf("unexpected degraded model health: %#v", body)
	}
}

func TestRootReturnsLocalGatewayIndex(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}

	var body struct {
		RequestID          string `json:"request_id"`
		Service            string `json:"service"`
		Status             string `json:"status"`
		HealthPath         string `json:"health_path"`
		ChatPath           string `json:"chat_path"`
		AuthPath           string `json:"auth_path"`
		LocalUserSessionID string `json:"local_user_session_id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.RequestID == "" || body.Service != "patronus-go-gateway" || body.Status != "ok" {
		t.Fatalf("unexpected gateway index body: %#v", body)
	}
	if body.HealthPath != "/healthz" || body.ChatPath != "/api/chat" {
		t.Fatalf("unexpected route hints: %#v", body)
	}
	// The index now points at the auth route instead of handing out an identity, for the same reason
	// /healthz stopped: browsing an unauthenticated endpoint must not create an account-shaped id.
	if body.AuthPath != "/api/v1/auth/session" {
		t.Fatalf("the index does not advertise the auth route: %#v", body)
	}
	if body.LocalUserSessionID != "" {
		t.Fatalf("GET / published an identity (%q)", body.LocalUserSessionID)
	}
	if cookies := response.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("GET / issued %d cookie(s): %#v", len(cookies), cookies)
	}
}

func TestCreateChatSessionPersistsNewSQLiteBackedSession(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/chat/sessions", nil), authCookie)

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}

	var body struct {
		RequestID          string `json:"request_id"`
		LocalUserSessionID string `json:"local_user_session_id"`
		Session            struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			Snippet      string `json:"snippet"`
			MessageCount int    `json:"message_count"`
		} `json:"session"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.RequestID == "" {
		t.Fatalf("unexpected envelope: %#v", body)
	}
	// The response no longer echoes an identity. It carried local_user_session_id only because the
	// cookie was the only identity the client had, and the client keyed its localStorage off it; it now
	// learns who it is from GET /api/v1/auth/session, which is the one place that answer belongs.
	if body.LocalUserSessionID != "" {
		t.Fatalf("the create-session response still echoes an identity: %q", body.LocalUserSessionID)
	}
	if body.Session.ID == "" || body.Session.Title != "New support thread" || body.Session.Snippet != "No prompt sent yet" {
		t.Fatalf("unexpected chat session: %#v", body.Session)
	}
	if body.Session.MessageCount != 0 {
		t.Fatalf("new chat session should start clean: %#v", body.Session)
	}
}

func TestChatPreflightAllowsConfiguredChatOrigin(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodOptions, "/api/chat", nil)
	request.Header.Set("Origin", "http://localhost:5173")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("allow origin = %q", got)
	}
	if got := response.Header().Get("Access-Control-Allow-Methods"); got != "POST, OPTIONS" {
		t.Fatalf("allow methods = %q", got)
	}
}

func TestChatPreflightRejectsUntrustedOrigin(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodOptions, "/api/chat", nil)
	request.Header.Set("Origin", "https://attacker.invalid")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("untrusted origin reflected: %q", got)
	}
}

func TestChatRejectsInvalidRequest(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"message":""}`)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}

	var body struct {
		RequestID string `json:"request_id"`
		Error     struct {
			Code        string `json:"code"`
			DataChanged bool   `json:"data_changed"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.RequestID == "" || body.Error.Code != "invalid_chat_request" || body.Error.DataChanged {
		t.Fatalf("unexpected error envelope: %#v", body)
	}
}

func TestChatStreamsRuntimeUnavailableWithoutFabricatingAnswer(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := NewWithRuntime(cfg, api.UnavailableChatRuntime{})
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{
		"session_id": "session-001",
		"message": "Aspen on SN613 has no display after CMOS swap",
		"stream": true,
		"prompt_type": "troubleshoot",
		"verbosity": "standard"
	}`)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	// This used to assert that the chat stream ISSUED a local session cookie. It no longer should: the
	// chat route is authenticated, so the caller already holds a session, and a route that re-issues an
	// identity cookie mid-stream is how two cookies for one browser used to happen.
	if cookies := response.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("the chat stream issued %d cookie(s): %#v", len(cookies), cookies)
	}
	if got := response.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content type = %q", got)
	}

	events := semanticEvents(parseSSE(t, response.Body.String()))
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].Event != "error" || !strings.Contains(events[0].Data, "runtime_unavailable") {
		t.Fatalf("first event = %#v", events[0])
	}
	if strings.Contains(events[0].Data, "CMOS swap") {
		t.Fatalf("error event leaked prompt: %s", events[0].Data)
	}
	if events[1].Event != "done" || !strings.Contains(events[1].Data, "blocked") {
		t.Fatalf("second event = %#v", events[1])
	}
}

func TestChatEmitsStructuredAnswerEnvelope(t *testing.T) {
	t.Parallel()

	runtime := &fakeChatRuntime{
		answer: llm.Answer{
			Type:       "patronus_answer",
			Confidence: "model_only",
			Blocks: []llm.AnswerBlock{
				{Type: "summary", Text: "Start with the board, not the panel."},
			},
			Citations: []llm.Citation{},
		},
	}

	cfg := testConfig(t)
	cfg.OllamaChatModel = "ornith:latest"
	handler := NewWithRuntime(cfg, runtime)
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{
		"session_id": "session-001",
		"message": "Aspen on SN613 has no display after CMOS swap",
		"stream": true,
		"prompt_type": "troubleshoot",
		"verbosity": "standard"
	}`)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if runtime.request.Model != "ornith:latest" {
		t.Fatalf("unexpected runtime request: %#v", runtime.request)
	}
	if !strings.Contains(runtime.request.Prompt, "Aspen on SN613 has no display after CMOS swap") {
		t.Fatalf("prompt did not include user message: %q", runtime.request.Prompt)
	}
	events := semanticEvents(parseSSE(t, response.Body.String()))
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].Event != "answer" || !strings.Contains(events[0].Data, `"type":"patronus_answer"`) {
		t.Fatalf("first event = %#v", events[0])
	}
	if strings.Contains(events[0].Data, "###") || strings.Contains(events[0].Data, "**") {
		t.Fatalf("answer event leaked raw markdown: %s", events[0].Data)
	}
	if events[1].Event != "done" || !strings.Contains(events[1].Data, "ready") {
		t.Fatalf("second event = %#v", events[1])
	}
}

func TestUnknownRouteReturnsSanitizedErrorEnvelope(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/admin/settings/unknown", nil)

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}

	var body struct {
		RequestID string `json:"request_id"`
		Error     struct {
			Code           string `json:"code"`
			Message        string `json:"message"`
			DataChanged    bool   `json:"data_changed"`
			SafeNextAction string `json:"safe_next_action"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.RequestID == "" {
		t.Fatalf("missing request id: %#v", body)
	}
	if body.Error.Code != "not_found" || body.Error.DataChanged {
		t.Fatalf("unexpected error envelope: %#v", body.Error)
	}
	if body.Error.Message == "" || body.Error.SafeNextAction == "" {
		t.Fatalf("missing operator-safe error text: %#v", body.Error)
	}
	if body.Error.Message == "/api/admin/settings/unknown" {
		t.Fatalf("error leaked raw path as message: %#v", body.Error)
	}
}

type sseEvent struct {
	Event string
	Data  string
}

// semanticEvents drops cosmetic "stage" progress events (retrieving/generating) so a test asserts the MEANING
// of a stream — error/answer/done — rather than its exact position. Progress staging is presentation-only and
// may gain steps; a positional assertion would make every such change look like a regression.
func semanticEvents(events []sseEvent) []sseEvent {
	out := make([]sseEvent, 0, len(events))
	for _, e := range events {
		if e.Event != "stage" {
			out = append(out, e)
		}
	}
	return out
}

func parseSSE(t *testing.T, stream string) []sseEvent {
	t.Helper()

	var events []sseEvent
	current := sseEvent{}
	scanner := bufio.NewScanner(strings.NewReader(stream))
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			current.Event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			current.Data = strings.TrimPrefix(line, "data: ")
		case line == "":
			if current.Event != "" {
				events = append(events, current)
				current = sseEvent{}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan SSE: %v", err)
	}
	return events
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func testConfig(t *testing.T) config.Config {
	t.Helper()

	cfg := config.Default()
	cfg.SQLitePath = filepath.Join(t.TempDir(), "patronus-test.sqlite3")
	return cfg
}

type fakeChatRuntime struct {
	request      llm.ChatRequest
	answer       llm.Answer
	disclosure   llm.DisclosureData
	discloseErr  error
	discloseType string
	discloseRef  string
}

func (runtime *fakeChatRuntime) GenerateChat(ctx context.Context, request llm.ChatRequest) (llm.Answer, error) {
	runtime.request = request
	return runtime.answer, nil
}

func (runtime *fakeChatRuntime) DiscloseEntity(ctx context.Context, entityType, ref string) (llm.DisclosureData, error) {
	runtime.discloseType, runtime.discloseRef = entityType, ref
	return runtime.disclosure, runtime.discloseErr
}

type fakeModelStatus struct {
	requestModel string
	health       llm.ModelHealth
}

func (status *fakeModelStatus) CheckModel(ctx context.Context, model string) llm.ModelHealth {
	status.requestModel = model
	return status.health
}

func TestCreateChatSessionReturns503WhenStoreUnavailable(t *testing.T) {
	t.Parallel()

	// A directory can't be opened as a SQLite database file, so the store is nil and the gateway must
	// fail closed rather than pretend a session was created.
	//
	// IT IS 401 NOW, NOT 503, and the reason is worth stating: the auth gate reads the SAME store, so
	// with no store nobody can be authenticated and the handler is never reached. The 503 branch inside
	// CreateChatSession is kept anyway -- it is a fail-closed guard on a critical path, and deleting
	// defensive code to chase reachability is the wrong trade -- but it is unreachable while the gate
	// and the handler share a store, and saying so here is better than asserting a status that cannot
	// occur.
	cfg := testConfig(t)
	cfg.SQLitePath = t.TempDir()
	handler := New(cfg)
	response := httptest.NewRecorder()
	// No cookie is presented, and none could be: seeding one needs a working store, which is exactly
	// what this test removes.
	request := httptest.NewRequest(http.MethodPost, "/api/chat/sessions", nil)

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Error struct {
			Code        string `json:"code"`
			DataChanged bool   `json:"data_changed"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "unauthenticated" || body.Error.DataChanged {
		t.Fatalf("unexpected error envelope: %#v", body.Error)
	}
}

func TestCreateChatSessionRejectsOversizedBody(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	oversized := strings.Repeat("a", 5*1024) // exceeds the 4KB sessions cap
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/chat/sessions", strings.NewReader(oversized)), authCookie)

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "request_too_large" {
		t.Fatalf("unexpected error code: %q", body.Error.Code)
	}
}

func TestChatRejectsOversizedBody(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := New(cfg)
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	// A valid-looking JSON envelope whose message blows past the 64KB body cap.
	huge := `{"message":"` + strings.Repeat("x", 70*1024) + `"}`
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(huge)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	// The body cap trips inside decode, before any SSE — and it is NAMED as a length problem rather than
	// collapsed into the generic invalid-request path, which used to tell an engineer whose paste was simply
	// too big that their question was malformed.
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "chat_message_too_long" {
		t.Fatalf("unexpected error code: %q", body.Error.Code)
	}
}

// TestNonLocalZoneGatesMetadata.
//
// This test used to also assert the session cookie's Secure/SameSite attributes by reading the cookie
// /healthz issued. Both halves of that stopped being true with ADR-0017: /healthz no longer issues a
// cookie at all (a liveness probe creating an identity was the defect, not the mechanism), and the
// cookie policy moved off a process-global onto api.AuthGate, so it no longer needs restoring after the
// test. The cookie attributes are asserted where they are now decided, in pkg/api's auth gate tests.
func TestNonLocalZoneGatesMetadata(t *testing.T) {
	cfg := testConfig(t)
	cfg.NetworkZone = "trusted"
	handler := New(cfg)

	// Metadata gate: GET / must 404 outside the loopback zone.
	rootResponse := httptest.NewRecorder()
	handler.ServeHTTP(rootResponse, httptest.NewRequest(http.MethodGet, "/", nil))
	if rootResponse.Code != http.StatusNotFound {
		t.Fatalf("non-local GET / status = %d, want 404", rootResponse.Code)
	}

	// And /healthz must NOT issue an identity cookie, in any zone. A monitoring probe that creates an
	// account-shaped id as a side effect is what this route used to do.
	healthResponse := httptest.NewRecorder()
	handler.ServeHTTP(healthResponse, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if cookies := healthResponse.Result().Cookies(); len(cookies) != 0 {
		t.Errorf("/healthz issued %d cookie(s): %#v", len(cookies), cookies)
	}
}

func TestDiscloseEntityReturnsPanelForValidCase(t *testing.T) {
	t.Parallel()

	runtime := &fakeChatRuntime{disclosure: llm.DisclosureData{
		ID: "00003398", Kind: "case", Title: "Case 00003398",
		Facts:    []llm.DisclosureFact{{Label: "Subject", Value: "Aspen no boot"}},
		Sections: []llm.DisclosureSection{{Title: "Related cases", Rows: []llm.DisclosureRow{{ID: "00003401", Title: "Sensor drift", Meta: "Case 00003401"}}}},
	}}
	cfg := testConfig(t)
	handler := NewWithRuntime(cfg, runtime)
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/entity", strings.NewReader(`{"type":"case","ref":"00003398"}`)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if runtime.discloseType != "case" || runtime.discloseRef != "00003398" {
		t.Fatalf("runtime received type=%q ref=%q", runtime.discloseType, runtime.discloseRef)
	}
	var body struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
		Facts []struct {
			Label string `json:"label"`
			Value string `json:"value"`
		} `json:"facts"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Kind != "case" || body.Title != "Case 00003398" || len(body.Facts) != 1 || body.Facts[0].Value != "Aspen no boot" {
		t.Fatalf("unexpected disclosure body: %#v", body)
	}
}

func TestDiscloseEntityRejectsInvalidRequest(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := NewWithRuntime(cfg, &fakeChatRuntime{})
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	for _, payload := range []string{
		`{"type":"case","ref":"not-a-number"}`, // non-digit ref
		`{"type":"instrument","ref":"613"}`,    // type not allowlisted in Phase 1
		`{"type":"case","ref":"12"}`,           // too short
	} {
		response := httptest.NewRecorder()
		request := asUser(httptest.NewRequest(http.MethodPost, "/api/entity", strings.NewReader(payload)), authCookie)
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("payload %s: status = %d, body = %s", payload, response.Code, response.Body.String())
		}
	}
}

func TestDiscloseEntityNotFoundIsSanitized(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	handler := NewWithRuntime(cfg, &fakeChatRuntime{discloseErr: llm.ErrEntityNotFound})
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/entity", strings.NewReader(`{"type":"case","ref":"00009999"}`)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "entity_not_found" {
		t.Fatalf("unexpected error code: %q", body.Error.Code)
	}
}

func TestDiscloseEntityFailsClosedWhenRuntimeCannotDisclose(t *testing.T) {
	t.Parallel()

	// UnavailableChatRuntime does not implement EntityDiscloser -> 503, not a fabricated panel.
	cfg := testConfig(t)
	handler := NewWithRuntime(cfg, api.UnavailableChatRuntime{})
	authCookie := seedSessionCookie(t, cfg.SQLitePath, userRole, authTestToken)
	response := httptest.NewRecorder()
	request := asUser(httptest.NewRequest(http.MethodPost, "/api/entity", strings.NewReader(`{"type":"case","ref":"00003398"}`)), authCookie)
	request.Header.Set("Content-Type", "application/json")

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

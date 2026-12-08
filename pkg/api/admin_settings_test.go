// Admin instance-settings endpoints: what they change, what they refuse, and what they must never echo.
//
// CRITICALITY LEVEL: CRITICAL - these routes mutate gateway configuration, and the surface they serve is
// reachable by anyone who reaches the Admin surface.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"patronus/pkg/cleaner"
	"patronus/pkg/config"
)

// fakeSettingStore is an in-memory InstanceSettingStore, so these tests exercise the HANDLER's decisions
// rather than SQLite's (which pkg/storage covers).
type fakeSettingStore struct {
	rows     map[string]string
	readErr  error
	writeErr error
}

func newFakeSettingStore(rows map[string]string) *fakeSettingStore {
	if rows == nil {
		rows = map[string]string{}
	}
	return &fakeSettingStore{rows: rows}
}

func (f *fakeSettingStore) InstanceSettings(context.Context) (map[string]string, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	out := map[string]string{}
	for k, v := range f.rows {
		out[k] = v
	}
	return out, nil
}

func (f *fakeSettingStore) SetInstanceSetting(_ context.Context, key, value string) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.rows[key] = value
	return nil
}

func (f *fakeSettingStore) DeleteInstanceSetting(_ context.Context, key string) (bool, error) {
	if f.writeErr != nil {
		return false, f.writeErr
	}
	_, existed := f.rows[key]
	delete(f.rows, key)
	return existed, nil
}

func settingsHandler(store InstanceSettingStore, boot, running config.Config) *AdminSettingsHandler {
	return NewAdminSettingsHandler(store, boot, running)
}

func decodeSettings(t *testing.T, body *bytes.Buffer) SettingsResponse {
	t.Helper()
	var payload SettingsResponse
	if err := json.Unmarshal(body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, body.String())
	}
	return payload
}

func postJSON(t *testing.T, handler http.HandlerFunc, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encoded))
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	return recorder
}

// TestAdminSettings_NeverEchoesASecret is the one that would matter most if it failed: the settings page
// shows deployment floors so an operator knows what they cannot change, and a passcode echoed into that
// page turns a read of the page into credential disclosure.
func TestAdminSettings_NeverEchoesASecret(t *testing.T) {
	cfg := config.Config{AdminPasscode: "s3cr3t-passcode", WorkerAuthToken: "s3cr3t-token", Audience: "external"}
	handler := settingsHandler(newFakeSettingStore(nil), cfg, cfg)

	recorder := httptest.NewRecorder()
	handler.HandleList(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", recorder.Code)
	}
	raw := recorder.Body.String()
	for _, secret := range []string{"s3cr3t-passcode", "s3cr3t-token"} {
		if strings.Contains(raw, secret) {
			t.Errorf("the settings payload contains the secret %q", secret)
		}
	}
	payload := decodeSettings(t, recorder.Body)
	var sawPasscode bool
	for _, locked := range payload.Locked {
		if locked.Key != "admin_passcode" {
			continue
		}
		sawPasscode = true
		if !locked.Secret || locked.Value != "configured" {
			t.Errorf("the passcode must report presence only; got secret=%v value=%q", locked.Secret, locked.Value)
		}
	}
	if !sawPasscode {
		t.Error("the deployment floors should include the admin passcode, shown as configured/not configured")
	}
}

// TestAdminSettings_ListShowsSavedAndRunningSeparately pins the two-value design: a saved setting takes
// effect at the next boot, so a surface that showed one number would claim a value that is not in force.
func TestAdminSettings_ListShowsSavedAndRunningSeparately(t *testing.T) {
	boot := config.Config{HierTextK: 0}
	running := config.Config{HierTextK: 0} // this process booted before the setting was saved
	store := newFakeSettingStore(map[string]string{config.SettingHierTextK: "6"})
	handler := settingsHandler(store, boot, running)

	recorder := httptest.NewRecorder()
	handler.HandleList(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
	payload := decodeSettings(t, recorder.Body)
	if len(payload.Settings) != len(config.WritableSettingKeys()) {
		t.Fatalf("want one view per writable key, got %d", len(payload.Settings))
	}
	view := payload.Settings[0]
	if view.Value != "6" || view.RunningValue != "0" {
		t.Errorf("saved=%q running=%q, want saved 6 and running 0", view.Value, view.RunningValue)
	}
	if !view.RestartRequired {
		t.Error("a saved value differing from the running one must report restart_required")
	}
	if view.Source != "admin" {
		t.Errorf("source = %q, want \"admin\" for a saved row", view.Source)
	}
}

// TestAdminSettings_SetRefusesALockedFloorWithoutPersisting is the security path at the HTTP boundary.
func TestAdminSettings_SetRefusesALockedFloorWithoutPersisting(t *testing.T) {
	store := newFakeSettingStore(nil)
	handler := settingsHandler(store, config.Config{}, config.Config{})

	for _, key := range []string{"Audience", "audience", "AdminPasscode", "NetworkZone", "", "   ", "unknown.key"} {
		recorder := postJSON(t, handler.HandleSet, "/api/v1/admin/settings/set",
			map[string]string{"key": key, "value": "internal"})
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("key %q: code = %d, want 400", key, recorder.Code)
		}
		if len(store.rows) != 0 {
			t.Fatalf("key %q was PERSISTED despite being refused: %v", key, store.rows)
		}
	}
}

// TestAdminSettings_SetValidatesBeforePersisting covers the ordering that matters: a value stored first
// and rejected at the next boot leaves a row the surface shows as saved and the gateway ignores.
func TestAdminSettings_SetValidatesBeforePersisting(t *testing.T) {
	store := newFakeSettingStore(nil)
	handler := settingsHandler(store, config.Config{}, config.Config{})

	for _, value := range []string{"999", "-1", "six", "", "6.5"} {
		recorder := postJSON(t, handler.HandleSet, "/api/v1/admin/settings/set",
			map[string]string{"key": config.SettingHierTextK, "value": value})
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("value %q: code = %d, want 400", value, recorder.Code)
		}
		if len(store.rows) != 0 {
			t.Fatalf("value %q was persisted before validation: %v", value, store.rows)
		}
	}
	// ...and the boundary values that MUST be accepted, so the guard is not simply refusing everything.
	for _, value := range []string{"0", "1", "32"} {
		recorder := postJSON(t, handler.HandleSet, "/api/v1/admin/settings/set",
			map[string]string{"key": config.SettingHierTextK, "value": value})
		if recorder.Code != http.StatusOK {
			t.Errorf("value %q: code = %d, want 200 (body %s)", value, recorder.Code, recorder.Body.String())
		}
		if store.rows[config.SettingHierTextK] != value {
			t.Errorf("value %q was accepted but not persisted: %v", value, store.rows)
		}
	}
}

// TestAdminSettings_ResetRemovesTheRow pins that a reset DELETES rather than writing the current default,
// which would pin the value and keep pinning it after the default changed.
func TestAdminSettings_ResetRemovesTheRow(t *testing.T) {
	store := newFakeSettingStore(map[string]string{config.SettingHierTextK: "6"})
	handler := settingsHandler(store, config.Config{}, config.Config{})

	recorder := postJSON(t, handler.HandleReset, "/api/v1/admin/settings/reset",
		map[string]string{"key": config.SettingHierTextK})
	if recorder.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", recorder.Code)
	}
	if len(store.rows) != 0 {
		t.Errorf("the row survived the reset: %v", store.rows)
	}
	// A second reset is a no-op, not an error: the end state the caller asked for already holds.
	if again := postJSON(t, handler.HandleReset, "/api/v1/admin/settings/reset",
		map[string]string{"key": config.SettingHierTextK}); again.Code != http.StatusOK {
		t.Errorf("resetting an absent key: code = %d, want 200", again.Code)
	}
}

// TestAdminSettings_ARefusedStoredRowIsShownAsFailed covers the row a NEWER value left behind, or a
// downgrade: the surface must show the value actually in force and say why the saved one is not.
func TestAdminSettings_ARefusedStoredRowIsShownAsFailed(t *testing.T) {
	store := newFakeSettingStore(map[string]string{config.SettingHierTextK: "999"})
	handler := settingsHandler(store, config.Config{HierTextK: 3}, config.Config{HierTextK: 3})

	recorder := httptest.NewRecorder()
	handler.HandleList(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
	view := decodeSettings(t, recorder.Body).Settings[0]
	if view.State != "failed" {
		t.Errorf("state = %q, want \"failed\" for a stored value this build refuses", view.State)
	}
	if view.Value != "3" {
		t.Errorf("value = %q, want the in-force 3 rather than the refused 999", view.Value)
	}
	if view.Source == "admin" {
		t.Error("a refused row is not the SOURCE of anything; the value came from env/default")
	}
	if view.Detail == "" {
		t.Error("a failed control must explain the refusal")
	}
}

func TestAdminSettings_FailClosedAndMethodGuards(t *testing.T) {
	nilStore := settingsHandler(nil, config.Config{}, config.Config{})
	for name, handler := range map[string]http.HandlerFunc{
		"list": nilStore.HandleList, "set": nilStore.HandleSet, "reset": nilStore.HandleReset,
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings", nil)
		if name == "list" {
			request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
		}
		recorder := httptest.NewRecorder()
		handler(recorder, request)
		if recorder.Code != http.StatusServiceUnavailable {
			t.Errorf("%s with no store: code = %d, want 503", name, recorder.Code)
		}
	}

	live := settingsHandler(newFakeSettingStore(nil), config.Config{}, config.Config{})
	recorder := httptest.NewRecorder()
	live.HandleList(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST to the list route: code = %d, want 405", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	live.HandleSet(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/set", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET to the set route: code = %d, want 405", recorder.Code)
	}

	// A malformed body must not reach the catalog.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings/set", strings.NewReader("{not json"))
	recorder = httptest.NewRecorder()
	live.HandleSet(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("malformed body: code = %d, want 400", recorder.Code)
	}
}

// TestAdminSettings_AStoreFailureIsReportedNotSwallowed keeps a broken store from reading as "no settings".
func TestAdminSettings_AStoreFailureIsReportedNotSwallowed(t *testing.T) {
	store := newFakeSettingStore(nil)
	store.readErr = errors.New("table gone")
	handler := settingsHandler(store, config.Config{}, config.Config{})

	recorder := httptest.NewRecorder()
	handler.HandleList(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
	if recorder.Code != http.StatusBadGateway {
		t.Errorf("code = %d, want 502 — an unreadable store must not render as an empty settings page",
			recorder.Code)
	}

	writeFail := newFakeSettingStore(nil)
	writeFail.writeErr = errors.New("disk full")
	handler = settingsHandler(writeFail, config.Config{}, config.Config{})
	recorder = postJSON(t, handler.HandleSet, "/api/v1/admin/settings/set",
		map[string]string{"key": config.SettingHierTextK, "value": "6"})
	if recorder.Code != http.StatusBadGateway {
		t.Errorf("a failed write: code = %d, want 502", recorder.Code)
	}
}

// TestAdminSettings_PostureIsDerivedNotAsserted is the regression for two hardcoded strings in the Admin
// UI — "Data egress: Zero — local only" and "Network zone: Strict (loopback)" — which stayed on screen
// whatever the gateway was configured to do. Change the config, the posture must change with it.
func TestAdminSettings_PostureIsDerivedNotAsserted(t *testing.T) {
	strict := config.Config{
		NetworkZone: "strict", BindAddress: "127.0.0.1:8000", Audience: "external",
	}
	page := func(cfg config.Config) PostureView {
		handler := settingsHandler(newFakeSettingStore(nil), cfg, cfg)
		recorder := httptest.NewRecorder()
		handler.HandleList(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
		return decodeSettings(t, recorder.Body).Posture
	}

	tight := page(strict)
	if tight.NetworkZone != "strict" || tight.BindAddress != "127.0.0.1:8000" {
		t.Errorf("posture must report the configured values; got %+v", tight)
	}
	if tight.AdminReach != "loopback only" {
		t.Errorf("admin reach = %q, want \"loopback only\" with no trusted CIDRs", tight.AdminReach)
	}
	if !tight.ContactPIIRedacted {
		t.Error("an external audience redacts contact PII; posture must say so")
	}

	// Widen the deployment and the posture must follow — this is the half the hardcoded strings could
	// never do.
	loose := page(config.Config{
		NetworkZone: "trusted", BindAddress: "0.0.0.0:8000", Audience: "internal",
		AdminTrustedCIDRs: []string{"192.168.1.0/24"},
	})
	if loose.NetworkZone != "trusted" || loose.BindAddress != "0.0.0.0:8000" {
		t.Errorf("a widened deployment must be reported as such; got %+v", loose)
	}
	if !strings.Contains(loose.AdminReach, "192.168.1.0/24") {
		t.Errorf("admin reach must name the trusted CIDRs that widen the PTY's blast radius; got %q",
			loose.AdminReach)
	}
	if loose.ContactPIIRedacted {
		t.Error("an internal audience shows contact PII; posture must not claim redaction")
	}
}

// TestAdminSettings_EgressClaimIsQualified pins the correction to a claim that was simply untrue:
// "Zero egress" ignored that the cleaner reaches Salesforce and M365 when an operator runs it. The
// guarantee worth making is about the ANSWER path, and the fetchable hosts must be named beside it or the
// claim cannot be checked.
func TestAdminSettings_EgressClaimIsQualified(t *testing.T) {
	cfg := config.Config{NetworkZone: "strict", BindAddress: "127.0.0.1:8000"}
	handler := settingsHandler(newFakeSettingStore(nil), cfg, cfg)
	recorder := httptest.NewRecorder()
	handler.HandleList(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil))
	posture := decodeSettings(t, recorder.Body).Posture

	if !strings.Contains(posture.AnswerPathEgress, "answer") {
		t.Errorf("the egress claim must be scoped to the answer path; got %q", posture.AnswerPathEgress)
	}
	if len(posture.SourceFetchHosts) == 0 {
		t.Fatal("the hosts an operator-run fetch may reach must be named, or the egress claim is unfalsifiable")
	}
	joined := strings.Join(posture.SourceFetchHosts, " ")
	for _, expected := range []string{"salesforce.com", "sharepoint.com"} {
		if !strings.Contains(joined, expected) {
			t.Errorf("source fetch hosts should include %q; got %v", expected, posture.SourceFetchHosts)
		}
	}
}

// TestPosture_ReportsTheLIVERemotePolicyNotTheCompiledDefault.
//
// Regression for a defect introduced when remote storage locations became configurable: posture listed
// cleaner.DefaultRemoteDocPolicy(), so the moment an operator registered a remote source the security card
// understated what the gateway could reach. A surface that reports a narrower reach than the deployment has
// is the same failure as one that reports health it never measured — it answers confidently and wrongly.
func TestPosture_ReportsTheLiveRemotePolicyNotTheCompiledDefault(t *testing.T) {
	cfg := config.Default()

	// With no override it is the compiled default, so an untouched deployment reads as it always did.
	fallback := posture(cfg, cleaner.DefaultRemoteDocPolicy())
	if len(fallback.SourceFetchHosts) == 0 {
		t.Fatal("the default posture lists no reachable hosts")
	}
	var sawSharePoint bool
	for _, host := range fallback.SourceFetchHosts {
		if host == "sharepoint.com" {
			sawSharePoint = true
		}
	}
	if !sawSharePoint {
		t.Errorf("the default no longer lists the shipped M365 hosts: %v", fallback.SourceFetchHosts)
	}

	// A widened policy MUST surface. This is the regression.
	widened := cleaner.DefaultRemoteDocPolicy()
	widened.AllowedSuffixes = append(widened.AllowedSuffixes, "acme-internal.example")
	live := posture(cfg, widened)
	var sawOperatorHost bool
	for _, host := range live.SourceFetchHosts {
		if host == "acme-internal.example" {
			sawOperatorHost = true
		}
	}
	if !sawOperatorHost {
		t.Fatalf("an operator-registered host is missing from the posture: %v", live.SourceFetchHosts)
	}
	// Salesforce's own hosts are listed alongside, because the card covers everything the cleaner reaches.
	var sawSalesforce bool
	for _, host := range live.SourceFetchHosts {
		if host == "salesforce.com" {
			sawSalesforce = true
		}
	}
	if !sawSalesforce {
		t.Errorf("the posture dropped the Salesforce hosts: %v", live.SourceFetchHosts)
	}
}

// TestSettingsHandler_RemotePolicyDefaultsSafely: a handler with no policy function must report the shipped
// list rather than nothing, or the card renders an empty allow-list and reads as "reaches nowhere".
func TestSettingsHandler_RemotePolicyDefaultsSafely(t *testing.T) {
	var nilHandler *AdminSettingsHandler
	if len(nilHandler.remotePolicy().AllowedSuffixes) == 0 {
		t.Error("a nil handler reports an empty allow-list")
	}
	handler := NewAdminSettingsHandler(nil, config.Default(), config.Default())
	if len(handler.remotePolicy().AllowedSuffixes) == 0 {
		t.Error("a handler with no RemotePolicy reports an empty allow-list")
	}
}

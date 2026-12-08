// Package api — Admin instance-settings endpoints.
//
// BUSINESS PURPOSE: let an operator read and change the small set of gateway settings that are safe to
// change at runtime, and — just as importantly — SEE the ones that are not. Before this, every setting was
// an env var plus a restart performed from the Admin PTY, so the Admin surface could not answer "what is
// this gateway configured to do" without someone reading a Makefile.
//
// TWO VALUES, DELIBERATELY. A saved setting takes effect at the next boot (nothing here reconfigures a
// running retrieval path), so every control reports both what is SAVED and what is RUNNING. Collapsing
// them into one number would make the surface claim a value that is not in force — the precise failure
// this programme keeps finding elsewhere.
//
// CRITICALITY: HIGH - mutates gateway configuration. Gated on settings.instance, audited, and incapable
// of reaching a deployment floor: pkg/config's catalog refuses anything outside its writable set, and the
// storage layer beneath is a dumb key/value store with no opinion of its own.
// DEPENDENCIES: pkg/config (the catalog and validation), an InstanceSettingStore (pkg/storage).
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"patronus/pkg/cleaner"
	"patronus/pkg/config"
)

// InstanceSettingStore is the persistence surface these endpoints need (satisfied by the SQLite store).
type InstanceSettingStore interface {
	InstanceSettings(ctx context.Context) (map[string]string, error)
	SetInstanceSetting(ctx context.Context, key, value string) error
	DeleteInstanceSetting(ctx context.Context, key string) (existed bool, err error)
}

// AdminSettingsHandler serves the instance-settings endpoints.
type AdminSettingsHandler struct {
	store InstanceSettingStore
	// boot is the env+defaults config BEFORE persisted settings were applied: the baseline a saved value
	// overlays, and what a reset falls back to.
	boot config.Config
	// running is what this process actually resolved at boot, so a control can report the difference
	// between what is saved and what is in force.
	running config.Config
	// RemotePolicy reports the hosts THIS gateway may fetch documents from, which is not the compiled
	// default once an operator has registered remote locations. Nil falls back to the default.
	//
	// It is a field, not a package read, for the reason posture exists at all: the card states what the
	// deployment can reach, and a card that reports the shipped list while the gateway reaches further is
	// exactly the "posture it never measured" this surface was rebuilt to stop doing.
	RemotePolicy func() cleaner.HostPolicy
}

// NewAdminSettingsHandler builds the handler. A nil store makes every route fail closed with 503.
func NewAdminSettingsHandler(store InstanceSettingStore, boot, running config.Config) *AdminSettingsHandler {
	return &AdminSettingsHandler{store: store, boot: boot, running: running}
}

// SettingView is one operator-changeable setting as the Admin surface sees it.
type SettingView struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// State is "available" (editable) or "failed" (a stored value this build refuses).
	State string `json:"state"`
	// Value is what is SAVED — in force after the next restart.
	Value string `json:"value"`
	// RunningValue is what this process is using right now.
	RunningValue string `json:"running_value"`
	// Source is where Value came from: "admin" (a saved row), "env", or "default".
	Source string `json:"source"`
	// RestartRequired is true when Value and RunningValue disagree.
	RestartRequired bool `json:"restart_required"`
	// Detail explains a refusal, and is empty otherwise.
	Detail string `json:"detail,omitempty"`
}

// PostureView is the deployment's security posture, DERIVED from the running configuration.
//
// It exists because the Admin surface used to assert this as two hardcoded strings — "Data egress: Zero —
// local only" and "Network zone: Strict (loopback)" — which stayed on screen whatever the gateway was
// actually configured to do. Every field below is computed from config at request time.
type PostureView struct {
	NetworkZone string `json:"network_zone"`
	BindAddress string `json:"bind_address"`
	// AdminReach states who can reach the admin tree, which is the PTY's blast radius.
	AdminReach string `json:"admin_reach"`
	Audience   string `json:"audience"`
	// ContactPIIRedacted is the effective behaviour, not the raw setting: anything other than "internal"
	// scrubs, so a misconfigured value reads as redacting rather than as unknown.
	ContactPIIRedacted bool `json:"contact_pii_redacted"`
	// AnswerPathEgress describes outbound calls ON THE ANSWER PATH. Kept separate from source fetching
	// below because "zero egress" unqualified was not true: the cleaner reaches Salesforce and M365 when
	// an operator runs it. The guarantee that matters is that answering never does.
	AnswerPathEgress string `json:"answer_path_egress"`
	// SourceFetchHosts are the domain suffixes the cleaner may reach WHEN RUN by an operator. Empty
	// would be a lie of omission; naming them is what makes the egress claim above checkable.
	SourceFetchHosts []string `json:"source_fetch_hosts"`
}

// SettingsResponse is the settings page's whole payload: what can be changed, what cannot, and the
// posture both sit inside.
type SettingsResponse struct {
	OK       bool                   `json:"ok"`
	Settings []SettingView          `json:"settings"`
	Locked   []config.LockedSetting `json:"locked"`
	Posture  PostureView            `json:"posture"`
}

// posture derives the security posture from the RUNNING config plus the cleaner's own host allow-lists.
// Derived here, in the composition layer, because pkg/config must not import pkg/cleaner to learn which
// hosts an operator-triggered fetch may reach.
func posture(cfg config.Config, remote cleaner.HostPolicy) PostureView {
	reach := "loopback only"
	if len(cfg.AdminTrustedCIDRs) > 0 {
		reach = "loopback + " + strings.Join(cfg.AdminTrustedCIDRs, ", ")
	}
	hosts := append([]string{}, cleaner.DefaultSalesforceHostPolicy().AllowedSuffixes...)
	// The LIVE document-fetch policy, which an operator widens by registering a remote location — not the
	// compiled default. Reporting the default here understated what the gateway could reach the moment
	// remote locations shipped.
	hosts = append(hosts, remote.AllowedSuffixes...)
	return PostureView{
		NetworkZone:        cfg.NetworkZone,
		BindAddress:        cfg.BindAddress,
		AdminReach:         reach,
		Audience:           cfg.Audience,
		ContactPIIRedacted: !cfg.AllowContactPII(),
		AnswerPathEgress: "none — retrieval reads a local corpus and inference is a local Ollama; " +
			"no cloud call is made to answer a question",
		SourceFetchHosts: hosts,
	}
}

type settingWriteRequest struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (h *AdminSettingsHandler) unavailable(w http.ResponseWriter) bool {
	if h.store == nil {
		setSecureHeaders(w)
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Settings store unavailable"})
		return true
	}
	return false
}

func (h *AdminSettingsHandler) reject(w http.ResponseWriter, status int, message string) {
	setSecureHeaders(w)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": message})
}

// view assembles the settings page from the stored rows. Every writable key appears whether or not it has
// a saved row, so the surface shows the full set of what an operator MAY change rather than only what they
// already have.
func (h *AdminSettingsHandler) view(ctx context.Context) (SettingsResponse, error) {
	stored, err := h.store.InstanceSettings(ctx)
	if err != nil {
		return SettingsResponse{}, err
	}
	saved, outcomes := config.ApplyInstanceSettings(h.boot, stored)
	refusals := map[string]config.SettingOutcome{}
	for _, outcome := range outcomes {
		if !outcome.Applied {
			refusals[outcome.Key] = outcome
		}
	}

	settings := make([]SettingView, 0, len(config.WritableSettingKeys()))
	for _, key := range config.WritableSettingKeys() {
		label, _ := config.DescribeWritableSetting(key)
		value, _ := config.ReadSetting(saved, key)
		running, _ := config.ReadSetting(h.running, key)
		item := SettingView{
			Key: key, Label: label, State: "available",
			Value: value, RunningValue: running,
			Source:          settingSource(stored, key, refusals),
			RestartRequired: value != running,
		}
		if refusal, refused := refusals[key]; refused {
			// A stored row this build will not accept: the surface must show the value actually in force,
			// and say why the saved one is not.
			item.State, item.Detail = "failed", refusal.Detail
		}
		settings = append(settings, item)
	}
	return SettingsResponse{OK: true, Settings: settings, Locked: config.LockedSettings(h.running),
		Posture: posture(h.running, h.remotePolicy())}, nil
}

// settingSource reports where a key's effective value came from. A REFUSED row is not the source of
// anything — the value in force came from the environment or the default, and saying "admin" would credit
// the surface with a value it did not supply.
func settingSource(stored map[string]string, key string, refusals map[string]config.SettingOutcome) string {
	if _, refused := refusals[key]; refused {
		return "default"
	}
	if _, ok := stored[key]; ok {
		return "admin"
	}
	return "default"
}

// HandleList handles GET /api/v1/admin/settings — every writable setting plus the locked deployment values.
func (h *AdminSettingsHandler) HandleList(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.settings.list")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	payload, err := h.view(r.Context())
	if err != nil {
		adminAudit(r, "admin.settings.list", "error", "")
		h.reject(w, http.StatusBadGateway, "Could not read instance settings")
		return
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// HandleSet handles POST /api/v1/admin/settings/set — save one setting.
//
// The value is VALIDATED before it is persisted. Storing first and discovering at the next boot that the
// catalog refuses it would leave a row the surface shows as saved and the gateway ignores — which is the
// same lie as a silently dropped setting, merely delayed.
func (h *AdminSettingsHandler) HandleSet(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.settings.set")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	var request settingWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEntityBodyBytes)).Decode(&request); err != nil {
		h.reject(w, http.StatusBadRequest, "Malformed request body")
		return
	}
	key := strings.TrimSpace(request.Key)
	if !config.IsWritableSetting(key) {
		// Deliberately the same answer for "unknown key" and "deployment floor": telling a caller which
		// locked settings exist is a map of what to attack, and neither is writable either way.
		adminAudit(r, "admin.settings.set", "denied", key)
		h.reject(w, http.StatusBadRequest, "That setting is not operator-writable")
		return
	}
	if err := config.ValidateSetting(h.boot, key, request.Value); err != nil {
		adminAudit(r, "admin.settings.set", "rejected", key)
		h.reject(w, http.StatusBadRequest, "Invalid value: "+err.Error())
		return
	}
	if err := h.store.SetInstanceSetting(r.Context(), key, request.Value); err != nil {
		adminAudit(r, "admin.settings.set", "error", key)
		h.reject(w, http.StatusBadGateway, "Could not save the setting")
		return
	}
	adminAudit(r, "admin.settings.set", "ok", key)
	h.respondWithView(w, r)
}

// HandleReset handles POST /api/v1/admin/settings/reset — delete one saved setting.
//
// Reset DELETES the row rather than writing the default's current value: a written default would pin it,
// and keep pinning it after the compiled default changed.
func (h *AdminSettingsHandler) HandleReset(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.settings.reset")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.unavailable(w) {
		return
	}
	var request settingWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEntityBodyBytes)).Decode(&request); err != nil {
		h.reject(w, http.StatusBadRequest, "Malformed request body")
		return
	}
	key := strings.TrimSpace(request.Key)
	if !config.IsWritableSetting(key) {
		adminAudit(r, "admin.settings.reset", "denied", key)
		h.reject(w, http.StatusBadRequest, "That setting is not operator-writable")
		return
	}
	existed, err := h.store.DeleteInstanceSetting(r.Context(), key)
	if err != nil {
		adminAudit(r, "admin.settings.reset", "error", key)
		h.reject(w, http.StatusBadGateway, "Could not reset the setting")
		return
	}
	// A reset that removed nothing is audited as a no-op, so "reset" in the trail always means a change.
	outcome := "ok"
	if !existed {
		outcome = "rejected"
	}
	adminAudit(r, "admin.settings.reset", outcome, key)
	h.respondWithView(w, r)
}

// respondWithView returns the whole settings page after a mutation, so the caller never has to guess what
// the change did — including whether it needs a restart to take effect.
func (h *AdminSettingsHandler) respondWithView(w http.ResponseWriter, r *http.Request) {
	payload, err := h.view(r.Context())
	if err != nil {
		h.reject(w, http.StatusBadGateway, "Saved, but the settings could not be re-read")
		return
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// remotePolicy is the live outbound document-fetch allow-list for this gateway.
func (h *AdminSettingsHandler) remotePolicy() cleaner.HostPolicy {
	if h == nil || h.RemotePolicy == nil {
		return cleaner.DefaultRemoteDocPolicy()
	}
	return h.RemotePolicy()
}

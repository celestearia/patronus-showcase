// Package api — Admin source registry endpoint.
//
// BUSINESS PURPOSE: the gateway knows one ticketing system, and it knows it as string literals in retrieval.
// This is the surface that makes sources administered data: what the build can ingest from, which of those
// an operator has switched on, and why one cannot be.
//
// IT IS THE SINGLE CONTRACT FOR BOTH SURFACES. The TUI activates a source and the web UI reflects it — that
// only holds if neither re-implements the rules. So the TUI is a second CLIENT of this endpoint, not a
// second implementation: one validator, one store, one answer to "what is active".
//
// WHAT IT REFUSES, AND WHEN. A provider with no connector is refused HERE, at the moment an operator asks,
// with a sentence saying what it would take — not later, from inside a fetch that cannot explain itself. A
// base URL is checked against the provider's host policy before it is stored, so an activation cannot widen
// outbound reach past the allowlist by writing a row.
//
// CRITICALITY: HIGH — activating a source directs the gateway to fetch from a remote host.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"patronus/pkg/cleaner"
	"patronus/pkg/source"
	"patronus/pkg/storage"
)

// SourceActivationStore is the persistence this endpoint needs (satisfied by the SQLite store).
type SourceActivationStore interface {
	SourceActivations(ctx context.Context) (map[string]storage.SourceActivation, error)
	SetSourceActivation(ctx context.Context, providerID string, active bool, baseURL string) error
}

// AdminSourcesHandler serves the source registry and records activations.
type AdminSourcesHandler struct {
	store SourceActivationStore
}

// NewAdminSourcesHandler builds the handler. A nil store makes the route fail closed.
func NewAdminSourcesHandler(store SourceActivationStore) *AdminSourcesHandler {
	return &AdminSourcesHandler{store: store}
}

// SourceView is one provider as both surfaces render it.
type SourceView struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`

	// Implemented reports whether a connector exists. Available is the operator-facing verdict: a provider
	// that cannot be switched on is shown, with a reason, rather than hidden — an operator should be able to
	// see what the system is designed to take.
	Implemented bool   `json:"implemented"`
	Active      bool   `json:"active"`
	BaseURL     string `json:"base_url"`
	Reason      string `json:"reason"` // why it cannot be activated; empty when it can

	// ChunkSources are the corpus labels this provider writes, so the surface can tie a source to the rows
	// it produced without a second lookup.
	ChunkSources []string `json:"chunk_sources"`
	HostSuffixes []string `json:"host_suffixes"`
	// SelfHosted means no fixed vendor domain, so a base URL is required AND its host cannot be checked
	// against a vendor allowlist. Stated plainly because it is the one case where activating widens
	// outbound reach to an operator-chosen host.
	SelfHosted bool `json:"self_hosted"`
}

// SourcesResponse is the whole registry with each provider's state.
type SourcesResponse struct {
	OK      bool         `json:"ok"`
	Sources []SourceView `json:"sources"`
}

// HandleSources handles GET /api/v1/admin/sources.
func (h *AdminSourcesHandler) HandleSources(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.sources")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Source registry unavailable"})
		return
	}
	activations, err := h.store.SourceActivations(r.Context())
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Could not read source activations"})
		return
	}
	_ = json.NewEncoder(w).Encode(SourcesResponse{OK: true, Sources: viewsFor(activations)})
}

// viewsFor joins the code-defined registry with the operator's stored decisions.
func viewsFor(activations map[string]storage.SourceActivation) []SourceView {
	providers := source.Registry()
	views := make([]SourceView, 0, len(providers))
	for _, provider := range providers {
		activation := activations[provider.ID]
		reason := ""
		if err := source.Activatable(provider.ID); err != nil {
			reason = err.Error()
		}
		views = append(views, SourceView{
			ID: provider.ID, Label: provider.Label, Kind: string(provider.Kind),
			Implemented:  provider.Implemented,
			Active:       activation.Active,
			BaseURL:      activation.BaseURL,
			Reason:       reason,
			ChunkSources: provider.ChunkSources,
			HostSuffixes: hostSuffixesOrEmpty(provider.HostSuffixes),
			SelfHosted:   len(provider.HostSuffixes) == 0 && provider.Kind == source.KindCase,
		})
	}
	return views
}

func hostSuffixesOrEmpty(suffixes []string) []string {
	if suffixes == nil {
		return []string{}
	}
	return suffixes
}

// SourceActivateRequest is the body of an activation change.
type SourceActivateRequest struct {
	ID      string `json:"id"`
	Active  bool   `json:"active"`
	BaseURL string `json:"base_url,omitempty"`
}

// HandleActivate handles POST /api/v1/admin/sources/activate.
func (h *AdminSourcesHandler) HandleActivate(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.sources.activate")
	setSecureHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Source registry unavailable"})
		return
	}
	var request SourceActivateRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeSourceError(w, http.StatusBadRequest, "Invalid JSON request body")
		return
	}
	request.ID = strings.TrimSpace(request.ID)
	provider, known := source.ByID(request.ID)
	if !known {
		writeSourceError(w, http.StatusBadRequest, "No such source: "+request.ID)
		return
	}

	// DEACTIVATION IS ALWAYS ALLOWED, including for a provider with no connector: switching something off
	// must never be blocked by the same check that stops you switching it on, or a row written by an older
	// build becomes impossible to clear.
	if request.Active {
		if err := source.Activatable(request.ID); err != nil {
			writeSourceError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateSourceBaseURL(provider, request.BaseURL); err != nil {
			writeSourceError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := h.store.SetSourceActivation(r.Context(), request.ID, request.Active, request.BaseURL); err != nil {
		writeSourceError(w, http.StatusBadGateway, "Could not record the change")
		return
	}
	outcome := "deactivated"
	if request.Active {
		outcome = "activated"
	}
	adminAudit(r, "admin.source."+outcome, "ok", request.ID)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": request.ID, "active": request.Active})
}

// validateSourceBaseURL checks a location before it is stored.
//
// A VENDOR-HOSTED provider (Salesforce, Zendesk) is pinned to its own domains by the registry's suffix list,
// so a base URL cannot redirect it elsewhere. Leaving it empty is fine — the connector uses the vendor host.
//
// A SELF-HOSTED one (Zammad, GLPI) has no vendor domain to pin against, so the operator's declared instance
// IS the pin: the URL they give becomes that provider's allowlist, and later fetches are held to that one
// host. An empty allowlist would not work here and must not be attempted — HostPolicy.Validate falls through
// to "host not in allow-list" when AllowedSuffixes is empty, so a nil policy refuses every real host rather
// than permitting them. What is checked here is therefore the SHAPE of the declaration: https, a real
// hostname rather than an IP literal, and not a private or link-local address.
func validateSourceBaseURL(provider source.Provider, baseURL string) error {
	baseURL = strings.TrimSpace(baseURL)
	if len(provider.HostSuffixes) > 0 {
		if baseURL == "" {
			return nil // the connector uses the vendor's own host; nothing to pin
		}
		policy := cleaner.HostPolicy{AllowedSuffixes: provider.HostSuffixes}
		if err := policy.Validate(baseURL); err != nil {
			return errSourceHost(provider, err)
		}
		return nil
	}
	if baseURL == "" {
		return errSelfHostedNeedsURL(provider)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || strings.TrimSpace(parsed.Hostname()) == "" {
		return errSourceHost(provider, cleaner.ErrBlockedHost)
	}
	// The declared host is its own allowlist: this validates the declaration's shape (scheme, IP literal,
	// private range) and establishes what later fetches are pinned to.
	policy := cleaner.HostPolicy{AllowedSuffixes: []string{parsed.Hostname()}, AllowLoopback: true}
	if err := policy.Validate(baseURL); err != nil {
		return errSourceHost(provider, err)
	}
	return nil
}

func errSourceHost(provider source.Provider, err error) error {
	return &sourceError{msg: provider.Label + ": " + err.Error()}
}

func errSelfHostedNeedsURL(provider source.Provider) error {
	return &sourceError{msg: provider.Label + " is self-hosted, so it needs the URL of your instance."}
}

type sourceError struct{ msg string }

func (e *sourceError) Error() string { return e.msg }

func writeSourceError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": message})
}

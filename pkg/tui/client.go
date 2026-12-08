// The TUI's client for the gateway's admin API.
//
// BUSINESS PURPOSE: the TUI administers through the same HTTP surface the web UI uses, so the two cannot
// disagree about which sources are on. This is the whole of its knowledge of the gateway — there is no
// second validator and no second store here, only requests and the gateway's own answers.
//
// IT REFUSES TO TALK TO ANYTHING BUT LOOPBACK, and that is a security property, not a convenience. The
// operator types an admin passcode into this program; sending it to an arbitrary host because an address
// flag was wrong or malicious would hand over the credential that unlocks a real PTY shell. The gateway's
// own guard already restricts admin routes to the local host, but that guard protects the GATEWAY — this
// one protects the PASSCODE, which leaves the machine before any guard sees it. Both are needed.
//
// CRITICALITY: HIGH — it carries an admin credential and performs audited mutations.
// DEPENDENCIES: net/http only. Response shapes mirror pkg/api; they are not redefined semantics.
package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// Errors a caller must distinguish, because each needs a different sentence to the operator.
var (
	// ErrNotLoopback reports an address that is not on this machine.
	ErrNotLoopback = errors.New("the admin API address must be on this machine")
	// ErrBadCredentials reports a rejected identifier/password pair (the gateway's 401). It says
	// "username or email" because Login accepts either, and naming only one told whoever signs in by
	// username that they had typed the wrong KIND of thing when they had not.
	ErrBadCredentials = errors.New("that username or email and password were not accepted")
	// ErrAdminDisabled reports a gateway that cannot be claimed — no operator passcode is configured.
	ErrAdminDisabled = errors.New("the admin surface is disabled on this gateway — no operator passcode is configured")
	// ErrNotElevated reports a request refused for want of the Admin role, or after the session expired.
	//
	// The name is kept although elevation is gone: it is what a 403 on an admin read MEANS to this
	// client, and the operator-facing sentence is the same either way -- sign in as somebody who holds
	// the role. Renaming it would churn four call sites to say the same thing.
	ErrNotElevated = errors.New("this session may not reach the admin surface")
	// ErrPasswordChangeRequired reports a session that is REAL but may do almost nothing: an
	// administrator chose the password it was opened with, so the gateway refuses every admin route
	// with `password_change_required` until the owner replaces it.
	//
	// It needs its own sentinel because the status is the same 403 as a missing role, and the two need
	// opposite things done about them. Reported as ErrNotElevated, a correct sign-in by an Admin whose
	// password had been set for them looked like an account without the role — so the operator went
	// looking for a permission problem that did not exist. This terminal cannot change a password
	// (there is no route to, and it should not be the surface that does), so the actionable fact is
	// WHERE to change it.
	ErrPasswordChangeRequired = errors.New("that password was set by an administrator and must be replaced before it can be used")
	// ErrUnreachable reports a gateway that did not answer.
	ErrUnreachable = errors.New("the gateway did not answer")
	// ErrWrongPasscode reports a rejected operator passcode on the claim path.
	ErrWrongPasscode = errors.New("that passcode was not accepted")
	// ErrAlreadyClaimed reports a gateway that already has an administrator, so claiming is closed.
	ErrAlreadyClaimed = errors.New("this gateway already has an administrator — sign in instead")
)

// Client talks to one gateway's admin API, holding the elevated session cookie.
type Client struct {
	base string
	http *http.Client
}

// NewClient builds a client for a loopback gateway, refusing any other address.
//
// The refusal is deliberate and total: there is no flag to override it. A remote admin API is not a
// supported configuration, and the cost of being wrong is an admin passcode sent somewhere it should not go.
func NewClient(baseURL string) (*Client, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: no address given", ErrNotLoopback)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("%w: %q is not a URL", ErrNotLoopback, baseURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q", ErrNotLoopback, parsed.Scheme)
	}
	if !isLoopbackHost(parsed.Hostname()) {
		return nil, fmt.Errorf("%w: %q", ErrNotLoopback, parsed.Hostname())
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &Client{
		base: strings.TrimRight(trimmed, "/"),
		// The jar is what carries the elevated session between calls. Redirects are refused: a redirect
		// could carry the session cookie somewhere the loopback check never saw.
		http: &http.Client{
			Jar:     jar,
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// isLoopbackHost reports whether a hostname names this machine. "localhost" is accepted by name because
// that is how an operator types it; everything else must parse as a loopback IP. A name that merely ENDS
// in "localhost" is refused — "evil.localhost" can be made to resolve anywhere.
func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Login exchanges an identifier — an email OR a username — and a password for a session, stored in the
// cookie jar.
//
// IT REPLACES Escalate, which POSTed to /api/v1/admin/nav/escalate. ADR-0017 deleted that route along
// with passcode elevation, so the old method would have 404'd against a real gateway while this
// package's tests -- which answer from a local stub -- stayed green. That is the failure mode worth
// naming: the TUI is a non-browser client of the same auth surface, and it is easy to forget.
//
// The credentials are used once and never retained on the Client: holding them would mean a
// long-running TUI keeps a password in memory for its whole life for no benefit, since the session
// cookie is what every later call uses.
func (c *Client) Login(ctx context.Context, identifier, password string) error {
	body, _ := json.Marshal(map[string]string{"identifier": identifier, "password": password})
	response, err := c.do(ctx, http.MethodPost, "/api/v1/auth/login", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		// A 200 is not always a usable session. The gateway reports a password somebody else chose in
		// the sign-in body, and refuses every admin route until it is replaced — so without this the
		// TUI signed in "successfully" and then drew empty panes, each blaming the account's role.
		// Decoded leniently: an unreadable body here is a session that works, so it must not fail.
		var payload struct {
			PasswordChangeRequired bool `json:"password_change_required"`
		}
		if err := json.NewDecoder(response.Body).Decode(&payload); err == nil && payload.PasswordChangeRequired {
			return ErrPasswordChangeRequired
		}
		return nil
	case http.StatusUnauthorized:
		// The gateway answers one 401 for an unknown identifier and for a wrong password alike, on purpose,
		// so this client cannot tell them apart either -- and must not pretend to.
		return ErrBadCredentials
	case http.StatusTooManyRequests:
		return fmt.Errorf("sign-in was rate limited: wait a moment and try again")
	case http.StatusServiceUnavailable:
		return ErrUnreachable
	default:
		return fmt.Errorf("sign-in failed: HTTP %d", response.StatusCode)
	}
}

// Claim creates the first administrator on an unclaimed gateway.
//
// This is the only remaining use of the operator passcode, and the only reason the TUI still asks for
// one. A gateway that already has an account answers 409 and the operator signs in instead.
func (c *Client) Claim(ctx context.Context, passcode, email, displayName, password string) error {
	body, _ := json.Marshal(map[string]string{
		"passcode": passcode, "email": email, "display_name": displayName, "password": password,
	})
	response, err := c.do(ctx, http.MethodPost, "/api/v1/auth/claim", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return ErrWrongPasscode
	case http.StatusForbidden:
		// The surface itself is off, which needs a different action than a wrong passcode: set
		// PATRONUS_ADMIN_PASSCODE and restart the gateway, rather than retype.
		return ErrAdminDisabled
	case http.StatusConflict:
		return ErrAlreadyClaimed
	default:
		return fmt.Errorf("claim failed: HTTP %d", response.StatusCode)
	}
}

// Sources lists the providers and their activation state.
func (c *Client) Sources(ctx context.Context) ([]SourceRow, error) {
	var payload struct {
		OK      bool `json:"ok"`
		Sources []struct {
			ID          string `json:"id"`
			Label       string `json:"label"`
			Kind        string `json:"kind"`
			Implemented bool   `json:"implemented"`
			Active      bool   `json:"active"`
			BaseURL     string `json:"base_url"`
			Reason      string `json:"reason"`
			SelfHosted  bool   `json:"self_hosted"`
		} `json:"sources"`
	}
	if err := c.getJSON(ctx, "/api/v1/admin/sources", &payload); err != nil {
		return nil, err
	}
	rows := make([]SourceRow, 0, len(payload.Sources))
	for _, s := range payload.Sources {
		rows = append(rows, SourceRow{
			ID: s.ID, Label: s.Label, Kind: s.Kind, Active: s.Active,
			Implemented: s.Implemented, BaseURL: s.BaseURL, Reason: s.Reason, SelfHosted: s.SelfHosted,
		})
	}
	return rows, nil
}

// SetSource activates or deactivates one provider. The gateway validates; this reports what it said.
func (c *Client) SetSource(ctx context.Context, id string, active bool) error {
	body, _ := json.Marshal(map[string]any{"id": id, "active": active})
	response, err := c.do(ctx, http.MethodPost, "/api/v1/admin/sources/activate", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return nil
	}
	if response.StatusCode == http.StatusForbidden {
		return classifyForbidden(response)
	}
	// The gateway explains its own refusals — a missing connector, a blocked host. Preferring its sentence
	// over a generic one is the difference between an actionable message and "request failed".
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err == nil && strings.TrimSpace(payload.Error) != "" {
		return errors.New(payload.Error)
	}
	return fmt.Errorf("the gateway refused the change: HTTP %d", response.StatusCode)
}

// CorpusLine is one corpus as the corpora pane renders it.
type CorpusLine struct {
	ID, Role, Kind string
	Available      bool
	Detail         string
	Chunks         int
}

// Corpora lists the registered corpora with their probe results.
func (c *Client) Corpora(ctx context.Context) ([]CorpusLine, error) {
	var payload struct {
		Corpora []struct {
			ID        string `json:"id"`
			Role      string `json:"role"`
			Kind      string `json:"kind"`
			Available bool   `json:"available"`
			Detail    string `json:"detail"`
			Chunks    int    `json:"chunks"`
		} `json:"corpora"`
	}
	if err := c.getJSON(ctx, "/api/v1/admin/corpora", &payload); err != nil {
		return nil, err
	}
	lines := make([]CorpusLine, 0, len(payload.Corpora))
	for _, corpus := range payload.Corpora {
		lines = append(lines, CorpusLine{
			ID: corpus.ID, Role: corpus.Role, Kind: corpus.Kind,
			Available: corpus.Available, Detail: corpus.Detail, Chunks: corpus.Chunks,
		})
	}
	return lines, nil
}

// SettingLine is one setting as the settings pane renders it.
type SettingLine struct {
	Key, Value, Source string
	Locked             bool
}

// Settings lists the editable settings and the deployment floors, flattened for a terminal.
//
// A SECRET'S VALUE NEVER ARRIVES: the gateway renders locked secrets as "configured" / "not configured", so
// there is nothing here to accidentally print. That property belongs to the gateway and is relied on here
// rather than re-implemented, which is the point of having one API.
func (c *Client) Settings(ctx context.Context) ([]SettingLine, error) {
	var payload struct {
		Settings []struct {
			Key          string `json:"key"`
			RunningValue string `json:"running_value"`
			Source       string `json:"source"`
		} `json:"settings"`
		Locked []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"locked"`
	}
	if err := c.getJSON(ctx, "/api/v1/admin/settings", &payload); err != nil {
		return nil, err
	}
	lines := make([]SettingLine, 0, len(payload.Settings)+len(payload.Locked))
	for _, setting := range payload.Settings {
		lines = append(lines, SettingLine{Key: setting.Key, Value: setting.RunningValue, Source: setting.Source})
	}
	for _, locked := range payload.Locked {
		lines = append(lines, SettingLine{Key: locked.Key, Value: locked.Value, Source: "deployment", Locked: true})
	}
	return lines, nil
}

func (c *Client) getJSON(ctx context.Context, path string, into any) error {
	response, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden {
		return classifyForbidden(response)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", path, response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		// A body that will not parse is a failure, not an empty listing: rendering an empty pane here would
		// tell the operator there are no sources when the truth is that we could not read the answer.
		return fmt.Errorf("%s: unreadable response: %w", path, err)
	}
	return nil
}

// classifyForbidden separates the two reasons the gateway answers 403 on a valid session: the account
// lacks the role, or its password was set by somebody else and has to be replaced first. Same status,
// opposite remedies — so the error code in the body is what decides, and an unreadable or unrecognised
// body falls back to the role reading, which is the older and more common of the two.
//
// A session can acquire the temporary flag mid-run (an administrator resetting the password), so this
// lives on the shared read path and not only at sign-in.
func classifyForbidden(response *http.Response) error {
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err == nil &&
		payload.Error.Code == "password_change_required" {
		return ErrPasswordChangeRequired
	}
	return ErrNotElevated
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	return response, nil
}

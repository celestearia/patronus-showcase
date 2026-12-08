// Source activations: which content sources an operator has switched on.
//
// BUSINESS PURPOSE: the TUI activates a source and the web surface must reflect it. That only works if both
// read the same row, which is what this table is for — the one place the decision lives, so the two surfaces
// cannot drift into disagreeing about what the gateway ingests from.
//
// DELIBERATELY DUMB, like instance_settings and corpora beside it: this file stores a provider id, a flag and
// a URL. It does not know which providers exist, which have connectors, or whether a URL is permitted —
// pkg/source owns that catalog and pkg/api enforces it. A row here is evidence of what someone chose; the
// catalog decides what it means.
//
// NO CREDENTIALS. The Salesforce connector takes its token per request and keeps nothing, and that property
// must survive this table: an API token at rest on the admin surface would make reading the page a
// credential disclosure. base_url is a location, not a secret.
//
// CRITICALITY: MED - a wrong row changes what the corpus ingests from, never what an existing answer cites.
package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	maxProviderIDLen = 64
	maxBaseURLLen    = 512
)

// ErrSourceField reports a provider id or base URL that is empty or over-long.
var ErrSourceField = errors.New("source field is empty or exceeds its length limit")

// SourceActivation is one operator decision about one provider.
type SourceActivation struct {
	ProviderID string
	Active     bool
	BaseURL    string // where a self-hosted provider lives; empty for SaaS providers with a fixed host
	UpdatedAt  time.Time
}

// SourceActivations returns every stored decision, keyed by provider id.
//
// Returns an EMPTY map, not an error, when nothing is stored: a fresh deployment has made no decisions, and
// the caller then treats every provider as inactive without a special case.
func (store *SQLiteChatSessionStore) SourceActivations(ctx context.Context) (map[string]SourceActivation, error) {
	rows, err := store.db.QueryContext(ctx,
		`SELECT provider_id, active, base_url, updated_at FROM source_activations`)
	if err != nil {
		return nil, fmt.Errorf("read source activations: %w", err)
	}
	defer rows.Close()
	out := map[string]SourceActivation{}
	for rows.Next() {
		var activation SourceActivation
		var active int
		var updatedAt string
		if err := rows.Scan(&activation.ProviderID, &active, &activation.BaseURL, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan source activation: %w", err)
		}
		activation.Active = active != 0
		// An unparseable timestamp is cosmetic and must never withhold the decision itself.
		if parsed, parseErr := parseSQLiteTime(updatedAt); parseErr == nil {
			activation.UpdatedAt = parsed
		}
		out[activation.ProviderID] = activation
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read source activations: %w", err)
	}
	return out, nil
}

// SetSourceActivation records one decision, replacing any previous one for that provider.
//
// The base URL is stored verbatim rather than normalised: pkg/api validates it against the provider's host
// policy before this is called, and silently rewriting what an operator typed would make the surface report
// something they did not enter.
func (store *SQLiteChatSessionStore) SetSourceActivation(ctx context.Context, providerID string, active bool, baseURL string) error {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || len(providerID) > maxProviderIDLen {
		return fmt.Errorf("%w: provider id is %d bytes", ErrSourceField, len(providerID))
	}
	if len(baseURL) > maxBaseURLLen {
		return fmt.Errorf("%w: base url is %d bytes", ErrSourceField, len(baseURL))
	}
	activeValue := 0
	if active {
		activeValue = 1
	}
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO source_activations (provider_id, active, base_url, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(provider_id) DO UPDATE SET active = excluded.active,
		     base_url = excluded.base_url, updated_at = excluded.updated_at`,
		providerID, activeValue, strings.TrimSpace(baseURL), formatSQLiteTime(time.Now().UTC()),
	); err != nil {
		return fmt.Errorf("write source activation %q: %w", providerID, err)
	}
	return nil
}

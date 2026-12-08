// Per-session cache + memory preferences.
//
// BUSINESS PURPOSE: govern the semantic response cache (on/off, size cap, retention) and the answer model's
// context window, per local user session, so these controls are REAL (persisted, per-user) instead of the prior
// global in-memory demo. Stored as a JSON blob (one row per session) — the shape evolves without a migration.
// CRITICALITY: MED. DEPENDS ON: the user_settings table (migrate), formatSQLiteTime.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// UserPrefs are the cache + memory settings. Configured is false until the engineer saves them.
type UserPrefs struct {
	CacheMaxMB            int    `json:"cache_max_mb"`
	CacheRetention        string `json:"cache_retention"`   // "24h" | "7d" | "never"
	CacheLastPurged       string `json:"cache_last_purged"` // RFC3339, "" if never purged
	SemanticMemoryEnabled bool   `json:"semantic_memory_enabled"`
	EntityDisclosureLevel string `json:"entity_disclosure_level"` // "full" | "anonymized" (stored, not yet enforced)
	ContextWindowTokens   int    `json:"context_window_tokens"`
	Configured            bool   `json:"configured"`
}

// DefaultUserPrefs are the effective settings until the engineer saves their own. Context window matches the
// answer model's baseline num_ctx (8192), so wiring it changes nothing until the user deliberately raises it.
func DefaultUserPrefs() UserPrefs {
	return UserPrefs{
		CacheMaxMB:            64,
		CacheRetention:        "7d",
		CacheLastPurged:       "",
		SemanticMemoryEnabled: true,
		EntityDisclosureLevel: "full",
		ContextWindowTokens:   8192,
		Configured:            false,
	}
}

// GetUserPrefs returns the user's prefs, or defaults (Configured=false) when nothing is saved.
func (store *SQLiteChatSessionStore) GetUserPrefs(ctx context.Context, userID string) (UserPrefs, error) {
	var blob string
	err := store.db.QueryRowContext(ctx, `SELECT settings_json FROM user_settings WHERE user_id = ?`, userID).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultUserPrefs(), nil
	}
	if err != nil {
		return DefaultUserPrefs(), fmt.Errorf("get user prefs: %w", err)
	}
	prefs := DefaultUserPrefs() // start from defaults so a partial/older blob keeps sane values
	if err := json.Unmarshal([]byte(blob), &prefs); err != nil {
		return DefaultUserPrefs(), fmt.Errorf("decode user prefs: %w", err)
	}
	prefs.Configured = true
	return prefs, nil
}

// UpsertUserPrefs saves the user's prefs (idempotent). Requires a non-empty user id.
func (store *SQLiteChatSessionStore) UpsertUserPrefs(ctx context.Context, userID string, prefs UserPrefs) error {
	if userID == "" {
		return ErrUserIDRequired
	}
	prefs.Configured = true
	blob, err := json.Marshal(prefs)
	if err != nil {
		return fmt.Errorf("encode user prefs: %w", err)
	}
	_, err = store.db.ExecContext(ctx, `
		INSERT INTO user_settings (user_id, settings_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			settings_json = excluded.settings_json,
			updated_at = excluded.updated_at
	`, userID, string(blob), formatSQLiteTime(time.Now().UTC()))
	if err != nil {
		return fmt.Errorf("upsert user prefs: %w", err)
	}
	return nil
}

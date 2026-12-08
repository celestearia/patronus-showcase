// Instance-wide settings: the gateway's own persisted, operator-changeable configuration.
//
// BUSINESS PURPOSE: config.Default() reads env once at boot and keeps nothing, so every change to a model
// choice or retrieval knob was a file edit plus a restart from the Admin PTY. This is the persistence that
// ends that.
//
// DELIBERATELY DUMB. This file does key/value storage and nothing else: no notion of which keys are legal,
// what they mean, or what they validate against. That catalog lives in pkg/config, which owns config
// semantics and must not import storage — so the layering only works if storage holds no opinions. A key
// this file happily stores may still be refused by pkg/config when it is applied, which is the point: the
// row is evidence of what someone wrote, and the catalog decides what it means.
//
// CRITICALITY: HIGH - a setting silently mis-stored becomes a setting silently mis-applied.
// INTERCONNECTIONS: written by the Admin settings API; read at boot by pkg/server's config resolver, which
// hands the values to config.ApplyInstanceSettings.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Bounds that keep a degenerate row out of the table. These are NOT semantic validation (pkg/config does
// that); they are the storage layer refusing input no legitimate setting could have.
const (
	maxInstanceSettingKeyLen   = 128
	maxInstanceSettingValueLen = 4096
)

// ErrInstanceSettingKey reports a key that is empty or over-long.
var ErrInstanceSettingKey = errors.New("instance setting key must be non-empty and within the length limit")

// ErrInstanceSettingValue reports a value that is over-long.
var ErrInstanceSettingValue = errors.New("instance setting value exceeds the length limit")

// InstanceSettings returns every stored setting as key -> raw string value.
//
// Returns an EMPTY map (not an error) when nothing is stored, so a fresh deployment and a deployment that
// has reset every setting read identically — the caller then falls back to env + compiled defaults for all
// of them without a special case.
func (store *SQLiteChatSessionStore) InstanceSettings(ctx context.Context) (map[string]string, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT key, value FROM instance_settings`)
	if err != nil {
		return nil, fmt.Errorf("read instance settings: %w", err)
	}
	defer rows.Close()
	settings := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("scan instance setting: %w", err)
		}
		settings[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read instance settings: %w", err)
	}
	return settings, nil
}

// SetInstanceSetting writes one setting, replacing any existing value for that key.
//
// The key is trimmed; the VALUE is stored verbatim, because trimming it would silently alter what the
// operator wrote and pkg/config's validator is the thing entitled to reject it.
func (store *SQLiteChatSessionStore) SetInstanceSetting(ctx context.Context, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > maxInstanceSettingKeyLen {
		return fmt.Errorf("%w: %d bytes", ErrInstanceSettingKey, len(key))
	}
	if len(value) > maxInstanceSettingValueLen {
		return fmt.Errorf("%w: %d bytes", ErrInstanceSettingValue, len(value))
	}
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO instance_settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, formatSQLiteTime(time.Now().UTC()),
	); err != nil {
		return fmt.Errorf("write instance setting %q: %w", key, err)
	}
	return nil
}

// DeleteInstanceSetting removes one setting, reporting whether a row existed.
//
// Deleting is how a setting is RESET: with no row, the resolver falls back to env and then the compiled
// default, which is a different outcome from storing the default's current value (that would pin it, and
// survive a change to the default). The existed flag lets the caller audit a real reset distinctly from a
// no-op, so "reset" in the audit trail always means something actually changed.
func (store *SQLiteChatSessionStore) DeleteInstanceSetting(ctx context.Context, key string) (existed bool, err error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return false, fmt.Errorf("%w: empty", ErrInstanceSettingKey)
	}
	result, err := store.db.ExecContext(ctx, `DELETE FROM instance_settings WHERE key = ?`, key)
	if err != nil {
		return false, fmt.Errorf("delete instance setting %q: %w", key, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		// The driver reports this; treat "cannot tell" as "deleted" rather than claiming nothing happened.
		return true, nil
	}
	return affected > 0, nil
}

// InstanceSetting returns one stored value, and whether it was present.
func (store *SQLiteChatSessionStore) InstanceSetting(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := store.db.QueryRowContext(ctx,
		`SELECT value FROM instance_settings WHERE key = ?`, strings.TrimSpace(key)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read instance setting %q: %w", key, err)
	}
	return value, true, nil
}

// Storage locations: where documents are read from, and where cleaned files are written.
//
// BUSINESS PURPOSE: both were compiled in — a fixed list of six source roots and one output directory from
// the environment. An operator with documents on a second share, or who wants cleaned files written to a NAS
// rather than the laptop, had no way to say so.
//
// DELIBERATELY DUMB, like its neighbours: this stores a kind, a path and a label. It does not know whether a
// path exists, is writable, or is on this machine — pkg/fsprobe measures that, and the API decides what to
// do about it. Storing an unreachable path is allowed on purpose: a share that is not mounted right now is
// still the place an operator meant, and refusing to remember it would mean re-typing it after every reboot.
//
// CRITICALITY: MED - a wrong row changes what the cleaner reads or where it writes, never what an existing
// answer cites.
package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Storage path kinds. Strings rather than a type, because this layer holds no vocabulary.
const (
	StorageKindSource = "source"
	StorageKindOutput = "output"
	// StorageKindRemote is an HTTPS location the cleaner fetches from rather than a path it opens. It is a
	// storage location like the others because, to an operator, "where documents come from" is one question.
	StorageKindRemote = "remote"
)

const (
	maxStorageIDLen    = 64
	maxStoragePathLen  = 1024
	maxStorageLabelLen = 200
)

// ErrStorageField reports a field that is empty or over-long.
var ErrStorageField = errors.New("storage path field is empty or exceeds its length limit")

// ErrDuplicateStoragePath reports a path already registered for that kind.
var ErrDuplicateStoragePath = errors.New("that path is already registered")

// StoragePath is one configured location.
type StoragePath struct {
	ID    string
	Kind  string
	Path  string
	Label string
	// CredentialEnv names an environment variable holding the token for a remote location. THE NAME, never
	// the token: the gateway reads the variable when it fetches, so no secret is ever at rest here.
	CredentialEnv string
	UpdatedAt     time.Time
}

// StoragePaths returns every configured location, ordered by kind then path so a listing never churns.
func (store *SQLiteChatSessionStore) StoragePaths(ctx context.Context) ([]StoragePath, error) {
	rows, err := store.db.QueryContext(ctx,
		`SELECT id, kind, path, label, credential_env, updated_at FROM storage_paths ORDER BY kind, path`)
	if err != nil {
		return nil, fmt.Errorf("read storage paths: %w", err)
	}
	defer rows.Close()
	out := []StoragePath{}
	for rows.Next() {
		var entry StoragePath
		var updatedAt string
		if err := rows.Scan(&entry.ID, &entry.Kind, &entry.Path, &entry.Label, &entry.CredentialEnv, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan storage path: %w", err)
		}
		if parsed, parseErr := parseSQLiteTime(updatedAt); parseErr == nil {
			entry.UpdatedAt = parsed
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read storage paths: %w", err)
	}
	return out, nil
}

// AddStoragePath registers a location.
//
// For an OUTPUT it REPLACES the existing one rather than failing: there is exactly one, and an operator
// choosing a new one means they want the new one. For a SOURCE it adds, because several is the point.
func (store *SQLiteChatSessionStore) AddStoragePath(ctx context.Context, entry StoragePath) error {
	entry.ID = strings.TrimSpace(entry.ID)
	entry.Kind = strings.TrimSpace(entry.Kind)
	entry.Path = strings.TrimSpace(entry.Path)
	entry.Label = strings.TrimSpace(entry.Label)
	switch {
	case entry.ID == "" || len(entry.ID) > maxStorageIDLen:
		return fmt.Errorf("%w: id is %d bytes", ErrStorageField, len(entry.ID))
	case entry.Kind == "":
		return fmt.Errorf("%w: kind is empty", ErrStorageField)
	case entry.Path == "" || len(entry.Path) > maxStoragePathLen:
		return fmt.Errorf("%w: path is %d bytes", ErrStorageField, len(entry.Path))
	case len(entry.Label) > maxStorageLabelLen:
		return fmt.Errorf("%w: label is %d bytes", ErrStorageField, len(entry.Label))
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin storage write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if entry.Kind == StorageKindOutput {
		// Exactly one output: the previous choice is replaced, in the same transaction, so the gateway is
		// never momentarily without one.
		if _, err := tx.ExecContext(ctx, `DELETE FROM storage_paths WHERE kind = ?`, StorageKindOutput); err != nil {
			return fmt.Errorf("replace the output location: %w", err)
		}
	} else {
		var existing int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM storage_paths WHERE kind = ? AND path = ?`, entry.Kind, entry.Path).Scan(&existing); err != nil {
			return fmt.Errorf("check for a duplicate path: %w", err)
		}
		if existing > 0 {
			return fmt.Errorf("%w: %s", ErrDuplicateStoragePath, entry.Path)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO storage_paths (id, kind, path, label, credential_env, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET kind = excluded.kind, path = excluded.path,
		     label = excluded.label, credential_env = excluded.credential_env, updated_at = excluded.updated_at`,
		entry.ID, entry.Kind, entry.Path, entry.Label, strings.TrimSpace(entry.CredentialEnv),
		formatSQLiteTime(time.Now().UTC()),
	); err != nil {
		return fmt.Errorf("write storage path %q: %w", entry.ID, err)
	}
	return tx.Commit()
}

// RemoveStoragePath deletes one location, reporting whether it existed.
func (store *SQLiteChatSessionStore) RemoveStoragePath(ctx context.Context, id string) (existed bool, err error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, fmt.Errorf("%w: empty id", ErrStorageField)
	}
	result, err := store.db.ExecContext(ctx, `DELETE FROM storage_paths WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("remove storage path %q: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return true, nil // "cannot tell" is reported as removed, so an audit entry is never missed
	}
	return affected > 0, nil
}

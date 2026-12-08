// The corpus registry's rows: which corpora exist and which role each fills.
//
// BUSINESS PURPOSE: persistence for the registry that replaces two hardcoded snapshot paths. Until this
// table existed, "which corpus answers" was an environment variable read once at boot and recoverable only
// by reading the process environment.
//
// DELIBERATELY DUMB, exactly like instance_settings.go: this file stores strings. It does not know what a
// role or a kind MEANS, which values are legal, or that an escalation corpus must be email — that catalog
// is pkg/corpus, which owns the vocabulary and must not be imported from here (storage holding opinions is
// how the two layers grow a second, divergent copy of the rules). The one thing this layer DOES own is
// cardinality: "exactly one primary" is a cross-row invariant, so it is enforced in SQL by the partial
// unique indexes from migration v4, where a concurrent writer cannot slip past it.
//
// CRITICALITY: HIGH - a mis-stored role silently changes which corpus answers every question.
// INTERCONNECTIONS: seeded and read at boot by pkg/server; written by the Admin corpora API.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Bounds that keep a degenerate row out of the table. NOT semantic validation (pkg/corpus does that);
// these are the storage layer refusing input no legitimate corpus could have.
const (
	maxCorpusIDLen    = 128
	maxCorpusLabelLen = 256
	maxCorpusPathLen  = 1024
)

// ErrCorpusField reports a field that is empty or over-long.
var ErrCorpusField = errors.New("corpus field is empty or exceeds its length limit")

// ErrCorporaAlreadySeeded reports that seeding was declined because the registry already holds rows.
// Seeding is a first-boot-only action, so this is an expected outcome, not a failure.
var ErrCorporaAlreadySeeded = errors.New("the corpus registry already holds rows")

// ErrNoSuchCorpus reports an id that is not in the registry.
var ErrNoSuchCorpus = errors.New("no such corpus")

// CorpusRow is one registry row as stored. Strings, because this layer has no vocabulary.
type CorpusRow struct {
	ID        string
	Label     string
	Path      string
	Role      string
	Kind      string
	UpdatedAt time.Time
}

// Corpora returns every registered corpus, ordered by id so a listing never churns between reads. Display
// order by role is the caller's concern (pkg/corpus.Sorted), because role meaning lives there.
//
// Returns an EMPTY slice, not an error, when nothing is registered — a fresh deployment and one whose rows
// were all deleted then read identically, and the caller seeds from the environment in both cases.
func (store *SQLiteChatSessionStore) Corpora(ctx context.Context) ([]CorpusRow, error) {
	rows, err := store.db.QueryContext(ctx,
		`SELECT id, label, path, role, kind, updated_at FROM corpora ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("read corpora: %w", err)
	}
	defer rows.Close()
	out := []CorpusRow{}
	for rows.Next() {
		var row CorpusRow
		var updatedAt string
		if err := rows.Scan(&row.ID, &row.Label, &row.Path, &row.Role, &row.Kind, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan corpus row: %w", err)
		}
		// An unparseable timestamp is cosmetic — it must never withhold the corpus that answers questions.
		if parsed, err := parseSQLiteTime(updatedAt); err == nil {
			row.UpdatedAt = parsed
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read corpora: %w", err)
	}
	return out, nil
}

// SeedCorpora writes the initial rows, and ONLY when the registry is empty.
//
// This is the compatibility requirement, not a convenience: an existing install must behave identically
// after the registry ships, so first boot records the corpora the environment already pointed at and
// changes nothing about which one answers.
//
// The emptiness check is inside the transaction, so a second gateway booting against the same file cannot
// seed a second time — it loses on the count or on a unique index and gets an error, never a duplicate row.
func (store *SQLiteChatSessionStore) SeedCorpora(ctx context.Context, rows []CorpusRow) error {
	if len(rows) == 0 {
		return nil
	}
	for _, row := range rows {
		if err := validateCorpusRow(row); err != nil {
			return err
		}
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin corpus seed: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM corpora`).Scan(&existing); err != nil {
		return fmt.Errorf("count corpora: %w", err)
	}
	if existing > 0 {
		return ErrCorporaAlreadySeeded
	}
	now := formatSQLiteTime(time.Now().UTC())
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO corpora (id, label, path, role, kind, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			strings.TrimSpace(row.ID), strings.TrimSpace(row.Label), strings.TrimSpace(row.Path),
			strings.TrimSpace(row.Role), strings.TrimSpace(row.Kind), now,
		); err != nil {
			return fmt.Errorf("seed corpus %q: %w", row.ID, err)
		}
	}
	return tx.Commit()
}

// UpsertCorpus writes one row, replacing any existing row with that id. The ROLE is written too, so a
// caller moving a corpus into an exclusive slot must vacate it first — see AssignCorpusRole, which is the
// only safe way to do that.
func (store *SQLiteChatSessionStore) UpsertCorpus(ctx context.Context, row CorpusRow) error {
	if err := validateCorpusRow(row); err != nil {
		return err
	}
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO corpora (id, label, path, role, kind, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET label = excluded.label, path = excluded.path,
		     role = excluded.role, kind = excluded.kind, updated_at = excluded.updated_at`,
		strings.TrimSpace(row.ID), strings.TrimSpace(row.Label), strings.TrimSpace(row.Path),
		strings.TrimSpace(row.Role), strings.TrimSpace(row.Kind), formatSQLiteTime(time.Now().UTC()),
	); err != nil {
		return fmt.Errorf("write corpus %q: %w", row.ID, err)
	}
	return nil
}

// AssignCorpusRole moves one corpus into a role, vacating the slot first when that role admits only one
// occupant.
//
// vacateTo names the role the incumbent is demoted to, and empty means the role is not exclusive so nobody
// is displaced. The CALLER supplies it because which roles are exclusive is vocabulary, and vocabulary
// lives in pkg/corpus. Both writes are one transaction: a demote that committed without its promote would
// leave the gateway with no corpus to answer from.
func (store *SQLiteChatSessionStore) AssignCorpusRole(ctx context.Context, id, role, vacateTo string) error {
	id, role, vacateTo = strings.TrimSpace(id), strings.TrimSpace(role), strings.TrimSpace(vacateTo)
	if id == "" || len(id) > maxCorpusIDLen || role == "" {
		return fmt.Errorf("%w: id %q role %q", ErrCorpusField, id, role)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin corpus role change: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Prove the target exists BEFORE displacing anyone. Without this, promoting a typo'd id would demote
	// the live primary and promote nothing — the gateway would boot with no corpus.
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM corpora WHERE id = ?`, id).Scan(&exists); err != nil {
		return fmt.Errorf("look up corpus %q: %w", id, err)
	}
	if exists == 0 {
		return fmt.Errorf("%w: %q", ErrNoSuchCorpus, id)
	}
	now := formatSQLiteTime(time.Now().UTC())
	if vacateTo != "" {
		// This demotes the target too when it already holds the role, and that is fine: the promote below
		// restores it inside the same transaction, so the net state is identical either way. An `id != ?`
		// exclusion here would read like a guard against self-demotion while changing nothing — verified by
		// mutation: removing it leaves every test green, because there is no outcome for it to protect.
		if _, err := tx.ExecContext(ctx,
			`UPDATE corpora SET role = ?, updated_at = ? WHERE role = ?`,
			vacateTo, now, role,
		); err != nil {
			return fmt.Errorf("vacate the %q role: %w", role, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE corpora SET role = ?, updated_at = ? WHERE id = ?`, role, now, id,
	); err != nil {
		return fmt.Errorf("assign %q the %q role: %w", id, role, err)
	}
	return tx.Commit()
}

// DeleteCorpus removes one row, reporting whether it existed. It does NOT refuse to delete the primary:
// that rule belongs to the caller, which can explain it, and a storage layer that silently vetoes a write
// is harder to reason about than one that does what it is told.
func (store *SQLiteChatSessionStore) DeleteCorpus(ctx context.Context, id string) (existed bool, err error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, fmt.Errorf("%w: empty id", ErrCorpusField)
	}
	result, err := store.db.ExecContext(ctx, `DELETE FROM corpora WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete corpus %q: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		// "Cannot tell" is reported as deleted rather than as a no-op, so an audit entry is never missed.
		return true, nil
	}
	return affected > 0, nil
}

// Corpus returns one row, and whether it was present.
func (store *SQLiteChatSessionStore) Corpus(ctx context.Context, id string) (CorpusRow, bool, error) {
	var row CorpusRow
	var updatedAt string
	err := store.db.QueryRowContext(ctx,
		`SELECT id, label, path, role, kind, updated_at FROM corpora WHERE id = ?`, strings.TrimSpace(id)).
		Scan(&row.ID, &row.Label, &row.Path, &row.Role, &row.Kind, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return CorpusRow{}, false, nil
	}
	if err != nil {
		return CorpusRow{}, false, fmt.Errorf("read corpus %q: %w", id, err)
	}
	if parsed, parseErr := parseSQLiteTime(updatedAt); parseErr == nil {
		row.UpdatedAt = parsed
	}
	return row, true, nil
}

func validateCorpusRow(row CorpusRow) error {
	for _, field := range []struct {
		name, value string
		max         int
	}{
		{"id", row.ID, maxCorpusIDLen},
		{"label", row.Label, maxCorpusLabelLen},
		{"path", row.Path, maxCorpusPathLen},
		{"role", row.Role, maxCorpusIDLen},
		{"kind", row.Kind, maxCorpusIDLen},
	} {
		trimmed := strings.TrimSpace(field.value)
		if trimmed == "" || len(trimmed) > field.max {
			return fmt.Errorf("%w: %s is %d bytes", ErrCorpusField, field.name, len(trimmed))
		}
	}
	return nil
}

// FSE profile persistence — the field engineer's own identity, one row per local user session.
//
// BUSINESS PURPOSE: Patronus needs to know WHO the engineer is so it can sign customer email drafts with their
// real name/role instead of a "[Your name]" placeholder, and prompt them to set it up when it is still unset.
// Persisted per local user session (like chat_sessions) so it survives restarts and is genuinely theirs — the
// prior implementation was a global in-memory demo singleton that reset on restart and was wired to nothing.
// CRITICALITY: MED (identity for grounded email drafting + onboarding). DEPENDS ON: the fse_profiles table
// (migrate), formatSQLiteTime. The contact fields are the FSE's OWN details, not third-party PII.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// FSEProfile is the field engineer as the app needs them: their identity, plus the two things only they
// can tell it.
//
// THE IDENTITY FIELDS ARE READ FROM `users` AND ARE NOT STORED HERE. They used to be columns on
// fse_profiles, which gave every person two names and two email addresses with nothing reconciling them
// — and the one that signed customer mail was the copy nobody had filled in. DisplayName, Username and
// Email are therefore OUTPUT ONLY: UpsertFSEProfile ignores them, because the place to change a name is
// the account (storage.UpdateUser), not here.
//
// Configured is false until the engineer saves the profile, which drives the onboarding prompt. It
// describes JobTitle/Location only — the identity is present from the moment the account exists.
type FSEProfile struct {
	// From the account (users). Not writable through this type.
	DisplayName string
	Username    string
	Email       string
	// The engineer's own, stored in fse_profiles. JobTitle is free text ("Field Service Engineer") and
	// is NOT an authz role — the directory's Role is the one that grants anything.
	JobTitle   string
	Location   string
	Configured bool
}

// GetFSEProfile returns the profile for a user: identity from their account, job title and location from
// their own saved row.
//
// A LEFT JOIN, deliberately. The identity must come back whether or not a profile row exists, because
// that is the whole point of the change — an engineer who has never opened User settings still has a
// name and an address, and an email draft should sign with them rather than a placeholder. A user id
// that matches no account returns a zero profile with Configured=false (NOT an error), the same contract
// the caller already treated as "not set up yet".
func (store *SQLiteChatSessionStore) GetFSEProfile(ctx context.Context, userID string) (FSEProfile, error) {
	var p FSEProfile
	var configured int
	err := store.db.QueryRowContext(ctx, `
		SELECT u.display_name, COALESCE(u.username, ''), u.email,
		       COALESCE(p.job_title, ''), COALESCE(p.location, ''), COALESCE(p.configured, 0)
		FROM users u
		LEFT JOIN fse_profiles p ON p.user_id = u.user_id
		WHERE u.user_id = ?
	`, userID).Scan(&p.DisplayName, &p.Username, &p.Email, &p.JobTitle, &p.Location, &configured)
	if errors.Is(err, sql.ErrNoRows) {
		return FSEProfile{}, nil // no such account — zero profile, Configured=false
	}
	if err != nil {
		return FSEProfile{}, fmt.Errorf("get fse profile: %w", err)
	}
	p.Configured = configured != 0
	return p, nil
}

// UpsertFSEProfile saves the engineer's own fields, marking the profile Configured. Idempotent
// (INSERT ... ON CONFLICT). Requires a non-empty user id.
//
// IT WRITES NEITHER NAME NOR EMAIL, whatever the passed FSEProfile carries in those fields: they belong
// to the account. Silently ignoring them is safe here because the only caller builds the value from a
// request shape that cannot express them (pkg/api profileUpdate), so there is no path by which somebody
// believes they renamed themselves through this route.
func (store *SQLiteChatSessionStore) UpsertFSEProfile(ctx context.Context, userID string, p FSEProfile) error {
	if userID == "" {
		return ErrUserIDRequired
	}
	_, err := store.db.ExecContext(ctx, `
		INSERT INTO fse_profiles (user_id, job_title, location, configured, updated_at)
		VALUES (?, ?, ?, 1, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			job_title = excluded.job_title,
			location = excluded.location,
			configured = 1,
			updated_at = excluded.updated_at
	`, userID, p.JobTitle, p.Location, formatSQLiteTime(time.Now().UTC()))
	if err != nil {
		return fmt.Errorf("upsert fse profile: %w", err)
	}
	return nil
}

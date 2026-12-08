// Authenticated session persistence: the server-side record that makes a sign-in revocable.
//
// BUSINESS PURPOSE: the old identity cookie had no server-side row, so there was nothing to revoke
// against -- Revoke() in pkg/api/admin_auth.go existed and no route ever called it, because it could
// not have worked. A row here means logout, suspension, password change and deletion all actually end
// a session instead of merely hiding it from the UI.
// CRITICALITY: CRITICAL - this is the bearer-token store. A lookup that returns the wrong user, or
// accepts an expired token, is an authentication bypass.
// INTERCONNECTIONS: upstream - migration v8 in chat_sessions.go creates the table; pkg/auth mints the
// tokens; users(user_id) is a foreign key with ON DELETE CASCADE, which is what makes deleting a user
// log them out everywhere with no Go code. Downstream - pkg/api/auth_session.go resolves identity per
// request; pkg/server/sweeper.go prunes expired rows.
package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// maxSessionsPerUser bounds how many live sessions one account may hold.
//
// IT IS THE REPLACEMENT FOR maxElevatedSessions, which the elevation map used to provide. Deleting
// elevation deleted that bound, and an unbounded table is a login loop away from growing forever. The
// old cap failed the WRONG way -- at 256 elevated sessions a NEW escalation was refused, which an
// operator could not distinguish from a wrong passcode -- so this one evicts the OLDEST session
// instead. A person signing in on a sixteenth device should displace their first, not be locked out.
const maxSessionsPerUser = 16

// NoTimeExpiry is the lifetime production passes to CreateAuthSession.
//
// SESSIONS ARE NOT TIME-BOUNDED ANY MORE. They end when the machine is seen to have moved to a
// different network (see pkg/netid), when they are revoked, or when the per-user cap evicts them.
// This replaced a fixed twelve-hour window, which ended a session by the clock whether or not anything
// about the situation had changed -- an FSE halfway through a job was signed out for no reason they
// could see.
//
// THE MECHANISM FOR A TIME-BOUNDED SESSION IS KEPT AND STILL TESTED; only the policy changed. A
// lifetime of zero means "no expiry", and everything else is honoured, so reinstating a cap is one
// constant at one call site rather than a feature to rebuild.
//
// WHAT IS GIVEN UP, PLAINLY: a session on a machine that never changes network never expires on its
// own. On a laptop left unattended and still at the same site, that is strictly weaker than twelve
// hours. The trade was asked for deliberately; it is recorded in trust-boundary.md and threat-model
// T8 rather than left to be discovered.
const NoTimeExpiry time.Duration = 0

// AuthSessionTTL is kept as the value a time-bounded session WOULD use, for the tests that exercise
// the expiry mechanism and for whoever reinstates a cap.
const AuthSessionTTL = 12 * time.Hour

// AuthSession is the resolved identity for one request. The ZERO VALUE means "no valid session".
type AuthSession struct {
	UserID   string
	RoleName string
	// Username is empty for an account that has none and signs in by email.
	Username    string
	DisplayName string
	// Email is carried for the UI only. IT MUST NEVER REACH audit.Record's Actor FIELD, or any other
	// obs helper: pkg/obs/allowlist.go permits any enum-shaped token for a KindID, and an email is
	// enum-shaped, so it would be LOGGED rather than dropped. The actor is always UserID.
	Email string
	// PasswordTemporary means the credential that opened this session was set by somebody else. The
	// session is real, but pkg/api refuses almost every route until the owner replaces the password.
	PasswordTemporary bool
	// ExpiresAt is the ZERO TIME for a session with no clock expiry, which is what production issues
	// now. Test for it with IsZero(), never by comparing against time.Now().
	ExpiresAt time.Time
}

// Valid reports whether this is a resolved session. Pairs with the zero-value contract below.
func (s AuthSession) Valid() bool { return s.UserID != "" }

// HashSessionToken reduces a bearer token to the value stored in the database.
//
// A PLAIN, UNSALTED SHA-256 IS CORRECT HERE, and it is the deliberate opposite of what
// pkg/auth/password.go does. The input is 256 bits of CSPRNG output, so there is no dictionary and no
// guessable structure: one-wayness is the only property needed, and it is already total. Running a slow
// KDF on this value would add nothing except a per-request cost on the hot path of every authenticated
// call -- a self-inflicted denial of service. Storing the digest rather than the token is what makes a
// database dump, a backup, or a stray admin-page row useless to an attacker.
func HashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewSessionInput names its fields, because four of the six are easy to transpose and two of them
// decide how long the session lives.
type NewSessionInput struct {
	UserID string
	Token  string
	// Replacing is the token the caller presented, if any. It is deleted in the SAME transaction as
	// the insert, which is what prevents a session-fixation leftover: signing in as B while the
	// browser still holds a live session for A would otherwise leave A's session alive in a browser
	// that now looks like B. Empty when there was no prior cookie.
	Replacing string
	Now       time.Time
	// Lifetime of NoTimeExpiry (zero) means the session never expires by the clock. Anything else is
	// honoured.
	Lifetime time.Duration
	// NetworkID names the network the machine was on. Empty means it could not be determined, which
	// LookupAuthSession treats as "nothing to compare" rather than as a network of its own.
	NetworkID string
}

// CreateAuthSession records a new signed-in session and enforces the per-user cap.
func (store *SQLiteChatSessionStore) CreateAuthSession(
	ctx context.Context, in NewSessionInput) (time.Time, error) {
	if in.UserID == "" {
		return time.Time{}, ErrUserIDRequired
	}
	if in.Token == "" {
		return time.Time{}, fmt.Errorf("create auth session: token is required")
	}
	userID, token, replacing, now := in.UserID, in.Token, in.Replacing, in.Now
	// Zero is stored for "never", so the comparison in LookupAuthSession can be a plain predicate
	// rather than a nullable column with the three-valued logic that comes with one.
	var expiresAt time.Time
	var expiresAtStored int64
	if in.Lifetime > 0 {
		expiresAt = now.UTC().Add(in.Lifetime)
		expiresAtStored = expiresAt.UnixNano()
	}
	stamp := formatSQLiteTime(now.UTC())

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("begin create auth session: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if replacing != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_sha256 = ?`,
			HashSessionToken(replacing)); err != nil {
			return time.Time{}, fmt.Errorf("clear prior session: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO auth_sessions (token_sha256, user_id, expires_at, created_at, last_seen_at, network_id)
		VALUES (?, ?, ?, ?, ?, ?)
	`, HashSessionToken(token), userID, expiresAtStored, stamp, stamp, in.NetworkID); err != nil {
		if isForeignKeyViolation(err) {
			return time.Time{}, ErrUserNotFound
		}
		return time.Time{}, fmt.Errorf("insert auth session: %w", err)
	}
	// Evict the oldest beyond the cap, in SQL, inside this transaction. ORDER BY created_at DESC keeps
	// the NEWEST rows -- the direction matters enormously: reversing it would delete the session that
	// was just created and log the user out at the instant they logged in.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM auth_sessions
		 WHERE user_id = ?
		   AND token_sha256 NOT IN (
		       SELECT token_sha256 FROM auth_sessions
		        WHERE user_id = ?
		        ORDER BY created_at DESC, rowid DESC
		        LIMIT ?)
	`, userID, userID, maxSessionsPerUser); err != nil {
		return time.Time{}, fmt.Errorf("cap sessions per user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, fmt.Errorf("commit create auth session: %w", err)
	}
	return expiresAt, nil
}

// LookupAuthSession resolves a bearer token to its user.
//
// IT RETURNS THE ZERO VALUE AND A NIL ERROR FOR EVERY FLAVOUR OF "NO" -- unknown token, malformed
// token, expired session, deleted user, suspended user -- and a non-nil error ONLY for a storage fault.
// All of those are conditions in ONE WHERE clause, so there is no branch for a caller to time, to log
// differently, or to accidentally treat as a 500. That is the house rule from this package (a "not set
// up yet" read returns a zero value, never sql.ErrNoRows) applied where it matters most.
//
// THE SINGLE JOIN IS LOAD-BEARING. A two-query version -- find the session, then find the user -- has a
// window in which the user is deleted between the two, and the natural implementations of that are both
// wrong: returning a half-populated struct hands the caller a blank RoleName, which anything that
// "defaults" an empty role to User would turn into chat access for a deleted account, and returning an
// error turns a routine race into a 500. One query makes the bad state unrepresentable.
//
// now is a PARAMETER, not time.Now(). A 12-hour TTL cannot be tested at its boundary without one, and a
// sleep-based test of an expiry window is not a test.
func (store *SQLiteChatSessionStore) LookupAuthSession(
	ctx context.Context, token string, now time.Time, networkID string) (AuthSession, error) {
	if token == "" {
		return AuthSession{}, nil
	}
	var (
		session   AuthSession
		expiresAt int64
		temporary int
	)
	err := store.db.QueryRowContext(ctx, `
		SELECT u.user_id, u.role_name, u.display_name, u.email, COALESCE(u.username, ''),
		       u.password_temporary, s.expires_at
		  FROM auth_sessions s
		  JOIN users u ON u.user_id = s.user_id
		 WHERE s.token_sha256 = ?
		   AND (s.expires_at = 0 OR s.expires_at > ?)
		   AND u.status = ?
		   -- The network comparison, and the reason it is three clauses rather than one equality: a
		   -- session whose network was never recorded, and a request whose network cannot be
		   -- determined right now, both mean "nothing to compare" and must NOT end the session. Only a
		   -- known value differing from another known value is a detected move.
		   AND (s.network_id = '' OR ? = '' OR s.network_id = ?)
	`, HashSessionToken(token), now.UTC().UnixNano(), UserStatusActive, networkID, networkID).Scan(
		&session.UserID, &session.RoleName, &session.DisplayName, &session.Email,
		&session.Username, &temporary, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthSession{}, nil
	}
	if err != nil {
		return AuthSession{}, fmt.Errorf("lookup auth session: %w", err)
	}
	// A stored zero becomes the ZERO time.Time, not the Unix epoch. time.Unix(0, 0) is 1970, which
	// every "how long is left?" caller would render as a large negative number of seconds; ExpiresAt
	// .IsZero() reading as "never expires" is the only version of this that cannot be misread.
	if expiresAt != 0 {
		session.ExpiresAt = time.Unix(0, expiresAt).UTC()
	}
	session.PasswordTemporary = temporary != 0
	return session, nil
}

// DeleteAuthSession revokes one session.
//
// It is idempotent and reports no error for an unknown token. Logout is the ONE place in this auth path
// that must not fail closed: a sign-out button that errors once the session has already expired is a
// dead end for the person pressing it, and refusing to confirm a logout tells a caller whether the
// token was real -- an oracle for nothing gained.
func (store *SQLiteChatSessionStore) DeleteAuthSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if _, err := store.db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_sha256 = ?`,
		HashSessionToken(token)); err != nil {
		return fmt.Errorf("delete auth session: %w", err)
	}
	return nil
}

// DeleteAuthSessionsForUser revokes every session an account holds. Used when an operator needs to cut
// somebody off without suspending or deleting them.
func (store *SQLiteChatSessionStore) DeleteAuthSessionsForUser(ctx context.Context, userID string) error {
	if userID == "" {
		return ErrUserIDRequired
	}
	if _, err := store.db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete auth sessions for user: %w", err)
	}
	return nil
}

// PruneExpiredAuthSessions deletes rows past their expiry and reports how many went.
//
// EXPIRY IS ENFORCED BY LookupAuthSession'S WHERE CLAUSE, NOT BY THIS FUNCTION. Pruning is hygiene --
// it keeps the table from accumulating dead rows -- and nothing depends on it having run. That
// separation is deliberate: a prune that silently stopped running (a sweeper that was never wired up,
// say) must not become an authentication failure, and it cannot, because an unpruned expired row still
// fails the lookup.
//
// This is why the lookup does NOT delete on read. A read-path write on a SetMaxOpenConns(1) database
// serializes every request behind a write lock, and it makes a GET mutate state.
//
// The comparison is a plain integer one, which is the entire reason expires_at is an INTEGER column.
// Against RFC3339Nano text it would carry the byte-ordering bug documented in migration v8, and here
// that bug would delete live sessions and keep dead ones.
func (store *SQLiteChatSessionStore) PruneExpiredAuthSessions(ctx context.Context, now time.Time) (int, error) {
	result, err := store.db.ExecContext(ctx,
		// expires_at = 0 means "never", so it is excluded explicitly. Without this the sweeper would
		// delete every session the moment it ran, because 0 is less than any timestamp.
		`DELETE FROM auth_sessions WHERE expires_at <> 0 AND expires_at <= ?`, now.UTC().UnixNano())
	if err != nil {
		return 0, fmt.Errorf("prune expired auth sessions: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune expired auth sessions rows: %w", err)
	}
	return int(removed), nil
}

// CountAuthSessionsForUser reports live-or-not session rows for one user. Used by the per-user cap test
// and by the directory surface to show whether somebody is currently signed in anywhere.
func (store *SQLiteChatSessionStore) CountAuthSessionsForUser(ctx context.Context, userID string) (int, error) {
	var count int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM auth_sessions WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count auth sessions: %w", err)
	}
	return count, nil
}

// PruneForeignNetworkSessions deletes sessions opened from a different network than this one.
//
// WHY THE SWEEPER AND NOT THE LOOKUP. LookupAuthSession already REFUSES such a session, so this is not
// what enforces anything — it is what makes the refusal terminal. Deleting on the read path would make
// an authenticated GET write to a SetMaxOpenConns(1) database, which serialises every request behind a
// write lock; that was argued out when the expiry check was written and the argument has not changed.
//
// THE CONSEQUENCE IS A WINDOW, and it is worth stating: a machine that moves to another network and
// comes back before the next hourly sweep finds its sessions working again. For the purpose asked for
// — keep me signed in while I work, sign me out when I leave — that is harmless and arguably right. It
// does mean "expires" is strictly "is refused, and then collected", which is what the code does.
//
// An empty currentNetworkID means the network could not be determined, and nothing is deleted: the
// same "cannot tell is not a change" rule the lookup follows. Sessions with no recorded network are
// likewise left alone.
func (store *SQLiteChatSessionStore) PruneForeignNetworkSessions(ctx context.Context, currentNetworkID string) (int, error) {
	if currentNetworkID == "" {
		return 0, nil
	}
	result, err := store.db.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE network_id <> '' AND network_id <> ?`, currentNetworkID)
	if err != nil {
		return 0, fmt.Errorf("prune foreign network sessions: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune foreign network sessions rows: %w", err)
	}
	return int(removed), nil
}

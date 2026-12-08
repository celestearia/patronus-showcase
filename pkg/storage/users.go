// User directory persistence: the named accounts that own every per-user row in this database.
//
// BUSINESS PURPOSE: before ADR-0017 the "user" was a browser cookie (lus_<hex>) that could not be
// revoked, could not hold a role, and gave a new cookie jar a brand-new empty workspace with no way
// back. pkg/authz had roles and permissions with nothing to attach them to. This file is the subject
// those roles describe.
// CRITICALITY: CRITICAL - it holds password hashes and decides which role a request runs as. A corrupt
// or ambiguous read must fail closed.
// INTERCONNECTIONS: upstream - migration v8 in chat_sessions.go creates the table; pkg/auth hashes the
// passwords this stores; roles(name) is a foreign key so pkg/authz's catalog constrains role_name.
// Downstream - pkg/api/auth.go (login + claim), pkg/api/auth_session.go (identity per request),
// pkg/api/admin_users.go (the directory surface), and chat_sessions/user_settings/fse_profiles, whose
// rows cascade from here.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// User-store sentinel errors. Handlers map these to HTTP status codes; none of them ever carry the
// offending value, because these messages reach a client.
var (
	ErrUserNotFound = errors.New("user not found")
	ErrUserExists   = errors.New("a user with that email already exists")
	// ErrUserIDRequired marks a CALLER bug: a per-user query ran without an owner. The database would
	// usually catch it on a foreign key, but naming it here points at the handler that forgot
	// RequireUser rather than at a constraint violation two layers down.
	ErrUserIDRequired = errors.New("user id is required")
	ErrInvalidEmail   = errors.New("email is not a valid address")
	// ErrInvalidUsername covers the shape rules in ValidateUsername. The "@" rule is the load-bearing
	// one: it is what keeps usernames and emails in disjoint namespaces.
	ErrInvalidUsername = errors.New("username must be 2-64 characters with no '@' and no spaces")
	ErrUsernameTaken   = errors.New("that username is already taken")
	ErrInvalidName     = errors.New("display name is empty or too long")
	ErrRoleInUse       = errors.New("role is still assigned to one or more users")
	ErrLastAdmin       = errors.New("the last remaining admin cannot be removed or demoted")
)

// Input bounds. Every one of these is validated at entry (NASA rule 4) rather than trusted from the
// handler, because this package is also reachable from the claim path and from admin CRUD.
const (
	// maxEmailBytes is RFC 5321's maximum path length. minEmailBytes is the shortest conceivable
	// address ("a@b"), and exists so a one-character email cannot reach the folding code.
	minEmailBytes = 3
	maxEmailBytes = 254
	// maxDisplayNameBytes bounds a name that reaches the UI and email sign-offs.
	maxDisplayNameBytes = 128
	// Username bounds. The floor is 2 rather than 1 because a single character is more likely to be a
	// typo than an intent, and the ceiling matches display_name's order of magnitude.
	minUsernameBytes = 2
	maxUsernameBytes = 64
)

// User status vocabulary. Deliberately not a CHECK constraint, matching the rest of this package: the
// storage layer stays dumb about meaning. Suspension rather than deletion is the reversible action,
// and it preserves both the chat history and the audit trail's ability to resolve an actor.
const (
	UserStatusActive    = "active"
	UserStatusSuspended = "suspended"
)

// User is one named account.
//
// PasswordHash is the encoded PBKDF2 string from pkg/auth, never a raw secret, and it is populated on
// reads only where a caller must verify a credential. Email is kept exactly as the person typed it for
// display; EmailFolded is what every lookup compares against.
type User struct {
	ID    string
	Email string
	// Username is what the person may sign in with instead of their email. Empty means they have none
	// and must use the email; it is stored as NULL so a unique index can still hold.
	Username     string
	EmailFolded  string
	DisplayName  string
	RoleName     string
	PasswordHash string
	Status       string
	// PasswordTemporary marks a password somebody ELSE chose — an administrator creating the account
	// or resetting it. The owner must replace it before the gateway will let them do anything else.
	PasswordTemporary bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
	LastLoginAt       time.Time
}

// Active reports whether this user may authenticate. A zero User is not active, which is what makes the
// zero value a safe "no such session" answer throughout the auth path.
func (u User) Active() bool {
	return u.ID != "" && u.Status == UserStatusActive
}

// FoldEmail normalises an address for uniqueness and lookup.
//
// IT USES strings.ToLower -- CASE MAPPING -- AND DELIBERATELY NOT A FULL UNICODE CASE FOLD. A case fold
// maps ß to ss, so strasse@x.de and straße@x.de would collapse into one account; those are two real
// mailboxes and merging them would hand one person another person's threads. ToLower is still
// Unicode-aware, which is the reason this is done in Go rather than with SQLite's COLLATE NOCASE:
// NOCASE folds ASCII A-Z only, so under it Ärger@x.de and ärger@x.de are two separate accounts for one
// human.
//
// It also does NOT strip Gmail-style dots or +tags. Which local-part transformations are safe is
// PROVIDER policy, and guessing wrong merges two real mailboxes -- the same failure as the ß case.
func FoldEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidateEmail bounds and shape-checks an address.
//
// This is a deliberately shallow check: exactly one "@", a non-empty local part and domain, no spaces
// and no control characters, within RFC 5321's length. It is NOT an RFC 5322 parser and does not try to
// be -- full address syntax admits forms no identity provider will ever issue, and a stricter regex
// here would reject real addresses while buying nothing. Deliverability is not verified at all, because
// nothing in this deployment sends mail to confirm it.
func ValidateEmail(email string) (folded string, err error) {
	trimmed := strings.TrimSpace(email)
	if len(trimmed) < minEmailBytes || len(trimmed) > maxEmailBytes {
		return "", ErrInvalidEmail
	}
	local, domain, found := strings.Cut(trimmed, "@")
	if !found || local == "" || domain == "" || strings.Contains(domain, "@") {
		return "", ErrInvalidEmail
	}
	for _, r := range trimmed {
		// Control characters are rejected because a newline in an address would let a name inject a
		// line into the audit log or an email header downstream.
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrInvalidEmail
		}
	}
	return FoldEmail(trimmed), nil
}

// FoldUsername normalises a username for uniqueness and lookup, by the SAME rule as FoldEmail.
//
// Using one rule for both is what makes a single-query identifier lookup correct: fold the thing the
// person typed once, compare it against both columns, and at most one can match.
func FoldUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// ValidateUsername bounds an optional username and returns its folded form.
//
// An empty username is VALID and means "none" -- usernames are optional, so an account without one
// signs in by email. The returned folded value is empty in that case, and the caller stores NULL.
//
// THE "@" PROHIBITION IS THE WHOLE DESIGN, not a style rule. A username containing "@" could be made
// to equal somebody else's email, and then one typed identifier would resolve to two accounts; which
// one won would depend on query-plan order. Forbidding it makes the two namespaces provably disjoint,
// which is what lets FindByIdentifier be a single query rather than two.
func ValidateUsername(username string) (folded string, err error) {
	trimmed := strings.TrimSpace(username)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) < minUsernameBytes || len(trimmed) > maxUsernameBytes {
		return "", ErrInvalidUsername
	}
	if strings.Contains(trimmed, "@") {
		return "", ErrInvalidUsername
	}
	for _, r := range trimmed {
		// Whitespace would make a username ambiguous to type and to trim; control characters would let
		// one inject a line into a log.
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrInvalidUsername
		}
	}
	return FoldUsername(trimmed), nil
}

// ValidateDisplayName bounds a name that reaches the UI and the email sign-off.
func ValidateDisplayName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > maxDisplayNameBytes {
		return "", ErrInvalidName
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", ErrInvalidName
		}
	}
	return trimmed, nil
}

// NewUserID mints an opaque account id.
//
// IT RETURNS AN ERROR AND HAS NO COUNTER FALLBACK, unlike newChatSessionID. Two reasons: a predictable
// account id is a weaker property to lose than a predictable session token but still undesirable, and
// more concretely the obs allowlist shape-checks ids, so a "usr_fallback_<nanos>_<n>" value would be
// dropped from the audit trail -- silently losing the actor on exactly the records where it matters. A
// failed CSPRNG means the machine is broken; refusing to mint is the correct answer.
func NewUserID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate user id: %w", err)
	}
	return "usr_" + hex.EncodeToString(raw[:]), nil
}

// CreateUserInput is the validated shape CreateUser accepts. Named fields at the call site are
// mandatory per conventions, and a struct keeps a five-argument constructor from growing a sixth
// positional argument nobody notices.
type CreateUserInput struct {
	Email string
	// Username is optional. Empty means the account signs in by email only.
	Username    string
	DisplayName string
	RoleName    string
	// PasswordHash is required. PasswordTemporary says whether the person it belongs to chose it: an
	// administrator creating an account did not, so that password is a handover credential and the
	// owner is made to replace it on first use.
	PasswordHash      string
	PasswordTemporary bool
}

// CreateUser inserts one account.
//
// It validates every input at entry and returns ErrUserExists on a duplicate folded email, mapped from
// the UNIQUE index rather than from a prior SELECT: a check-then-insert is a race, and the index is the
// only thing that can decide the winner atomically.
func (store *SQLiteChatSessionStore) CreateUser(ctx context.Context, in CreateUserInput) (User, error) {
	folded, err := ValidateEmail(in.Email)
	if err != nil {
		return User{}, err
	}
	name, err := ValidateDisplayName(in.DisplayName)
	if err != nil {
		return User{}, err
	}
	foldedUsername, err := ValidateUsername(in.Username)
	if err != nil {
		return User{}, err
	}
	if strings.TrimSpace(in.RoleName) == "" {
		return User{}, fmt.Errorf("create user: role name is required")
	}
	// An empty hash is refused here as well as by the schema's NOT NULL, because an empty hash is the
	// one bad value that would produce an account a password check could plausibly be talked into
	// accepting. pkg/auth rejects it on the verify side too; this is the belt to that braces.
	if in.PasswordHash == "" {
		return User{}, fmt.Errorf("create user: password hash is required")
	}
	id, err := NewUserID()
	if err != nil {
		return User{}, err
	}
	now := time.Now().UTC()
	user := User{
		ID:                id,
		Email:             strings.TrimSpace(in.Email),
		Username:          strings.TrimSpace(in.Username),
		EmailFolded:       folded,
		DisplayName:       name,
		RoleName:          strings.TrimSpace(in.RoleName),
		PasswordHash:      in.PasswordHash,
		Status:            UserStatusActive,
		PasswordTemporary: in.PasswordTemporary,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	_, err = store.db.ExecContext(ctx, `
		INSERT INTO users (user_id, email, email_folded, username, username_folded, display_name,
		                   role_name, password_hash, status, password_temporary,
		                   created_at, updated_at, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')
	`, user.ID, user.Email, user.EmailFolded, nullableText(user.Username), nullableText(foldedUsername),
		user.DisplayName, user.RoleName, user.PasswordHash, user.Status, boolToInt(in.PasswordTemporary),
		formatSQLiteTime(now), formatSQLiteTime(now))
	if isUniqueViolation(err) {
		// Two unique indexes can refuse this insert, and they need different messages: one tells the
		// operator the person already has an account, the other that the handle is spoken for.
		return User{}, uniqueConflict(ctx, store, folded, foldedUsername)
	}
	if isForeignKeyViolation(err) {
		// The only foreign key on this table is role_name, so an unknown role is the only way here.
		return User{}, ErrRoleNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("insert user: %w", err)
	}
	return user, nil
}

// userColumns is the one place the SELECT list lives, so FindByFoldedEmail, GetUser and ListUsers
// cannot drift into scanning different shapes.
const userColumns = `user_id, email, email_folded, COALESCE(username, ''), display_name, role_name,
	password_hash, status, password_temporary, created_at, updated_at, last_login_at`

func scanUser(scanner rowScanner) (User, error) {
	var (
		user        User
		createdAt   string
		updatedAt   string
		lastLoginAt string
	)
	var temporary int
	if err := scanner.Scan(&user.ID, &user.Email, &user.EmailFolded, &user.Username, &user.DisplayName,
		&user.RoleName, &user.PasswordHash, &user.Status, &temporary,
		&createdAt, &updatedAt, &lastLoginAt); err != nil {
		return User{}, err
	}
	user.PasswordTemporary = temporary != 0
	var err error
	if user.CreatedAt, err = parseSQLiteTime(createdAt); err != nil {
		return User{}, err
	}
	if user.UpdatedAt, err = parseSQLiteTime(updatedAt); err != nil {
		return User{}, err
	}
	// last_login_at is the empty string until the first successful login. That sentinel is safe here --
	// unlike an empty password hash -- because it is not a credential and parseSQLiteTime rejects it,
	// which forces this branch to exist rather than letting a zero time slip through unnoticed.
	if lastLoginAt != "" {
		if user.LastLoginAt, err = parseSQLiteTime(lastLoginAt); err != nil {
			return User{}, err
		}
	}
	return user, nil
}

// FindByIdentifier looks a user up for authentication, by EITHER their email or their username.
//
// ONE QUERY, NOT TWO, and that is the design rather than an optimisation. Trying the email column and
// then the username column would take measurably longer when the username matched than when the email
// did, which is an account-enumeration oracle of the same kind the decoy hash in pkg/api/auth.go
// exists to close. A single predicate over both columns costs the same either way.
//
// It is unambiguous because the namespaces are DISJOINT: ValidateUsername forbids "@" and
// ValidateEmail requires it, so no folded username can equal a folded email and at most one row can
// match. TestIdentifierNamespacesCannotCollide pins that.
//
// IT DOES NOT FILTER ON status, AND THAT IS DELIBERATE. Filtering suspended accounts out in SQL would
// make them return at "unknown identifier" speed, which leaks both that the account exists and that it
// is suspended. The caller checks Active() AFTER spending the password-verification cost.
//
// A missing user is (User{}, false, nil), never sql.ErrNoRows: one zero value and one nil error for
// "no", matching this package's house rule, so no caller can accidentally branch on the difference.
func (store *SQLiteChatSessionStore) FindByIdentifier(ctx context.Context, folded string) (User, bool, error) {
	if folded == "" {
		return User{}, false, nil
	}
	user, err := scanUser(store.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE email_folded = ? OR username_folded = ?`, folded, folded))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("find user by identifier: %w", err)
	}
	return user, true, nil
}

// nullableText stores "" as NULL, so an absent username does not collide with every other absent one
// in the unique index.
func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// uniqueConflict decides WHICH unique index refused an insert, so the operator is told something they
// can act on. It re-reads rather than parsing the driver's message: the message names a column on some
// SQLite builds and not others, and guessing wrong here means telling somebody to change the wrong
// field.
func uniqueConflict(ctx context.Context, store *SQLiteChatSessionStore, foldedEmail, foldedUsername string) error {
	if foldedUsername != "" {
		var taken int
		if err := store.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM users WHERE username_folded = ?`, foldedUsername).Scan(&taken); err == nil && taken > 0 {
			return ErrUsernameTaken
		}
	}
	_ = foldedEmail
	return ErrUserExists
}

// GetUser returns one account by id, or ErrUserNotFound.
func (store *SQLiteChatSessionStore) GetUser(ctx context.Context, userID string) (User, error) {
	if userID == "" {
		return User{}, ErrUserIDRequired
	}
	user, err := scanUser(store.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE user_id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("get user: %w", err)
	}
	return user, nil
}

// maxUserListLimit bounds the directory listing (bounded query — NASA rule 2).
const maxUserListLimit = 500

// ListUsers returns the directory, oldest account first so the claimed admin heads the list and the
// order does not shuffle as people sign in.
func (store *SQLiteChatSessionStore) ListUsers(ctx context.Context, limit int) ([]User, error) {
	if limit <= 0 || limit > maxUserListLimit {
		limit = maxUserListLimit
	}
	rows, err := store.db.QueryContext(ctx,
		`SELECT `+userColumns+` FROM users ORDER BY created_at ASC, user_id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		user, scanErr := scanUser(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan user: %w", scanErr)
		}
		out = append(out, user)
	}
	return out, rows.Err()
}

// CountUsers reports how many accounts exist. The claim path reads it to decide whether this instance
// is unclaimed, but it NEVER gates the claim on it — see ClaimFirstUser for why that has to happen
// inside the insert.
func (store *SQLiteChatSessionStore) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

// ClaimFirstUser creates the first Admin on an unclaimed instance.
//
// THE "EXACTLY ONE ADMIN" RACE IS WON IN SQL, NOT IN GO. The INSERT ... SELECT ... WHERE NOT EXISTS is
// one statement, so two concurrent claims cannot both see an empty table. A CountUsers call followed by
// a CreateUser would be a time-of-check-to-time-of-use gap; SetMaxOpenConns(1) makes that gap very hard
// to hit today, which is exactly why it must be written correctly now -- the day someone raises the
// pool size it would become a live double-admin bug with no test watching it.
//
// Returns ErrUserExists when the instance is already claimed, which the handler maps to 409.
func (store *SQLiteChatSessionStore) ClaimFirstUser(ctx context.Context, in CreateUserInput) (User, error) {
	folded, err := ValidateEmail(in.Email)
	if err != nil {
		return User{}, err
	}
	name, err := ValidateDisplayName(in.DisplayName)
	if err != nil {
		return User{}, err
	}
	foldedUsername, err := ValidateUsername(in.Username)
	if err != nil {
		return User{}, err
	}
	if in.PasswordHash == "" {
		return User{}, fmt.Errorf("claim: password hash is required")
	}
	id, err := NewUserID()
	if err != nil {
		return User{}, err
	}
	now := time.Now().UTC()
	stamp := formatSQLiteTime(now)
	result, err := store.db.ExecContext(ctx, `
		INSERT INTO users (user_id, email, email_folded, username, username_folded, display_name,
		                   role_name, password_hash, status, password_temporary,
		                   created_at, updated_at, last_login_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ''
		WHERE NOT EXISTS (SELECT 1 FROM users)
	`, id, strings.TrimSpace(in.Email), folded, nullableText(strings.TrimSpace(in.Username)),
		nullableText(foldedUsername), name, in.RoleName,
		in.PasswordHash, UserStatusActive, stamp, stamp)
	if err != nil {
		return User{}, fmt.Errorf("claim first user: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return User{}, fmt.Errorf("claim first user rows: %w", err)
	}
	if affected == 0 {
		return User{}, ErrUserExists
	}
	return User{
		ID:           id,
		Email:        strings.TrimSpace(in.Email),
		Username:     strings.TrimSpace(in.Username),
		EmailFolded:  folded,
		DisplayName:  name,
		RoleName:     in.RoleName,
		PasswordHash: in.PasswordHash,
		Status:       UserStatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

// UpdateUserInput carries the mutable fields of an account. Password changes go through
// SetUserPassword instead, so a directory edit cannot silently reset a credential.
type UpdateUserInput struct {
	DisplayName string
	// Username is optional and may be cleared by passing an empty string.
	Username string
	RoleName string
	Status   string
}

// UpdateUser changes a user's name, role or status.
//
// It refuses to demote or suspend the last remaining Admin. That guard lives in a transaction with the
// update because "is there another admin?" is a cross-row question, and answering it on a separate
// connection would let two concurrent demotions each see the other's admin and leave the instance with
// none -- locking everyone out of a surface only an Admin can reach.
func (store *SQLiteChatSessionStore) UpdateUser(ctx context.Context, userID string, in UpdateUserInput, adminRole string) (User, error) {
	if userID == "" {
		return User{}, ErrUserIDRequired
	}
	name, err := ValidateDisplayName(in.DisplayName)
	if err != nil {
		return User{}, err
	}
	foldedUsername, err := ValidateUsername(in.Username)
	if err != nil {
		return User{}, err
	}
	if in.Status != UserStatusActive && in.Status != UserStatusSuspended {
		return User{}, fmt.Errorf("update user: unknown status %q", in.Status)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, fmt.Errorf("begin update user: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	current, err := scanUser(tx.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE user_id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("read user for update: %w", err)
	}

	losingAdmin := current.RoleName == adminRole &&
		(in.RoleName != adminRole || in.Status != UserStatusActive)
	if losingAdmin {
		var others int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM users WHERE role_name = ? AND status = ? AND user_id <> ?`,
			adminRole, UserStatusActive, userID).Scan(&others); err != nil {
			return User{}, fmt.Errorf("count remaining admins: %w", err)
		}
		if others == 0 {
			return User{}, ErrLastAdmin
		}
	}

	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `
		UPDATE users SET display_name = ?, username = ?, username_folded = ?, role_name = ?,
		                 status = ?, updated_at = ?
		WHERE user_id = ?
	`, name, nullableText(strings.TrimSpace(in.Username)), nullableText(foldedUsername),
		in.RoleName, in.Status, formatSQLiteTime(now), userID)
	switch {
	case isForeignKeyViolation(err):
		return User{}, ErrRoleNotFound
	case isUniqueViolation(err):
		return User{}, ErrUsernameTaken
	case err != nil:
		return User{}, fmt.Errorf("update user: %w", err)
	}

	// Suspension must END the user's sessions, in this same transaction. Otherwise it is advisory
	// only: every already-issued token keeps working until it expires on its own, and an operator who
	// just suspended somebody would reasonably believe they had cut their access.
	if in.Status == UserStatusSuspended {
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE user_id = ?`, userID); err != nil {
			return User{}, fmt.Errorf("revoke sessions on suspend: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return User{}, fmt.Errorf("commit update user: %w", err)
	}
	current.DisplayName = name
	current.Username = strings.TrimSpace(in.Username)
	current.RoleName = in.RoleName
	current.Status = in.Status
	current.UpdatedAt = now
	return current, nil
}

// SetPasswordInput names its fields because two of them are easy to get backwards and both matter.
type SetPasswordInput struct {
	UserID string
	Hash   string
	// Temporary marks a password the owner did not choose, so they are made to replace it on first
	// use. An administrator resetting somebody else's password sets it; a person changing their own
	// clears it.
	Temporary bool
	// KeepSessionToken survives the revocation. Empty revokes EVERY session, which is what an
	// administrator's reset should do. A person changing their own password passes their current token,
	// so they stay signed in here and every other device is signed out — the usual contract, and
	// necessary during the forced change, where revoking the session doing the changing would bounce
	// them back to sign-in and make them type the new password twice.
	KeepSessionToken string
}

// SetUserPassword replaces a credential and revokes the sessions that credential opened.
//
// The revocation is the point, and it is in the same transaction: a password change that leaves old
// sessions alive does not lock out whoever the password was changed because of.
func (store *SQLiteChatSessionStore) SetUserPassword(ctx context.Context, in SetPasswordInput) error {
	if in.UserID == "" {
		return ErrUserIDRequired
	}
	if in.Hash == "" {
		return fmt.Errorf("set password: password hash is required")
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin set password: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, password_temporary = ?, updated_at = ? WHERE user_id = ?`,
		in.Hash, boolToInt(in.Temporary), formatSQLiteTime(time.Now().UTC()), in.UserID)
	if err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("set password rows: %w", err)
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	if in.KeepSessionToken == "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE user_id = ?`, in.UserID); err != nil {
			return fmt.Errorf("revoke sessions on password change: %w", err)
		}
	} else if _, err := tx.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE user_id = ? AND token_sha256 <> ?`,
		in.UserID, HashSessionToken(in.KeepSessionToken)); err != nil {
		return fmt.Errorf("revoke other sessions on password change: %w", err)
	}
	return tx.Commit()
}

// UpgradePasswordHash rewrites the stored hash for the SAME secret, at a higher cost.
//
// IT IS NOT SetUserPassword, and the separation is deliberate rather than tidy. Setting a password is
// a change of secret: it revokes sessions, because the point is to cut off whoever knew the old one,
// and it decides whether the owner chose it. Re-deriving the same secret at more iterations changes
// nothing a session should be cut off for, and it must not touch the temporary flag — doing either
// through one function with two more booleans is how a cost upgrade ends up silently clearing a forced
// password change, or signing somebody's other devices out for no reason they could name.
func (store *SQLiteChatSessionStore) UpgradePasswordHash(ctx context.Context, userID, hash string) error {
	if userID == "" {
		return ErrUserIDRequired
	}
	if hash == "" {
		return fmt.Errorf("upgrade password hash: hash is required")
	}
	if _, err := store.db.ExecContext(ctx,
		`UPDATE users SET password_hash = ? WHERE user_id = ?`, hash, userID); err != nil {
		return fmt.Errorf("upgrade password hash: %w", err)
	}
	return nil
}

// boolToInt stores a flag as SQLite's 0/1, matching every other boolean column in this schema.
func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// TouchUserLogin records a successful sign-in. It is best-effort by contract: the caller logs a failure
// and proceeds, because refusing a valid login over a bookkeeping write would be the worse outcome.
func (store *SQLiteChatSessionStore) TouchUserLogin(ctx context.Context, userID string, now time.Time) error {
	if userID == "" {
		return ErrUserIDRequired
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE user_id = ?`,
		formatSQLiteTime(now.UTC()), userID); err != nil {
		return fmt.Errorf("touch user login: %w", err)
	}
	return nil
}

// DeleteUser removes an account and, by foreign-key cascade, everything it owned: auth sessions, chat
// sessions, and through those the messages and archives, plus prefs and profile.
//
// THE CASCADE IS THE WHOLE POINT and it is the schema's job, not this function's. Deleting a user leaves
// no orphan rows anywhere, which is the outcome ADR-0017 exists to produce. It refuses to delete the
// last Admin for the same reason UpdateUser refuses to demote one.
func (store *SQLiteChatSessionStore) DeleteUser(ctx context.Context, userID, adminRole string) error {
	if userID == "" {
		return ErrUserIDRequired
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete user: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var role string
	err = tx.QueryRowContext(ctx, `SELECT role_name FROM users WHERE user_id = ?`, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return fmt.Errorf("read user for delete: %w", err)
	}
	if role == adminRole {
		var others int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM users WHERE role_name = ? AND status = ? AND user_id <> ?`,
			adminRole, UserStatusActive, userID).Scan(&others); err != nil {
			return fmt.Errorf("count remaining admins: %w", err)
		}
		if others == 0 {
			return ErrLastAdmin
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return tx.Commit()
}

// CountUsersInRole reports how many accounts hold a role. DeleteRole reads it to produce a message an
// operator can act on; the ON DELETE RESTRICT foreign key is what actually enforces the rule.
func (store *SQLiteChatSessionStore) CountUsersInRole(ctx context.Context, roleName string) (int, error) {
	var count int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE role_name = ?`, roleName).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users in role: %w", err)
	}
	return count, nil
}

// isForeignKeyViolation matches SQLite's referential-integrity error, as isUniqueViolation does for the
// unique one. Both match on the message because modernc.org/sqlite does not expose a typed code here;
// the pairing is deliberate, so a reader finds them together.
func isForeignKeyViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

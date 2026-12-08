package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// ChatSession is the gateway-owned live chat session record.
type ChatSession struct {
	ID     string
	UserID string
	Title  string
	// Snippet is the preview line the session browser shows.
	Snippet      string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	MessageCount int
	// Compressed is true while the session's messages live in cold storage (chat_archives) and the hot
	// chat_messages rows have been deleted. Flips back to false when the session is rehydrated on reopen.
	Compressed bool
	// RestoreNotice drives the persistent "this chat was moved to cold storage" banner. Set when a session is
	// compressed; survives rehydration; cleared only when the user dismisses the banner.
	RestoreNotice bool
	// Archived is the user's "put this aside" flag (a shorter 7-day retention window before cold storage).
	Archived bool
}

// SQLiteChatSessionStore persists live chat session state in SQLite.
type SQLiteChatSessionStore struct {
	db *sql.DB
}

var fallbackChatSessionCounter uint64

// storeBusyTimeout is how long SQLite waits for a lock before returning SQLITE_BUSY. The driver's
// default is 0 — fail instantly — which is why a restart whose predecessor had not finished draining
// lost 4 of 8 simultaneous opens (measured). Real contention here is transaction-scoped (milliseconds),
// not the length of the 10s shutdown grace, so 5s is generous rather than tuned.
const storeBusyTimeout = 5000

// storeDSN builds the connection string for the gateway's SQLite store.
//
// BUSINESS PURPOSE: every pragma below is set HERE, in the DSN, rather than executed as a statement
// after connecting — because a DSN pragma is applied to EVERY connection the pool opens, and an executed
// one only to whichever connection happened to run it:
//
//   - busy_timeout: see storeBusyTimeout. Executed-after-connect would be lost on a reconnect, which is
//     exactly when contention is happening.
//   - journal_mode=WAL: PERSISTENT in the file (measured), so running it on every boot was a redundant
//     write that itself needs a lock. Setting it in the DSN makes it a no-op on an existing database.
//   - foreign_keys: PER-CONNECTION, and it defaults to OFF (measured: a fresh connection reports 0).
//     It used to be executed inside migrate(), so it bound to one pooled connection; had database/sql
//     ever replaced that connection, ON DELETE CASCADE would have silently stopped working and deleting
//     a session would orphan its messages instead of removing them. In the DSN it cannot lapse.
//
// The path is URI-escaped: a path containing "?" silently swallowed the query string and dropped
// busy_timeout back to 0 (measured), and PATRONUS_SQLITE_PATH is operator-supplied.
// CRITICALITY: HIGH - these pragmas carry lock behaviour and referential integrity.
func storeDSN(path string) string {
	dsn := url.URL{
		Scheme: "file",
		Opaque: (&url.URL{Path: path}).EscapedPath(),
		RawQuery: fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)",
			storeBusyTimeout),
	}
	return dsn.String()
}

// OpenSQLiteChatSessionStore opens the configured SQLite database and applies
// the first gateway session migrations.
func OpenSQLiteChatSessionStore(path string) (*SQLiteChatSessionStore, error) {
	if path == "" {
		return nil, errors.New("sqlite path is required")
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create sqlite directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	store := &SQLiteChatSessionStore{db: db}
	if err := store.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Seed the built-in Admin/User roles (idempotent) so authorization has a role catalog from boot.
	if err := store.ensureDefaultRoles(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close closes the SQLite connection.
func (store *SQLiteChatSessionStore) Close() error {
	return store.db.Close()
}

// CreateChatSession creates a clean live chat session owned by one user.
//
// userID is required. The insert would fail on the users foreign key anyway, but an empty owner is a
// CALLER bug (a handler that ran without RequireUser), and saying so here names the actual fault instead
// of reporting a constraint violation from two layers down.
func (store *SQLiteChatSessionStore) CreateChatSession(ctx context.Context, userID string) (ChatSession, error) {
	if userID == "" {
		return ChatSession{}, fmt.Errorf("create chat session: %w", ErrUserIDRequired)
	}
	now := time.Now().UTC()
	session := ChatSession{
		ID:           newChatSessionID(),
		UserID:       userID,
		Title:        "New support thread",
		Snippet:      "No prompt sent yet",
		CreatedAt:    now,
		UpdatedAt:    now,
		MessageCount: 0,
	}

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO chat_sessions (
			session_id,
			user_id,
			title,
			snippet,
			created_at,
			updated_at,
			message_count
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, session.ID, session.UserID, session.Title, session.Snippet, formatSQLiteTime(session.CreatedAt), formatSQLiteTime(session.UpdatedAt), session.MessageCount)
	if err != nil {
		return ChatSession{}, fmt.Errorf("insert chat session: %w", err)
	}
	return session, nil
}

// GetChatSession returns one live chat session by id.
func (store *SQLiteChatSessionStore) GetChatSession(ctx context.Context, sessionID string) (ChatSession, error) {
	var session ChatSession
	var createdAt string
	var updatedAt string
	err := store.db.QueryRowContext(ctx, `
		SELECT session_id, user_id, title, snippet, created_at, updated_at, message_count,
		       compressed, restore_notice, archived
		FROM chat_sessions
		WHERE session_id = ?
	`, sessionID).Scan(
		&session.ID,
		&session.UserID,
		&session.Title,
		&session.Snippet,
		&createdAt,
		&updatedAt,
		&session.MessageCount,
		&session.Compressed,
		&session.RestoreNotice,
		&session.Archived,
	)
	if err != nil {
		return ChatSession{}, fmt.Errorf("get chat session: %w", err)
	}
	parsedCreatedAt, err := parseSQLiteTime(createdAt)
	if err != nil {
		return ChatSession{}, err
	}
	parsedUpdatedAt, err := parseSQLiteTime(updatedAt)
	if err != nil {
		return ChatSession{}, err
	}
	session.CreatedAt = parsedCreatedAt
	session.UpdatedAt = parsedUpdatedAt
	return session, nil
}

// SetChatSessionArchived flips a session's archived flag so archive/unarchive from the session browser survives
// a reload (the client also updates locally for instant feedback; this makes it authoritative).
func (store *SQLiteChatSessionStore) SetChatSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	flag := 0
	if archived {
		flag = 1
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE chat_sessions SET archived = ? WHERE session_id = ?`, flag, sessionID); err != nil {
		return fmt.Errorf("set chat session archived: %w", err)
	}
	return nil
}

// DeleteChatSession permanently removes a session and ALL its turns — hot rows AND any cold-storage blob. There
// is no FK cascade, so the three tables are cleared together in one transaction (all-or-nothing).
func (store *SQLiteChatSessionStore) DeleteChatSession(ctx context.Context, sessionID string) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete chat session begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`DELETE FROM chat_messages WHERE session_id = ?`,
		`DELETE FROM chat_archives WHERE session_id = ?`,
		`DELETE FROM chat_sessions WHERE session_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, sessionID); err != nil {
			return fmt.Errorf("delete chat session: %w", err)
		}
	}
	return tx.Commit()
}

// ChatMessageInput is one turn to persist. The *JSON fields are pre-marshalled by the caller (empty -> "[]"),
// so storage stays decoupled from the answer/citation types in pkg/llm.
type ChatMessageInput struct {
	SessionID     string
	Role          string // "user" | "assistant"
	Content       string
	PromptType    string
	Verbosity     string
	ChunkIDsJSON  string
	CitationsJSON string
}

// ChatTurn is a persisted turn replayed as conversation context (role + content only — what the model reads).
type ChatTurn struct {
	Role    string
	Content string
}

// AppendMessage inserts one chat turn and rolls up the session (message_count, updated_at, snippet, and the
// title on the first user turn) in ONE transaction.
//
// BUSINESS PURPOSE: server-side chat history so context survives a client reload and the RAG reads it
// authoritatively instead of trusting client-threaded turns. CRITICALITY: MED — best-effort at the call site
// (chat must not break if a write fails), but consistent here. A message for a non-existent session updates 0
// rows and returns an error (the caller treats it as best-effort). DEPENDS ON: chat_sessions/chat_messages.
func (store *SQLiteChatSessionStore) AppendMessage(ctx context.Context, msg ChatMessageInput) error {
	role := strings.TrimSpace(msg.Role)
	if role != "user" && role != "assistant" {
		return fmt.Errorf("invalid chat message role %q", msg.Role)
	}
	if strings.TrimSpace(msg.SessionID) == "" {
		return errors.New("session id is required")
	}
	chunkIDs := jsonArrayOrEmpty(msg.ChunkIDsJSON)
	citations := jsonArrayOrEmpty(msg.CitationsJSON)
	now := formatSQLiteTime(time.Now().UTC())

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin chat message tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO chat_messages (
			message_id, session_id, role, content, prompt_type, verbosity,
			retrieved_chunk_ids_json, citations_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, newChatMessageID(), msg.SessionID, role, msg.Content, msg.PromptType, msg.Verbosity, chunkIDs, citations, now); err != nil {
		return fmt.Errorf("insert chat message: %w", err)
	}
	// Roll up the session. The first USER turn also names the thread (title stays until then at the default).
	result, err := tx.ExecContext(ctx, `
		UPDATE chat_sessions
		SET message_count = message_count + 1,
		    updated_at = ?,
		    snippet = ?,
		    title = CASE WHEN title = 'New support thread' AND ? = 'user' THEN ? ELSE title END
		WHERE session_id = ?
	`, now, boundedLine(msg.Content, 140), role, boundedLine(msg.Content, 80), msg.SessionID)
	if err != nil {
		return fmt.Errorf("roll up chat session: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return fmt.Errorf("chat session %q not found", msg.SessionID)
	}
	return tx.Commit()
}

// ListRecentMessages returns up to limit most-recent turns for a session, OLDEST-FIRST (the order a model
// reads a conversation). A non-existent or empty session yields no rows and no error.
func (store *SQLiteChatSessionStore) ListRecentMessages(ctx context.Context, sessionID string, limit int) ([]ChatTurn, error) {
	if limit <= 0 {
		limit = 12
	}
	// Take the newest `limit` (so an old thread is trimmed to the recent tail), then re-order oldest-first.
	// Order by rowid, NOT created_at: rowid is the monotonic insertion order within a session, whereas
	// created_at is a wall-clock stamp (time.Now) that is NOT guaranteed monotonic — a backward clock step
	// between two appends would otherwise reorder the tail (a real flake: turn-16 sorted before turn-14).
	rows, err := store.db.QueryContext(ctx, `
		SELECT role, content FROM (
			SELECT role, content, rowid AS rid FROM chat_messages
			WHERE session_id = ?
			ORDER BY rid DESC
			LIMIT ?
		) ORDER BY rid ASC
	`, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("list chat messages: %w", err)
	}
	defer rows.Close()

	var turns []ChatTurn
	for rows.Next() {
		var turn ChatTurn
		if err := rows.Scan(&turn.Role, &turn.Content); err != nil {
			return nil, fmt.Errorf("scan chat message: %w", err)
		}
		turns = append(turns, turn)
	}
	return turns, rows.Err()
}

// jsonArrayOrEmpty keeps the NOT NULL json columns valid: a blank caller value becomes "[]".
func jsonArrayOrEmpty(value string) string {
	if strings.TrimSpace(value) == "" {
		return "[]"
	}
	return value
}

// boundedLine collapses a message to a single, rune-bounded line for the session's title/snippet rollups.
func boundedLine(content string, maxRunes int) string {
	line := strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(content))
	if runes := []rune(line); len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return line
}

func newChatMessageID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "msg_" + hex.EncodeToString(raw[:])
	}
	counter := atomic.AddUint64(&fallbackChatSessionCounter, 1)
	return fmt.Sprintf("msg_fallback_%d_%d", time.Now().UTC().UnixNano(), counter)
}

// maxSessionListLimit caps a session-browser listing (bounded query — NASA rule).
const maxSessionListLimit = 200

// ListChatSessions returns one user's sessions, most-recently-updated first, for the session browser. It
// includes archived + compressed sessions (with their flags) so the client can badge and reopen them — this is
// what lets a chat survive a cleared browser, and since ADR-0017 a changed browser too, because the rows
// belong to the user rather than to a cookie. Bounded by limit (0 or over the cap => maxSessionListLimit).
//
// An empty userID returns no rows rather than every row. That is the one case where a missing WHERE value
// would be catastrophic instead of merely wrong, so it is refused explicitly and not left to the query.
func (store *SQLiteChatSessionStore) ListChatSessions(ctx context.Context, userID string, limit int) ([]ChatSession, error) {
	if userID == "" {
		return nil, fmt.Errorf("list chat sessions: %w", ErrUserIDRequired)
	}
	if limit <= 0 || limit > maxSessionListLimit {
		limit = maxSessionListLimit
	}
	rows, err := store.db.QueryContext(ctx, `
		SELECT session_id, user_id, title, snippet, created_at, updated_at, message_count,
		       compressed, restore_notice, archived
		FROM chat_sessions
		WHERE user_id = ?
		ORDER BY updated_at DESC, rowid DESC
		LIMIT ?
	`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list chat sessions: %w", err)
	}
	defer rows.Close()

	out := make([]ChatSession, 0)
	for rows.Next() {
		var session ChatSession
		var createdAt, updatedAt string
		if err := rows.Scan(&session.ID, &session.UserID, &session.Title, &session.Snippet,
			&createdAt, &updatedAt, &session.MessageCount, &session.Compressed, &session.RestoreNotice, &session.Archived); err != nil {
			return nil, fmt.Errorf("scan chat session: %w", err)
		}
		if session.CreatedAt, err = parseSQLiteTime(createdAt); err != nil {
			return nil, err
		}
		if session.UpdatedAt, err = parseSQLiteTime(updatedAt); err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, rows.Err()
}

func (store *SQLiteChatSessionStore) migrate(ctx context.Context) error {
	statements := []string{
		// foreign_keys and journal_mode are NOT here: both are set in storeDSN so they apply to every
		// connection, not just whichever one ran this migration. See storeDSN for why that matters.
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS chat_sessions (
			session_id TEXT PRIMARY KEY,
			local_user_session_id TEXT NOT NULL,
			title TEXT NOT NULL,
			snippet TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			message_count INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0,
			training_capture_enabled INTEGER NOT NULL DEFAULT 1,
			outcome_signal TEXT NOT NULL DEFAULT 'unreviewed',
			pii_flags_json TEXT NOT NULL DEFAULT '[]'
		)`,
		// v1's cookie-keyed index is NOT recreated here, and must never be.
		//
		// This block re-runs on EVERY open, and migration v8 drops both that index and the column it
		// covered. CREATE INDEX IF NOT EXISTS does not help: the index genuinely does not exist after
		// v8, so SQLite proceeds to create it and fails on the missing local_user_session_id column --
		// which made the gateway refuse to open any already-migrated database. Measured, not theorised:
		// it broke seven existing tests the moment v8 landed. The ownership index for chat_sessions is
		// created by v8 instead, keyed on user_id.
		//
		// The CREATE TABLE statements above are left exactly as v1 wrote them. They are harmless --
		// no-ops on an upgraded database, and on a fresh one v8 rebuilds what they create a moment
		// later -- and they are the historical record of what v1 actually built. An index is different
		// from a table here only because v8 deliberately removes it.
		`CREATE TABLE IF NOT EXISTS chat_messages (
			message_id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			role TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
			content TEXT NOT NULL,
			prompt_type TEXT,
			verbosity TEXT,
			retrieved_chunk_ids_json TEXT NOT NULL DEFAULT '[]',
			citations_json TEXT NOT NULL DEFAULT '[]',
			outcome_signal TEXT NOT NULL DEFAULT 'unreviewed',
			edited_text TEXT,
			pii_flags_json TEXT NOT NULL DEFAULT '[]',
			created_at TEXT NOT NULL,
			FOREIGN KEY (session_id) REFERENCES chat_sessions(session_id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS roles (
			name TEXT PRIMARY KEY,
			permissions TEXT NOT NULL DEFAULT '[]',
			builtin INTEGER NOT NULL DEFAULT 0
		)`,
		// Per-user cache + memory preferences (JSON blob), one row per local user session. Governs the semantic
		// response cache (on/off, size cap, retention) and the answer model's context window.
		`CREATE TABLE IF NOT EXISTS user_settings (
			local_user_session_id TEXT PRIMARY KEY,
			settings_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		// The FSE's own profile (identity for email sign-offs + personalisation), one row per local user
		// session. configured=0 until the engineer saves it, which drives the "set up your profile" prompt.
		`CREATE TABLE IF NOT EXISTS fse_profiles (
			local_user_session_id TEXT PRIMARY KEY,
			display_name TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			territory TEXT NOT NULL DEFAULT '',
			service_pod_id TEXT NOT NULL DEFAULT '',
			configured INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	for _, statement := range statements {
		if _, err := store.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply sqlite migration: %w", err)
		}
	}
	// Each migration below is independently version-guarded and runs IN ORDER. They are chained here, not
	// from inside one another: migrateV2ColdStorage returns early when v2 is already applied, so chaining v3
	// from its tail silently skipped v3 on every pre-existing database — the exact upgrade path that matters.
	if err := store.migrateV2ColdStorage(ctx); err != nil {
		return err
	}
	if err := store.migrateV3ControlPlane(ctx); err != nil {
		return err
	}
	if err := store.migrateV4CorpusRegistry(ctx); err != nil {
		return err
	}
	if err := store.migrateV5SourceActivations(ctx); err != nil {
		return err
	}
	if err := store.migrateV6StoragePaths(ctx); err != nil {
		return err
	}
	if err := store.migrateV7RemoteCredentials(ctx); err != nil {
		return err
	}
	if err := store.migrateV8UserDirectory(ctx); err != nil {
		return err
	}
	if err := store.migrateV9Usernames(ctx); err != nil {
		return err
	}
	if err := store.migrateV10TemporaryPasswords(ctx); err != nil {
		return err
	}
	if err := store.migrateV11SessionNetwork(ctx); err != nil {
		return err
	}
	return store.migrateV12ProfileIdentityFromAccount(ctx)
}

// migrateV12ProfileIdentityFromAccount makes the ACCOUNT the one source of a person's name and address.
//
// BUSINESS PURPOSE: fse_profiles carried its own display_name, email and role beside the ones in `users`,
// so the app held two identities per person and neither won. The visible damage: a signed-in engineer
// opened User settings and found blank Name/Email/Role boxes asking for details the gateway already knew,
// while the operator directory showed different values — and the sign-off on customer email drafts came
// from the copy nobody had filled in. Two addresses that can silently disagree is a correctness problem
// on outbound mail, not a cosmetic one.
//
// WHAT SURVIVES HERE is only what the engineer alone can know: their job title and where they work.
// `role` becomes `job_title` because it never was an authz role (the directory's Role is), and the two
// sharing a label is what made a free-text string look like a permission. `territory` and
// `service_pod_id` merge into one `location` — they were never distinguishable on the surface, and a
// row holding both keeps both, joined, rather than losing one.
//
// Table rebuild rather than ALTER: SQLite's DROP COLUMN is recent and its RENAME COLUMN does not
// rewrite CHECK/DEFAULT clauses, so the copy-and-swap is the form that behaves the same on every build
// this gateway might run against. In one transaction, so a crash mid-way leaves the old table intact.
// CRITICALITY: HIGH (identity + what customer mail is signed with). DEPENDS ON: the users table.
func (store *SQLiteChatSessionStore) migrateV12ProfileIdentityFromAccount(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 12`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v12: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`CREATE TABLE fse_profiles_v12 (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			job_title TEXT NOT NULL DEFAULT '',
			location TEXT NOT NULL DEFAULT '',
			configured INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		// The merge keeps BOTH halves when a row has both, so "EMEA" + "POD-1" reads "EMEA / POD-1"
		// rather than quietly dropping the region.
		`INSERT INTO fse_profiles_v12 (user_id, job_title, location, configured, updated_at)
			SELECT user_id, role,
				CASE
					WHEN territory <> '' AND service_pod_id <> '' THEN territory || ' / ' || service_pod_id
					WHEN service_pod_id <> '' THEN service_pod_id
					ELSE territory
				END,
				configured, updated_at
			FROM fse_profiles`,
		`DROP TABLE fse_profiles`,
		`ALTER TABLE fse_profiles_v12 RENAME TO fse_profiles`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (12, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v12 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v12 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV2ColdStorage adds the cold-storage archive table + the per-session compression markers. Guarded by
// the schema_migrations version because ADD COLUMN is NOT idempotent (it errors if the column already exists),
// unlike the IF-NOT-EXISTS v1 statements. Applied once, in a transaction.
func (store *SQLiteChatSessionStore) migrateV2ColdStorage(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 2`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v2: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`ALTER TABLE chat_sessions ADD COLUMN compressed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE chat_sessions ADD COLUMN compressed_at TEXT`,
		`ALTER TABLE chat_sessions ADD COLUMN restore_notice INTEGER NOT NULL DEFAULT 0`,
		// Cold storage: one gzip blob of the session's messages, hot rows deleted. CASCADE so deleting a
		// session drops its archive too.
		`CREATE TABLE IF NOT EXISTS chat_archives (
			session_id TEXT PRIMARY KEY,
			payload_gzip BLOB NOT NULL,
			message_count INTEGER NOT NULL,
			original_bytes INTEGER NOT NULL,
			compressed_bytes INTEGER NOT NULL,
			archived_at TEXT NOT NULL,
			FOREIGN KEY (session_id) REFERENCES chat_sessions(session_id) ON DELETE CASCADE
		)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (2, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v2 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v2 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV3ControlPlane adds the instance-wide settings table.
//
// BUSINESS PURPOSE: the gateway had no instance-scoped storage at all — config.Default() read ~30 env vars
// once at boot and nothing was persisted, so the only way an operator changed anything was editing a file
// and restarting from the Admin PTY. This is the table that ends that. It is deliberately a dumb key/value
// store: which keys are legal, what they mean and what they validate against live in pkg/config, because
// storage must not acquire opinions about config semantics (and pkg/config must not import storage).
//
// One row per setting rather than a single JSON blob, unlike user_settings: per-key reset is a first-class
// action (delete one row), per-key audit names one setting, and a malformed value quarantines ONE setting
// instead of taking out every setting at once.
//
// No value_kind column: the catalog in pkg/config is the single authority on a key's type, and storing the
// kind here would create a second source of truth to disagree with it.
// CRITICALITY: HIGH - the persistence behind every operator-changeable setting.
func (store *SQLiteChatSessionStore) migrateV3ControlPlane(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 3`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v3: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS instance_settings (
			key        TEXT PRIMARY KEY,
			value      TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (3, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v3 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v3 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV4CorpusRegistry adds the corpus registry: the table that turns the two hardcoded snapshot paths
// into administered rows.
//
// THE TWO PARTIAL UNIQUE INDEXES ARE THE POINT. "Exactly one primary, at most one escalation" is a
// cross-row invariant, and the only place it can be enforced atomically against concurrent writers is the
// database. pkg/corpus states the rule in prose an operator can be shown; these indexes make a bug in that
// code fail loudly with a constraint violation instead of silently seating two primary corpora, where the
// one that answers would be whichever row the query happened to return first.
//
// The role and kind VOCABULARIES are deliberately not CHECK constraints. They live in pkg/corpus, and a
// CHECK here would be a second copy that silently refuses a role a later version adds — the storage layer
// stays dumb about meaning, exactly as instance_settings does.
func (store *SQLiteChatSessionStore) migrateV4CorpusRegistry(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 4`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v4: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS corpora (
			id         TEXT PRIMARY KEY,
			label      TEXT NOT NULL,
			path       TEXT NOT NULL,
			role       TEXT NOT NULL,
			kind       TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS corpora_one_primary ON corpora(role) WHERE role = 'primary'`,
		`CREATE UNIQUE INDEX IF NOT EXISTS corpora_one_escalation ON corpora(role) WHERE role = 'escalation'`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (4, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v4 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v4 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV5SourceActivations records which content sources an operator has switched on.
//
// WHAT IS AND IS NOT STORED HERE. The set of providers is CODE (pkg/source) — a source the binary has no
// connector for cannot be made to work by writing a row. This table holds only the operator's decision:
// which of them are active, and where a self-hosted one lives. CREDENTIALS ARE NOT STORED: the Salesforce
// connector already takes its token per request and keeps nothing, and a table of API tokens on the admin
// surface would turn a read of this page into credential disclosure.
//
// Keyed by provider id, so activating twice is an update rather than a second row, and so a provider that is
// later removed from the registry leaves an inert row rather than a dangling reference.
func (store *SQLiteChatSessionStore) migrateV5SourceActivations(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 5`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v5: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS source_activations (
			provider_id TEXT PRIMARY KEY,
			active      INTEGER NOT NULL,
			base_url    TEXT NOT NULL DEFAULT '',
			updated_at  TEXT NOT NULL
		)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (5, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v5 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v5 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV6StoragePaths records the directories an operator has chosen: where documents are READ from, and
// where cleaned files are WRITTEN.
//
// MULTIPLE SOURCES, ONE OUTPUT. Reading from several places is the point — a documents share, a cases
// folder, a mounted drive — so sources are rows. Writing to several at once is not a feature, it is a
// question about which copy is authoritative, so the partial unique index allows exactly one output.
//
// PATHS MAY BE ANYWHERE THE MACHINE CAN REACH, including a mounted network share, which is what "not on this
// machine" means for a program that reads and writes through the filesystem. Nothing is validated here:
// pkg/fsprobe measures what a path actually is, and the API decides what to do about it.
func (store *SQLiteChatSessionStore) migrateV6StoragePaths(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 6`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v6: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS storage_paths (
			id         TEXT PRIMARY KEY,
			kind       TEXT NOT NULL,
			path       TEXT NOT NULL,
			label      TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		// One output, enforced where a concurrent writer cannot slip past it.
		`CREATE UNIQUE INDEX IF NOT EXISTS storage_one_output ON storage_paths(kind) WHERE kind = 'output'`,
		// The same path twice in the same role is never intended: it would be read or written twice and make
		// a removal ambiguous.
		`CREATE UNIQUE INDEX IF NOT EXISTS storage_unique_path ON storage_paths(kind, path)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (6, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v6 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v6 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV7RemoteCredentials adds the credential reference for remote locations.
//
// IT STORES THE NAME OF AN ENVIRONMENT VARIABLE, NEVER A SECRET. The gateway reads the variable at the
// moment it fetches, so the token lives where every other secret in this deployment lives — the environment
// — and the admin surface can report "configured" or "not configured" without ever holding the value. A
// token at rest in this database would make reading the storage page a credential disclosure, which is the
// same reason PATRONUS_ADMIN_PASSCODE and PATRONUS_WORKER_AUTH_TOKEN are environment-only.
//
// ADD COLUMN is not idempotent, so this is version-guarded like its neighbours.
func (store *SQLiteChatSessionStore) migrateV7RemoteCredentials(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 7`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v7: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`ALTER TABLE storage_paths ADD COLUMN credential_env TEXT NOT NULL DEFAULT ''`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (7, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v7 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v7 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV8UserDirectory replaces the anonymous local-session cookie with real user records.
//
// BUSINESS PURPOSE: until now the "user" was a browser cookie (lus_<hex>, pkg/api/local_session.go),
// which could not be revoked, could not hold a role, and gave every new cookie jar a brand-new empty
// workspace with no way back. pkg/authz already defined roles and permissions that nothing could be
// attached to. This migration creates the subject those roles describe, and re-keys every per-user table
// onto it. Ratified as ADR-0017.
//
// CRITICALITY: CRITICAL. It is the only DESTRUCTIVE migration in this file, and it creates the
// authentication tables.
//
// IT PURGES RATHER THAN BACKFILLS, by explicit decision of the Project Lead: the existing rows are owned
// by cookies, and inventing a user to adopt them would fabricate provenance. Emptied: chat_sessions,
// chat_messages, chat_archives, user_settings, fse_profiles. Untouched: roles, instance_settings, corpora,
// source_activations, storage_paths -- operator configuration has nothing to do with identity -- and
// everything outside this database (the LanceDB corpus, the exported snapshot, the table containers).
//
// THERE IS NO "ALTER TABLE" AND NO "RENAME" HERE, AND THAT IS THE WHOLE DESIGN. Two measured facts force it:
//
//   - Since SQLite 3.25, ALTER TABLE ... RENAME rewrites REFERENCES clauses in OTHER tables, so renaming
//     chat_sessions would silently repoint chat_messages and chat_archives at the renamed table. The usual
//     escape hatch -- switching foreign_keys off around the rebuild -- is unavailable, because PRAGMA
//     foreign_keys is a documented NO-OP inside a transaction and storeDSN keeps it on for every connection.
//   - ALTER TABLE ADD COLUMN cannot carry a REFERENCES clause on a NOT NULL column: SQLite requires an
//     added foreign-key column to default to NULL. So adding a NOT NULL user_id with an empty-string
//     default -- the obvious cheap route -- would
//     have produced the one table with no FK to users, i.e. the only table that could still orphan rows --
//     exactly the defect this work exists to remove.
//
// DROP + CREATE under the SAME NAME avoids both: SQLite resolves a foreign key's parent by name when a
// statement is prepared, so the children's clauses keep working across the swap. The cost is that the
// chat_sessions definition below must restate every column v1 and v2 built, which is a real divergence
// risk -- TestMigrateV8_SchemaMatchesAFreshDatabase exists to catch it and this approach should not be
// taken without that test.
//
// DEPENDS ON: upstream -- OpenSQLiteChatSessionStore (runs it), storeDSN (foreign_keys must be ON for the
// CASCADEs below to mean anything). Downstream -- pkg/storage/users.go, pkg/storage/auth_sessions.go,
// pkg/api/auth.go, and every per-user query, which now key on user_id.
func (store *SQLiteChatSessionStore) migrateV8UserDirectory(ctx context.Context) error {
	// The version check runs BEFORE BeginTx, like every migration above it. With SetMaxOpenConns(1) a read
	// issued on store.db between BeginTx and Commit waits forever for the connection the transaction holds,
	// and the symptom is a gateway that hangs at boot with no log line at all.
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 8`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v8: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		// users must exist before anything REFERENCES it.
		//
		// email_folded is a separate column with a UNIQUE index rather than COLLATE NOCASE on email,
		// because NOCASE folds ASCII A-Z only: under it "Arger@x.de" and "arger@x.de" are one row but
		// "Ärger@x.de" and "ärger@x.de" are two, i.e. two accounts for one human. Folding in Go keeps the
		// rule testable and lets a plain WHERE mean what it looks like. The fold is strings.ToLower (case
		// MAPPING) and deliberately not a full Unicode case fold, which maps ß to ss and would merge two
		// real mailboxes.
		//
		// password_hash has NO DEFAULT on purpose. With NOT NULL DEFAULT '' an INSERT that forgot the hash
		// would succeed and create a passwordless account; with no default it errors. Empty string is also
		// not a "no local password" sentinel -- a sentinel whose failure mode is "authenticates" is the
		// opposite of fail-closed, so verification rejects it outright (see pkg/auth/password.go).
		//
		// status is a vocabulary, not a CHECK constraint, matching the rest of this file: the storage layer
		// stays dumb about meaning.
		//
		// role_name carries a real foreign key with ON DELETE RESTRICT because "a role still assigned to a
		// user cannot be deleted" is a cross-row invariant, and the only place it can be enforced atomically
		// against a concurrent writer is the database -- the same argument the corpora partial unique
		// indexes make above. The failure mode it prevents is severe and silent: a dangling role_name makes
		// authz.Can fail closed on EVERY route including chat, and the only evidence is a "permission
		// denied" log that names no cause.
		`CREATE TABLE IF NOT EXISTS users (
			user_id       TEXT PRIMARY KEY,
			email         TEXT NOT NULL,
			email_folded  TEXT NOT NULL,
			display_name  TEXT NOT NULL,
			role_name     TEXT NOT NULL REFERENCES roles(name) ON DELETE RESTRICT,
			password_hash TEXT NOT NULL,
			status        TEXT NOT NULL DEFAULT 'active',
			created_at    TEXT NOT NULL,
			updated_at    TEXT NOT NULL,
			last_login_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS users_email_folded ON users(email_folded)`,
		`CREATE INDEX IF NOT EXISTS idx_users_role ON users(role_name)`,
		// auth_sessions is what finally makes a session revocable. The cookie alone never could be: it had
		// no server-side record, so Revoke() in pkg/api/admin_auth.go had nothing to revoke against and no
		// route ever called it.
		//
		// token_sha256 stores the DIGEST, never the token, so a database dump, a backup or an admin page row
		// yields nothing usable. A plain unsalted SHA-256 is correct here precisely because the input is 256
		// bits of CSPRNG output: there is no dictionary to attack, one-wayness is the only property needed,
		// and running a slow KDF on every authenticated request would be a self-inflicted denial of service.
		// That is the deliberate opposite of the password case in pkg/auth/password.go.
		//
		// expires_at is an INTEGER of unix NANOSECONDS, deviating from this file's all-TEXT timestamp
		// convention, and the deviation is the point. That convention is for stamps that are displayed and
		// never compared; this column exists only to be compared. formatSQLiteTime writes RFC3339Nano, which
		// TRIMS trailing zeros from the fraction, so "...T00:00:00Z" byte-sorts AFTER "...T00:00:00.5Z" --
		// the earlier instant compares as the later one. SweepForCompression in chat_archive.go already
		// carries that bug, where it is a cosmetic misjudgement about which session to compress. On a
		// session expiry it would be an authentication bypass: a long-expired token reading as live.
		`CREATE TABLE IF NOT EXISTS auth_sessions (
			token_sha256 TEXT PRIMARY KEY,
			user_id      TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			expires_at   INTEGER NOT NULL,
			created_at   TEXT NOT NULL,
			last_seen_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_auth_sessions_user ON auth_sessions(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires ON auth_sessions(expires_at)`,
		// Children first. DROP TABLE performs an implicit DELETE FROM that fires ON DELETE CASCADE, so
		// emptying these explicitly makes v8's effect identical whether or not foreign_keys is on -- a
		// future change to storeDSN cannot retroactively change what this migration did.
		`DELETE FROM chat_archives`,
		`DELETE FROM chat_messages`,
		// Redundant: the DROP below takes the table's indexes with it. Kept so that "the cookie-keyed index
		// is gone" is visible to a reader who does not know that.
		`DROP INDEX IF EXISTS idx_chat_sessions_local_user_updated`,
		`DROP TABLE IF EXISTS chat_sessions`,
		// Restated in full: session_id..pii_flags_json are v1, compressed/compressed_at/restore_notice are
		// v2's three ADD COLUMNs. local_user_session_id is gone, replaced by user_id with a real CASCADE.
		// No IF NOT EXISTS: the DROP immediately above means the table cannot exist, and if it somehow does
		// then someone has edited this database by hand and the migration should stop loudly rather than
		// quietly adopt an unknown shape.
		`CREATE TABLE chat_sessions (
			session_id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			snippet TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			message_count INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0,
			training_capture_enabled INTEGER NOT NULL DEFAULT 1,
			outcome_signal TEXT NOT NULL DEFAULT 'unreviewed',
			pii_flags_json TEXT NOT NULL DEFAULT '[]',
			compressed INTEGER NOT NULL DEFAULT 0,
			compressed_at TEXT,
			restore_notice INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_chat_sessions_user_updated
			ON chat_sessions(user_id, updated_at DESC)`,
		// SQLite cannot change a PRIMARY KEY in place, and DROP COLUMN is illegal on one, so these two are
		// rebuilt rather than altered. Nothing is copied across: the rows belonged to cookies.
		`DROP TABLE IF EXISTS user_settings`,
		`CREATE TABLE user_settings (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			settings_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`DROP TABLE IF EXISTS fse_profiles`,
		// HISTORICAL SHAPE — do not modernise. v12 is what turns these five columns into the two the
		// engineer actually owns; rewriting them here instead made v12's own SELECT fail on a fresh
		// database ("no such column: role"), because a migration chain is replayed in order and every
		// step has to find the schema its predecessor really left behind.
		`CREATE TABLE fse_profiles (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			display_name TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			territory TEXT NOT NULL DEFAULT '',
			service_pod_id TEXT NOT NULL DEFAULT '',
			configured INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (8, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v8 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v8 migration: %w", err)
		}
	}
	// The version stamp is the last statement of this same transaction, so "stamped" and "actually applied"
	// are one fact. A database that reports itself migrated but is only half-migrated cannot exist -- which
	// matters more here than anywhere else in this file, because a second run of these DROP TABLE statements
	// would destroy live data rather than merely erroring.
	return tx.Commit()
}

// migrateV9Usernames lets an account be signed into by a username as well as by an email.
//
// BUSINESS PURPOSE: an email is not always what a person knows themselves by, and typing one at a
// shared bench is slower and more error-prone than a short handle. Sign-in now accepts either.
//
// CRITICALITY: HIGH. It widens what resolves to an account, which is the one kind of change that can
// accidentally let one person's identifier reach another person's row.
//
// USERNAMES ARE OPTIONAL, AND NULL WHEN ABSENT. Two consequences, both deliberate:
//
//   - Existing accounts keep working untouched. A column with a NOT NULL default of "" could not have
//     a UNIQUE index, because every account without a username would collide with every other.
//     SQLite treats NULLs in a unique index as distinct, which is exactly the "at most one of each
//     non-empty value" rule this needs.
//   - ADD COLUMN is used rather than a table rebuild, which is legal here only because both columns
//     are nullable: a NOT NULL column needs a default, and an added column carrying a REFERENCES
//     clause must default to NULL. Neither applies.
//
// THE NAMESPACES ARE DISJOINT BY CONSTRUCTION, which is the point of the whole design. A username may
// not contain "@" (enforced in users.go) and an email must, so no folded username can ever equal a
// folded email. That is what lets sign-in resolve an identifier in ONE query instead of trying the
// email column and then the username column -- two lookups would differ in cost depending on which
// matched, which is an account-enumeration oracle of exactly the kind the login path spends a decoy
// hash to avoid.
//
// DEPENDS ON: upstream -- migrate() chains it after v8, which creates the table. Downstream --
// FindByIdentifier in users.go, and the login handler in pkg/api/auth.go.
func (store *SQLiteChatSessionStore) migrateV9Usernames(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 9`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v9: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		// As typed, for display. Never compared.
		`ALTER TABLE users ADD COLUMN username TEXT`,
		// What every lookup compares against, folded by the same rule as email_folded.
		`ALTER TABLE users ADD COLUMN username_folded TEXT`,
		// NULLs are distinct in a SQLite unique index, so this reads as "at most one account per
		// non-empty username" without forcing every account to have one.
		`CREATE UNIQUE INDEX IF NOT EXISTS users_username_folded ON users(username_folded)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (9, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v9 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v9 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV10TemporaryPasswords marks a password that somebody ELSE chose.
//
// BUSINESS PURPOSE: when an administrator creates an account or resets a password, the person it
// belongs to did not choose that password — the administrator knows it, and it has usually travelled
// by a spoken sentence or a note. It is a handover credential, not a secret. This flag is what lets
// the gateway insist the owner replaces it before doing anything else.
//
// CRITICALITY: HIGH. The flag is an authorization input: pkg/api/auth_session.go refuses almost every
// route while it is set, so a column that silently failed to update would either trap somebody in the
// change-password screen or let a handover password keep working indefinitely.
//
// NOT NULL DEFAULT 0 is safe for ADD COLUMN here, unlike v9's nullable username pair: there is no
// unique index on it, so every existing row sharing the value 0 is exactly right. Every account that
// predates this migration chose its own password (the only ways to get one were claiming the instance
// or an administrator typing it, and before now the second case was indistinguishable), so 0 — "not
// temporary" — is the honest default rather than a convenient one.
//
// DEPENDS ON: upstream -- migrate() chains it after v9. Downstream -- SetUserPassword and CreateUser
// set it, ChangeOwnPassword clears it, and AuthGate.RequireUser reads it through AuthSession.
func (store *SQLiteChatSessionStore) migrateV10TemporaryPasswords(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 10`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v10: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`ALTER TABLE users ADD COLUMN password_temporary INTEGER NOT NULL DEFAULT 0`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (10, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v10 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v10 migration: %w", err)
		}
	}
	return tx.Commit()
}

// migrateV11SessionNetwork records which network a session was opened from.
//
// BUSINESS PURPOSE: a session is now kept for as long as the machine stays on that network, and ended
// when it is seen to have moved — an FSE working a site is not asked to sign in again mid-job, and a
// laptop that has left the site is not still holding an open session. This replaces the fixed
// twelve-hour window, which ended sessions by the clock regardless of whether anything had changed.
//
// CRITICALITY: HIGH. It is read on every authenticated request, so a column that failed to populate
// would make every session look like it came from an unknown network — which the comparison treats as
// "no change detected", so it would fail toward KEEPING sessions rather than dropping them. That
// direction is deliberate (see pkg/netid) and worth knowing when reading a bug report.
//
// AN EMPTY network_id MEANS "UNKNOWN", NOT "NO NETWORK". Every session that predates this migration
// was opened before anything was recorded, so there is nothing to compare against and they are left
// alone rather than invalidated — signing out every user to deploy a convenience feature would be an
// odd trade. They acquire a network the next time their owner signs in.
//
// DEPENDS ON: upstream -- migrate() chains it after v10; pkg/netid supplies the value. Downstream --
// LookupAuthSession compares it, and the sweeper deletes rows belonging to a different network.
func (store *SQLiteChatSessionStore) migrateV11SessionNetwork(ctx context.Context) error {
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 11`).Scan(&applied); err != nil {
		return fmt.Errorf("check migration v11: %w", err)
	}
	if applied > 0 {
		return nil
	}
	statements := []string{
		`ALTER TABLE auth_sessions ADD COLUMN network_id TEXT NOT NULL DEFAULT ''`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (11, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`,
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v11 migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply v11 migration: %w", err)
		}
	}
	return tx.Commit()
}

func newChatSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "session_" + hex.EncodeToString(raw[:])
	}
	counter := atomic.AddUint64(&fallbackChatSessionCounter, 1)
	return fmt.Sprintf("session_fallback_%d_%d", time.Now().UTC().UnixNano(), counter)
}

func formatSQLiteTime(value time.Time) string {
	return value.UTC().Format(time.RFC3339Nano)
}

func parseSQLiteTime(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse sqlite time: %w", err)
	}
	return parsed, nil
}

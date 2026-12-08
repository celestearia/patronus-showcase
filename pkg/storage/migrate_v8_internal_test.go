package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"patronus/pkg/authz"
)

// Migration v8 is the only DESTRUCTIVE migration in this package: it empties five tables and rebuilds
// three. Every other migration can be re-run with no worse outcome than an error. These tests exist
// because a mistake here is unrecoverable on an operator's real database, and because the
// drop-and-recreate approach v8 takes deliberately restates a table definition -- a divergence risk
// that only a test can hold still.
//
// The fixture follows this package's established idiom (see TestMigrationV3_UpgradesAPreExistingDatabase
// and TestMigrationV4_UpgradesAnExistingDatabase): forge a historical database by UN-APPLYING the
// migration on a current one, rather than hand-building the whole schema from scratch. The v1/v2 shapes
// below are therefore a fixture of what v8 must consume, not a second copy of the live schema.

// unapplyV8 rewinds a current database to its v7 shape: cookie-keyed per-user tables, no users table,
// no auth_sessions, and no version-8 marker.
//
// IT CLEARS EVERY MARKER ABOVE 7, not a list of them. Each later migration builds on the `users`
// table this drops, so leaving its marker behind would make migrate() skip it on reopen and the
// "upgraded" database would end up missing columns a fresh one has — which is what
// TestMigrateV8_UpgradedSchemaMatchesAFreshOne caught when v9 landed, and would have caught again for
// v10. Stating the intent ("rewind to v7") rather than enumerating versions is what stops this fixture
// needing an edit every time a migration is added.
func unapplyV8(t *testing.T, path string) {
	t.Helper()
	for _, statement := range []string{
		// Children of users first, or the drops below hit the foreign keys v8 installed.
		`DROP TABLE IF EXISTS auth_sessions`,
		`DROP TABLE IF EXISTS user_settings`,
		`DROP TABLE IF EXISTS fse_profiles`,
		`DROP INDEX IF EXISTS idx_chat_sessions_user_updated`,
		`DROP TABLE IF EXISTS chat_sessions`,
		`DROP INDEX IF EXISTS users_email_folded`,
		`DROP INDEX IF EXISTS idx_users_role`,
		`DROP TABLE IF EXISTS users`,
		// v1's chat_sessions plus v2's three ADD COLUMNs, which is exactly what a v7 database holds.
		`CREATE TABLE chat_sessions (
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
			pii_flags_json TEXT NOT NULL DEFAULT '[]',
			compressed INTEGER NOT NULL DEFAULT 0,
			compressed_at TEXT,
			restore_notice INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX idx_chat_sessions_local_user_updated
			ON chat_sessions(local_user_session_id, updated_at DESC)`,
		`CREATE TABLE user_settings (
			local_user_session_id TEXT PRIMARY KEY,
			settings_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE fse_profiles (
			local_user_session_id TEXT PRIMARY KEY,
			display_name TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			territory TEXT NOT NULL DEFAULT '',
			service_pod_id TEXT NOT NULL DEFAULT '',
			configured INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		`DELETE FROM schema_migrations WHERE version > 7`,
	} {
		execOnStoreFile(t, path, statement)
	}
}

// seedV7Rows fills a forged v7 database with per-user rows that v8 must purge AND operator
// configuration that v8 must leave completely alone.
func seedV7Rows(t *testing.T, path string) {
	t.Helper()
	stamp := formatSQLiteTime(time.Now().UTC())
	for _, statement := range []string{
		// Two cookie-owned sessions, for two different cookies.
		`INSERT INTO chat_sessions (session_id, local_user_session_id, title, snippet, created_at, updated_at, message_count)
			VALUES ('session_a', 'lus_alice', 'Alice thread', 'snippet', '` + stamp + `', '` + stamp + `', 2)`,
		`INSERT INTO chat_sessions (session_id, local_user_session_id, title, snippet, created_at, updated_at, message_count)
			VALUES ('session_b', 'lus_bob', 'Bob thread', 'snippet', '` + stamp + `', '` + stamp + `', 1)`,
		`INSERT INTO chat_messages (message_id, session_id, role, content, created_at)
			VALUES ('msg_1', 'session_a', 'user', 'hello', '` + stamp + `')`,
		`INSERT INTO chat_messages (message_id, session_id, role, content, created_at)
			VALUES ('msg_2', 'session_a', 'assistant', 'hi', '` + stamp + `')`,
		`INSERT INTO chat_messages (message_id, session_id, role, content, created_at)
			VALUES ('msg_3', 'session_b', 'user', 'hello again', '` + stamp + `')`,
		`INSERT INTO chat_archives (session_id, payload_gzip, message_count, original_bytes, compressed_bytes, archived_at)
			VALUES ('session_b', X'1f8b', 1, 100, 40, '` + stamp + `')`,
		`INSERT INTO user_settings (local_user_session_id, settings_json, updated_at)
			VALUES ('lus_alice', '{"cache_enabled":true}', '` + stamp + `')`,
		`INSERT INTO user_settings (local_user_session_id, settings_json, updated_at)
			VALUES ('lus_bob', '{"cache_enabled":false}', '` + stamp + `')`,
		`INSERT INTO fse_profiles (local_user_session_id, display_name, email, configured, updated_at)
			VALUES ('lus_alice', 'Alice', 'alice@example.test', 1, '` + stamp + `')`,
		`INSERT INTO fse_profiles (local_user_session_id, display_name, configured, updated_at)
			VALUES ('lus_bob', 'Bob', 1, '` + stamp + `')`,

		// OPERATOR CONFIGURATION. None of this has anything to do with identity, and v8 losing any of
		// it would be a silent catastrophe: a re-registered corpus, a forgotten remote credential
		// variable, a reset instance setting. This is the half of the test that matters most.
		`INSERT INTO roles (name, permissions, builtin) VALUES ('Auditor', '["admin.access"]', 0)`,
		`INSERT INTO instance_settings (key, value, updated_at)
			VALUES ('retrieval.hier_text_k', '7', '` + stamp + `')`,
		`INSERT INTO instance_settings (key, value, updated_at)
			VALUES ('some.other.key', 'kept', '` + stamp + `')`,
		`INSERT INTO corpora (id, label, path, role, kind, updated_at)
			VALUES ('corpus_1', 'Primary snapshot', '/data/patronus.sqlite3', 'primary', 'snapshot', '` + stamp + `')`,
		`INSERT INTO source_activations (provider_id, active, base_url, updated_at)
			VALUES ('salesforce', 1, 'https://example.my.salesforce.com', '` + stamp + `')`,
		`INSERT INTO storage_paths (id, kind, path, label, updated_at, credential_env)
			VALUES ('path_1', 'output', '/data/out', 'Outputs', '` + stamp + `', 'PATRONUS_REMOTE_TOKEN')`,
	} {
		execOnStoreFile(t, path, statement)
	}
}

// newTestToken mints a shape-valid session token without importing pkg/auth, which would make
// pkg/storage depend on pkg/auth purely for a test fixture. The shape is all these tests need; the
// token's cryptographic quality is pkg/auth's own concern and is tested there.
func newTestToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "pas_" + hex.EncodeToString(raw[:]), nil
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// openRawDB opens the database file directly, outside the store, so a test can inspect schema and rows
// without going through the methods under test.
func openRawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestMigrateV8_AgainstASeededV7Database is the path every existing operator database takes, and the
// one a fresh-database test can never reach.
//
// It asserts BOTH halves of v8's contract: the five per-user tables are emptied, and every row of
// operator configuration survives untouched. The second half is the one that would be a disaster to get
// wrong, because nothing about chatting would look broken afterwards -- the corpus would simply be
// unregistered and a remote credential variable forgotten.
func TestMigrateV8_AgainstASeededV7Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v7.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	unapplyV8(t, path)
	seedV7Rows(t, path)

	// Prove the fixture is real before trusting what the migration did to it. Without this, a typo in
	// unapplyV8 would leave the database already at v8 and the whole test would pass vacuously.
	fixture := openRawDB(t, path)
	if got := countRows(t, fixture, "chat_sessions"); got != 2 {
		t.Fatalf("fixture has %d chat_sessions, want 2 — the forged v7 database is not what this test claims", got)
	}
	var v8Present int
	if err := fixture.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 8`).Scan(&v8Present); err != nil {
		t.Fatal(err)
	}
	if v8Present != 0 {
		t.Fatal("fixture still records migration v8, so this test proves nothing")
	}

	reopened := openStoreAt(t, path)
	t.Cleanup(func() { _ = reopened.Close() })
	db := openRawDB(t, path)

	t.Run("the cookie-owned rows are purged", func(t *testing.T) {
		for _, table := range []string{"chat_sessions", "chat_messages", "chat_archives", "user_settings", "fse_profiles"} {
			if got := countRows(t, db, table); got != 0 {
				t.Errorf("%s holds %d rows after v8, want 0 — orphan rows are exactly what this migration exists to remove", table, got)
			}
		}
	})

	t.Run("operator configuration survives byte-identically", func(t *testing.T) {
		var perms string
		var builtin int
		if err := db.QueryRow(`SELECT permissions, builtin FROM roles WHERE name = 'Auditor'`).Scan(&perms, &builtin); err != nil {
			t.Fatalf("the custom role is gone: %v", err)
		}
		if perms != `["admin.access"]` || builtin != 0 {
			t.Errorf("custom role mutated: permissions=%q builtin=%d", perms, builtin)
		}
		if got := countRows(t, db, "instance_settings"); got != 2 {
			t.Errorf("instance_settings holds %d rows, want 2", got)
		}
		var role, corpusPath string
		if err := db.QueryRow(`SELECT role, path FROM corpora WHERE id = 'corpus_1'`).Scan(&role, &corpusPath); err != nil {
			t.Fatalf("the registered corpus is gone: %v", err)
		}
		if role != "primary" || corpusPath != "/data/patronus.sqlite3" {
			t.Errorf("corpus mutated: role=%q path=%q", role, corpusPath)
		}
		var baseURL string
		if err := db.QueryRow(`SELECT base_url FROM source_activations WHERE provider_id = 'salesforce'`).Scan(&baseURL); err != nil {
			t.Fatalf("the source activation is gone: %v", err)
		}
		if baseURL != "https://example.my.salesforce.com" {
			t.Errorf("source activation mutated: base_url=%q", baseURL)
		}
		// credential_env is v7's column and names an environment variable, never a secret. Losing it
		// would silently break remote fetches with no visible cause.
		var credentialEnv string
		if err := db.QueryRow(`SELECT credential_env FROM storage_paths WHERE id = 'path_1'`).Scan(&credentialEnv); err != nil {
			t.Fatalf("the storage path is gone: %v", err)
		}
		if credentialEnv != "PATRONUS_REMOTE_TOKEN" {
			t.Errorf("storage path lost its credential variable: %q", credentialEnv)
		}
	})

	t.Run("the identity tables exist and are empty", func(t *testing.T) {
		for _, table := range []string{"users", "auth_sessions"} {
			if got := countRows(t, db, table); got != 0 {
				t.Errorf("%s holds %d rows on a freshly migrated database, want 0", table, got)
			}
		}
	})

	t.Run("every migration is recorded exactly once", func(t *testing.T) {
		rows, err := db.Query(`SELECT version FROM schema_migrations ORDER BY version`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var versions []int
		for rows.Next() {
			var v int
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			versions = append(versions, v)
		}
		// Deliberately enumerated rather than derived: a derived expectation would pass on a migration
		// that silently stopped running. Adding one means editing this line, which is the point.
		want := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
		if fmt.Sprint(versions) != fmt.Sprint(want) {
			t.Errorf("schema_migrations = %v, want %v", versions, want)
		}
	})
}

// schemaOf returns every table, index and their SQL, so two databases can be compared exactly.
func schemaOf(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		var kind, name, ddl string
		if err := rows.Scan(&kind, &name, &ddl); err != nil {
			t.Fatal(err)
		}
		// Collapse whitespace: the fixture and the live migration indent differently, and this test is
		// about structure, not formatting.
		out.WriteString(kind + " " + name + ": " + strings.Join(strings.Fields(ddl), " ") + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// column is one row of PRAGMA table_info.
type column struct {
	kind     string
	notNull  int
	dflt     sql.NullString
	isPKPart int
}

func columnsOf(t *testing.T, db *sql.DB, table string) map[string]column {
	t.Helper()
	rows, err := db.Query(`SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("table_info %s: %v", table, err)
	}
	defer rows.Close()
	out := map[string]column{}
	for rows.Next() {
		var name string
		var c column
		if err := rows.Scan(&name, &c.kind, &c.notNull, &c.dflt, &c.isPKPart); err != nil {
			t.Fatal(err)
		}
		out[name] = c
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatalf("table %s has no columns — it does not exist", table)
	}
	return out
}

// TestMigrateV8_PreservesEveryColumnItDidNotSetOutToChange is what makes v8's drop-and-recreate
// approach safe to take.
//
// v8 cannot use ALTER TABLE -- a RENAME would rewrite the REFERENCES clauses inside chat_messages and
// chat_archives, and ADD COLUMN cannot attach a foreign key to a NOT NULL column -- so it restates
// chat_sessions in full. That restatement is a standing divergence risk: a forgotten compressed_at, a
// dropped DEFAULT '[]', a lost column nobody notices until a query fails in production.
//
// THE ORACLE HERE IS THE PRE-MIGRATION SCHEMA, READ FROM THE FORGED v7 DATABASE, and that choice is the
// whole point of the test. The obvious version -- compare an upgraded database against a fresh one --
// is VACUOUS, and was: both of those run the same v8 statements, so a column dropped from the
// restatement disappears from both sides and the comparison still passes. Measured, by deleting
// compressed_at and watching that test stay green. Reading table_info BEFORE v8 runs gives an oracle
// v8's own code cannot influence.
func TestMigrateV8_PreservesEveryColumnItDidNotSetOutToChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "columns.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	unapplyV8(t, path)

	before := columnsOf(t, openRawDB(t, path), "chat_sessions")
	if _, ok := before["local_user_session_id"]; !ok {
		t.Fatal("the forged v7 chat_sessions has no local_user_session_id, so this test proves nothing")
	}

	migrated := openStoreAt(t, path)
	if err := migrated.Close(); err != nil {
		t.Fatal(err)
	}
	after := columnsOf(t, openRawDB(t, path), "chat_sessions")

	t.Run("the ownership column is swapped", func(t *testing.T) {
		if _, ok := after["local_user_session_id"]; ok {
			t.Error("local_user_session_id survived v8 — the cookie key is supposed to be gone")
		}
		owner, ok := after["user_id"]
		if !ok {
			t.Fatal("user_id is missing after v8")
		}
		if owner.notNull != 1 {
			t.Error("user_id is nullable; a session with no owner is exactly the orphan this migration removes")
		}
	})

	t.Run("every other column carries over unchanged", func(t *testing.T) {
		for name, want := range before {
			if name == "local_user_session_id" {
				continue
			}
			got, ok := after[name]
			if !ok {
				t.Errorf("column %q was lost by v8's restatement of chat_sessions", name)
				continue
			}
			if got.kind != want.kind {
				t.Errorf("column %q type changed: %q -> %q", name, want.kind, got.kind)
			}
			if got.notNull != want.notNull {
				t.Errorf("column %q NOT NULL changed: %d -> %d", name, want.notNull, got.notNull)
			}
			if got.dflt != want.dflt {
				t.Errorf("column %q default changed: %v -> %v", name, want.dflt, got.dflt)
			}
			if got.isPKPart != want.isPKPart {
				t.Errorf("column %q primary-key membership changed: %d -> %d", name, want.isPKPart, got.isPKPart)
			}
		}
		for name := range after {
			if _, expected := before[name]; !expected && name != "user_id" {
				t.Errorf("v8 introduced an unexpected column %q on chat_sessions", name)
			}
		}
	})

	t.Run("the ownership index is rebuilt on the new key", func(t *testing.T) {
		db := openRawDB(t, path)
		var ddl string
		if err := db.QueryRow(
			`SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_chat_sessions_user_updated'`).Scan(&ddl); err != nil {
			t.Fatalf("the user-keyed ownership index is missing: %v", err)
		}
		if !strings.Contains(ddl, "user_id") {
			t.Errorf("the ownership index does not cover user_id: %s", ddl)
		}
		var stale int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_chat_sessions_local_user_updated'`).Scan(&stale); err != nil {
			t.Fatal(err)
		}
		if stale != 0 {
			t.Error("the cookie-keyed index survived v8")
		}
	})
}

// TestMigrateV8_UpgradedSchemaMatchesAFreshOne is a WEAKER check than the one above and is kept only
// for what it uniquely covers: that the upgrade path and the fresh path converge, so an operator's
// migrated database is not subtly different from a new install's.
//
// It cannot catch a mistake inside v8's own statements, because both sides execute them. That is
// TestMigrateV8_PreservesEveryColumnItDidNotSetOutToChange's job, and the comment there explains why
// this one looked sufficient and was not.
func TestMigrateV8_UpgradedSchemaMatchesAFreshOne(t *testing.T) {
	freshPath := filepath.Join(t.TempDir(), "fresh.sqlite3")
	fresh := openStoreAt(t, freshPath)
	if err := fresh.Close(); err != nil {
		t.Fatal(err)
	}

	upgradedPath := filepath.Join(t.TempDir(), "upgraded.sqlite3")
	seed := openStoreAt(t, upgradedPath)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	unapplyV8(t, upgradedPath)
	upgraded := openStoreAt(t, upgradedPath)
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}

	want := schemaOf(t, openRawDB(t, freshPath))
	got := schemaOf(t, openRawDB(t, upgradedPath))
	if want != got {
		t.Errorf("an upgraded database does not match a fresh one.\n--- fresh ---\n%s\n--- upgraded ---\n%s", want, got)
	}
}

// TestMigrate_IsIdempotentAcrossTwoCalls has the worst blast radius of anything in this file and is the
// cheapest test here.
//
// v8 contains DROP TABLE IF EXISTS followed by a bare CREATE TABLE. A second run of those statements
// would not error -- it would DELETE THE LIVE TABLE and recreate it empty. The version guard is the only
// thing standing between an operator and that outcome, so it is asserted rather than assumed.
//
// It also covers the structural trap this file's own comments warn about: the v1 statement block re-runs
// on every open, and it must not reference anything v8 removed. It did, once: a CREATE INDEX on
// chat_sessions(local_user_session_id) that failed on every already-migrated database because
// IF NOT EXISTS cannot protect a statement whose COLUMN is gone.
func TestMigrate_IsIdempotentAcrossTwoCalls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idempotent.sqlite3")
	store := openStoreAt(t, path)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	owner := seedUser(t, store, "keeper")
	if _, err := store.CreateChatSession(ctx, owner); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	if err := store.migrate(ctx); err != nil {
		t.Fatalf("a second migrate() must be a no-op, not an error: %v", err)
	}

	db := openRawDB(t, path)
	if got := countRows(t, db, "users"); got != 1 {
		t.Errorf("users holds %d rows after a second migrate(), want 1 — v8 re-ran and wiped the directory", got)
	}
	if got := countRows(t, db, "chat_sessions"); got != 1 {
		t.Errorf("chat_sessions holds %d rows after a second migrate(), want 1 — v8 re-ran and wiped live data", got)
	}
	var stamps int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 8`).Scan(&stamps); err != nil {
		t.Fatal(err)
	}
	if stamps != 1 {
		t.Errorf("schema_migrations records version 8 %d times, want 1", stamps)
	}

	// A third open exercises the real boot path, which is where the v1-block regression showed up.
	reopened, err := OpenSQLiteChatSessionStore(path)
	if err != nil {
		t.Fatalf("reopening an already-migrated database must succeed: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if _, err := reopened.ListChatSessions(ctx, owner, 0); err != nil {
		t.Fatalf("the reopened database is not usable: %v", err)
	}
}

// TestMigrateV8_RollsBackEntirelyOnAFailedStatement proves the version stamp cannot outlive a failure.
//
// Because the stamp is the last statement of the same transaction, a database that reports itself
// migrated but is only half-migrated must be unrepresentable. If it were representable, the next open
// would skip v8 and leave the gateway querying columns that do not exist -- with no way to tell.
func TestMigrateV8_RollsBackEntirelyOnAFailedStatement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollback.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	unapplyV8(t, path)
	seedV7Rows(t, path)
	// Poison the migration: a users table of an incompatible shape makes v8's very first statement a
	// no-op (CREATE TABLE IF NOT EXISTS) and its INSERT-time foreign keys inconsistent, while this
	// deliberately conflicting index makes statement 2 fail outright.
	execOnStoreFile(t, path, `CREATE TABLE users (totally TEXT)`)
	execOnStoreFile(t, path, `CREATE INDEX users_email_folded ON users(totally)`)

	_, err := OpenSQLiteChatSessionStore(path)
	if err == nil {
		t.Fatal("opening a database v8 cannot migrate must fail loudly, not silently continue")
	}
	if !strings.Contains(err.Error(), "v8") {
		t.Errorf("the error must name the migration that failed, got: %v", err)
	}

	db := openRawDB(t, path)
	var stamped int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 8`).Scan(&stamped); err != nil {
		t.Fatal(err)
	}
	if stamped != 0 {
		t.Error("v8 failed but recorded itself as applied — the next open would skip it and the database would be permanently half-migrated")
	}
	if got := countRows(t, db, "chat_sessions"); got != 2 {
		t.Errorf("chat_sessions holds %d rows after a failed v8, want the original 2 — the purge was not rolled back", got)
	}
}

// TestMigrateV8_DoesNotDeadlockOnTheSingleConnection guards a failure mode with no symptom.
//
// The store runs SetMaxOpenConns(1). Any read issued on store.db between BeginTx and Commit waits
// forever for the connection the transaction is holding, and the production result is a gateway that
// hangs at boot with nothing in the log. Every migration in this file does its version check BEFORE
// BeginTx for exactly this reason; the timeout turns a hang into a named failure.
func TestMigrateV8_DoesNotDeadlockOnTheSingleConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deadlock.sqlite3")
	store := openStoreAt(t, path)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	unapplyV8(t, path)
	seedV7Rows(t, path)

	done := make(chan error, 1)
	go func() {
		reopened, err := OpenSQLiteChatSessionStore(path)
		if reopened != nil {
			_ = reopened.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("migrate v8: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("migration v8 did not finish — a query ran on store.db inside its own transaction and deadlocked on the single connection")
	}
}

// TestMigrateV8_ForeignKeysAreActuallyEnforced checks the mechanism the whole orphan-prevention design
// rests on, rather than trusting that a REFERENCES clause means anything.
//
// foreign_keys is PER-CONNECTION and defaults to OFF; it is only on because storeDSN puts it in the
// DSN. If someone "simplifies" that string, every cascade in this schema silently stops working and
// nothing else in the suite notices -- deleting a user would leave their threads readable forever.
func TestMigrateV8_ForeignKeysAreActuallyEnforced(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	t.Run("a row cannot name an owner that does not exist", func(t *testing.T) {
		if _, err := store.db.ExecContext(ctx,
			`INSERT INTO chat_sessions (session_id, user_id, title, snippet, created_at, updated_at)
			 VALUES ('s_orphan', 'usr_nope', 't', 's', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err == nil {
			t.Error("chat_sessions accepted an unknown user_id — the foreign key is not being enforced")
		}
		if _, err := store.db.ExecContext(ctx,
			`INSERT INTO auth_sessions (token_sha256, user_id, expires_at, created_at, last_seen_at)
			 VALUES ('deadbeef', 'usr_nope', 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err == nil {
			t.Error("auth_sessions accepted an unknown user_id")
		}
		if _, err := store.db.ExecContext(ctx,
			`INSERT INTO user_settings (user_id, settings_json, updated_at)
			 VALUES ('usr_nope', '{}', '2026-01-01T00:00:00Z')`); err == nil {
			t.Error("user_settings accepted an unknown user_id")
		}
		if _, err := store.db.ExecContext(ctx,
			`INSERT INTO fse_profiles (user_id, updated_at) VALUES ('usr_nope', '2026-01-01T00:00:00Z')`); err == nil {
			t.Error("fse_profiles accepted an unknown user_id")
		}
	})

	t.Run("deleting a user leaves nothing behind", func(t *testing.T) {
		owner := seedUser(t, store, "cascade")
		session, err := store.CreateChatSession(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AppendMessage(ctx, ChatMessageInput{
			SessionID: session.ID, Role: "user", Content: "hello",
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertUserPrefs(ctx, owner, DefaultUserPrefs()); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertFSEProfile(ctx, owner, FSEProfile{DisplayName: "Cascade"}); err != nil {
			t.Fatal(err)
		}
		token, err := newTestToken()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := createTimedSession(ctx, store, owner, token, "", time.Now()); err != nil {
			t.Fatal(err)
		}

		// Deleted directly, bypassing DeleteUser's last-admin guard: this subtest is about the schema,
		// not about the guard.
		if _, err := store.db.ExecContext(ctx, `DELETE FROM users WHERE user_id = ?`, owner); err != nil {
			t.Fatal(err)
		}

		// store.db is read directly here rather than reopening the file: this subtest is about the
		// cascade, and a second connection would only add a way for the assertion to be wrong.
		for _, table := range []string{"chat_sessions", "chat_messages", "user_settings", "fse_profiles", "auth_sessions"} {
			if got := countRows(t, store.db, table); got != 0 {
				t.Errorf("%s still holds %d rows after the owning user was deleted — the cascade did not reach it", table, got)
			}
		}
	})
}

// TestDeleteRole_RefusesARoleStillHeldByAUser covers the invariant the users.role_name foreign key
// exists for.
//
// The failure it prevents is severe and silent: a user pointing at a deleted role makes authz.Can fail
// closed on EVERY route including chat, and the only evidence is a "permission denied" log that names no
// cause. The message must also be actionable -- a raw "FOREIGN KEY constraint failed" reaching the admin
// surface tells an operator nothing they can do something about.
func TestDeleteRole_RefusesARoleStillHeldByAUser(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.CreateRole(ctx, "Auditor", []authz.Permission{authz.PermAdminAccess}); err != nil {
		t.Fatalf("create role: %v", err)
	}
	user, err := store.CreateUser(ctx, CreateUserInput{
		Email: "auditor@example.test", DisplayName: "Auditor One",
		RoleName: "Auditor", PasswordHash: testPasswordHash,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	switch err := store.DeleteRole(ctx, "Auditor"); {
	case err == nil:
		t.Fatal("deleting a role a user still holds must be refused — that user would be denied every route, including chat")
	case !strings.Contains(err.Error(), "still assigned"):
		t.Fatalf("DeleteRole = %v, want ErrRoleInUse; a raw constraint error is not an actionable message", err)
	}
	if _, err := store.GetRole(ctx, "Auditor"); err != nil {
		t.Errorf("the role was removed despite the refusal: %v", err)
	}

	// Reassign, then the delete must succeed — proving the refusal was about the assignment and not a
	// blanket prohibition.
	if _, err := store.UpdateUser(ctx, user.ID, UpdateUserInput{
		DisplayName: "Auditor One", RoleName: authz.RoleUser, Status: UserStatusActive,
	}, authz.RoleAdmin); err != nil {
		t.Fatalf("reassign user: %v", err)
	}
	if err := store.DeleteRole(ctx, "Auditor"); err != nil {
		t.Fatalf("deleting an unassigned role must succeed: %v", err)
	}
}

// TestMigrateV9_AddsUsernamesToAnExistingV8Database covers the path every database that already holds
// accounts will take: it has a `users` table, it has no username columns, and reopening must add them
// WITHOUT disturbing the rows.
//
// The v8 shape is forged by dropping just the two columns and the index, which is the narrowest rewind
// that produces it — unapplyV8 goes further back and would destroy the accounts this test is about.
func TestMigrateV9_AddsUsernamesToAnExistingV8Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v8.sqlite3")
	store := openStoreAt(t, path)
	ctx := context.Background()

	keeper := seedUser(t, store, "keeper")
	if _, err := store.CreateChatSession(ctx, keeper); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Rewind to v8: SQLite 3.35+ can drop a plain column, and the index goes with the marker.
	for _, statement := range []string{
		`DROP INDEX IF EXISTS users_username_folded`,
		`ALTER TABLE users DROP COLUMN username_folded`,
		`ALTER TABLE users DROP COLUMN username`,
		`DELETE FROM schema_migrations WHERE version = 9`,
	} {
		execOnStoreFile(t, path, statement)
	}
	if _, ok := columnsOf(t, openRawDB(t, path), "users")["username"]; ok {
		t.Fatal("the fixture still has a username column, so this test proves nothing")
	}

	reopened := openStoreAt(t, path)
	t.Cleanup(func() { _ = reopened.Close() })

	t.Run("the columns and the unique index arrive", func(t *testing.T) {
		columns := columnsOf(t, openRawDB(t, path), "users")
		for _, name := range []string{"username", "username_folded"} {
			column, ok := columns[name]
			if !ok {
				t.Fatalf("column %q was not added", name)
			}
			// Both must be NULLABLE. A NOT NULL column cannot be added without a default, and a default
			// of "" could not carry a unique index because every account without a username would
			// collide with every other.
			if column.notNull != 0 {
				t.Errorf("column %q is NOT NULL; an optional username must be nullable", name)
			}
		}
		db := openRawDB(t, path)
		var index int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='users_username_folded'`).Scan(&index); err != nil {
			t.Fatal(err)
		}
		if index != 1 {
			t.Error("the unique username index was not created")
		}
	})

	t.Run("the existing account and its session survive", func(t *testing.T) {
		user, err := reopened.GetUser(ctx, keeper)
		if err != nil {
			t.Fatalf("the seeded account is gone: %v", err)
		}
		if user.Username != "" {
			t.Errorf("an account that never had a username reports %q", user.Username)
		}
		sessions, err := reopened.ListChatSessions(ctx, keeper, 0)
		if err != nil || len(sessions) != 1 {
			t.Errorf("the seeded session did not survive: %d rows, err=%v", len(sessions), err)
		}
	})

	t.Run("and it can sign in by email, or gain a username and use that", func(t *testing.T) {
		if _, found, err := reopened.FindByIdentifier(ctx, FoldEmail("keeper@example.test")); err != nil || !found {
			t.Errorf("the pre-existing account cannot be found by its email: found=%v err=%v", found, err)
		}
		if _, err := reopened.UpdateUser(ctx, keeper, UpdateUserInput{
			DisplayName: "Keeper", Username: "keep", RoleName: authz.RoleUser, Status: UserStatusActive,
		}, authz.RoleAdmin); err != nil {
			t.Fatalf("set a username on a migrated account: %v", err)
		}
		if _, found, err := reopened.FindByIdentifier(ctx, FoldUsername("KEEP")); err != nil || !found {
			t.Errorf("the new username does not resolve: found=%v err=%v", found, err)
		}
	})
}

// TestMigrateV10_AddsTheTemporaryFlagToAnExistingDatabase covers the upgrade path for a database that
// already holds accounts.
//
// The interesting assertion is the DEFAULT: every account that predates this migration chose its own
// password — the only ways to have one were claiming the instance or an administrator typing it, and
// before v10 the second case was indistinguishable from the first — so they must all come through as
// NOT temporary. Defaulting the other way would lock every existing user out of everything behind a
// change-password screen on their next request.
func TestMigrateV10_AddsTheTemporaryFlagToAnExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v9.sqlite3")
	store := openStoreAt(t, path)
	ctx := context.Background()
	keeper := seedUser(t, store, "keeper")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	for _, statement := range []string{
		`ALTER TABLE users DROP COLUMN password_temporary`,
		`DELETE FROM schema_migrations WHERE version = 10`,
	} {
		execOnStoreFile(t, path, statement)
	}
	if _, ok := columnsOf(t, openRawDB(t, path), "users")["password_temporary"]; ok {
		t.Fatal("the fixture still has the column, so this test proves nothing")
	}

	reopened := openStoreAt(t, path)
	t.Cleanup(func() { _ = reopened.Close() })

	user, err := reopened.GetUser(ctx, keeper)
	if err != nil {
		t.Fatalf("the seeded account is gone: %v", err)
	}
	if user.PasswordTemporary {
		t.Error("an account that predates this migration is marked as holding a handover password — " +
			"every existing user would be trapped behind a change-password screen")
	}
}

// TestSetUserPassword_DecidesBothTemporarinessAndWhichSessionsSurvive is the store half of the forced
// change. Both fields are easy to get backwards and both matter.
func TestSetUserPassword_DecidesBothTemporarinessAndWhichSessionsSurvive(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("an administrator's reset is temporary and takes every session", func(t *testing.T) {
		user := seedUser(t, store, "reset")
		keep, other := mustToken(t), mustToken(t)
		for _, token := range []string{keep, other} {
			if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SetUserPassword(ctx, SetPasswordInput{
			UserID: user, Hash: testPasswordHash, Temporary: true, KeepSessionToken: "",
		}); err != nil {
			t.Fatal(err)
		}
		if got, _ := store.CountAuthSessionsForUser(ctx, user); got != 0 {
			t.Errorf("%d sessions survived an administrator's reset, want 0", got)
		}
		if after, err := store.GetUser(ctx, user); err != nil || !after.PasswordTemporary {
			t.Errorf("the reset password is not marked temporary (err=%v)", err)
		}
	})

	t.Run("a person's own change clears the flag and keeps the session doing it", func(t *testing.T) {
		user := seedUser(t, store, "self")
		mine, other := mustToken(t), mustToken(t)
		for _, token := range []string{mine, other} {
			if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SetUserPassword(ctx, SetPasswordInput{
			UserID: user, Hash: testPasswordHash, Temporary: false, KeepSessionToken: mine,
		}); err != nil {
			t.Fatal(err)
		}
		// Keeping this one is what stops a forced change bouncing somebody back to sign-in to type
		// their brand-new password a second time.
		if got, _ := lookup(ctx, store, mine, now); !got.Valid() {
			t.Error("the session doing the changing was revoked")
		}
		if got, _ := lookup(ctx, store, other, now); got.Valid() {
			t.Error("another device's session survived a password change")
		}
		if after, err := store.GetUser(ctx, user); err != nil || after.PasswordTemporary {
			t.Errorf("the flag was not cleared by the owner choosing their own password (err=%v)", err)
		}
	})

	t.Run("the session carries the flag, so the gate can read it without a second query", func(t *testing.T) {
		user := seedUser(t, store, "carries")
		token := mustToken(t)
		if _, err := createTimedSession(ctx, store, user, token, "", now); err != nil {
			t.Fatal(err)
		}
		if got, _ := lookup(ctx, store, token, now); got.PasswordTemporary {
			t.Error("a self-chosen password reports as temporary on the session")
		}
		// Set it directly, so this tests the JOIN rather than SetUserPassword's revocation.
		if _, err := store.db.ExecContext(ctx,
			`UPDATE users SET password_temporary = 1 WHERE user_id = ?`, user); err != nil {
			t.Fatal(err)
		}
		if got, _ := lookup(ctx, store, token, now); !got.PasswordTemporary {
			t.Error("the session does not report a handover password, so the gate would admit it")
		}
	})
}

// TestUpgradePasswordHash_ChangesOnlyTheHash. It exists because the obvious implementation — route the
// login-time cost upgrade through SetUserPassword — would silently clear a forced password change and
// sign the person's other devices out for a reason they could not name.
func TestUpgradePasswordHash_ChangesOnlyTheHash(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	user := seedUser(t, store, "upgrade")
	token := mustToken(t)
	if _, err := createTimedSession(ctx, store, user, token, "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		`UPDATE users SET password_temporary = 1 WHERE user_id = ?`, user); err != nil {
		t.Fatal(err)
	}

	const upgraded = "$pbkdf2-sha256$i=700000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := store.UpgradePasswordHash(ctx, user, upgraded); err != nil {
		t.Fatal(err)
	}

	after, err := store.GetUser(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if after.PasswordHash != upgraded {
		t.Error("the hash was not upgraded")
	}
	if !after.PasswordTemporary {
		t.Error("a cost upgrade cleared the forced password change — the secret did not change, so nothing about it should have")
	}
	if got, _ := store.CountAuthSessionsForUser(ctx, user); got != 1 {
		t.Errorf("a cost upgrade revoked %d session(s); it must revoke none", 1-got)
	}
}

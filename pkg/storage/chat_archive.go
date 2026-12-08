package storage

// Cold-storage lifecycle for chat sessions.
//
// BUSINESS PURPOSE: keep the hot chat_messages table small (retention: active chats after 30 days, archived
// chats after 7) WITHOUT losing a conversation — an aged session's turns are gzip'd into one chat_archives
// blob and the hot rows deleted, then rehydrated on reopen. Everything stays in the local gateway SQLite
// (zero egress — chats hold customer data). CRITICALITY: MED — data-moving, so every step is transactional and
// cannot half-apply. DEPENDS ON: chat_sessions, chat_messages, chat_archives (migration v2).
import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// maxSweepPerRun bounds how many sessions one sweep compresses, so a large backlog can't monopolise a tick
// (NASA rule: bounded loops). The remainder is picked up next sweep.
const maxSweepPerRun = 1000

// archivedMessage is the round-trip shape of a turn inside a cold-storage blob — all columns, so a rehydrate
// restores the row faithfully (same id, ordering, citations).
type archivedMessage struct {
	MessageID     string `json:"message_id"`
	Role          string `json:"role"`
	Content       string `json:"content"`
	PromptType    string `json:"prompt_type"`
	Verbosity     string `json:"verbosity"`
	ChunkIDsJSON  string `json:"chunk_ids_json"`
	CitationsJSON string `json:"citations_json"`
	CreatedAt     string `json:"created_at"`
}

// CompressSession moves a session's messages into cold storage: serialise + gzip every turn into one
// chat_archives blob, DELETE the hot chat_messages rows, and mark the session compressed + banner-worthy — all
// in one transaction. A session with no hot messages is a no-op.
func (store *SQLiteChatSessionStore) CompressSession(ctx context.Context, sessionID string) error {
	messages, err := store.readAllMessages(ctx, sessionID)
	if err != nil {
		return err
	}
	if len(messages) == 0 {
		return nil // nothing to compress (already cold, or empty)
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		return fmt.Errorf("marshal archive: %w", err)
	}
	blob, err := gzipBytes(raw)
	if err != nil {
		return err
	}
	now := formatSQLiteTime(time.Now().UTC())

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin compress tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO chat_archives (session_id, payload_gzip, message_count, original_bytes, compressed_bytes, archived_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			payload_gzip = excluded.payload_gzip,
			message_count = excluded.message_count,
			original_bytes = excluded.original_bytes,
			compressed_bytes = excluded.compressed_bytes,
			archived_at = excluded.archived_at
	`, sessionID, blob, len(messages), len(raw), len(blob), now); err != nil {
		return fmt.Errorf("insert archive: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chat_messages WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("delete hot messages: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE chat_sessions SET compressed = 1, compressed_at = ?, restore_notice = 1 WHERE session_id = ?
	`, now, sessionID); err != nil {
		return fmt.Errorf("mark session compressed: %w", err)
	}
	return tx.Commit()
}

// RehydrateSession restores a compressed session's messages back into the hot table and clears the compressed
// marker. The restore_notice banner is LEFT set — it persists until the user dismisses it. Returns false (no
// error) when the session has no archive (not compressed / already rehydrated).
func (store *SQLiteChatSessionStore) RehydrateSession(ctx context.Context, sessionID string) (bool, error) {
	var blob []byte
	err := store.db.QueryRowContext(ctx, `SELECT payload_gzip FROM chat_archives WHERE session_id = ?`, sessionID).Scan(&blob)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read archive: %w", err)
	}
	raw, err := gunzipBytes(blob)
	if err != nil {
		return false, err
	}
	var messages []archivedMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return false, fmt.Errorf("unmarshal archive: %w", err)
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin rehydrate tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, message := range messages {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO chat_messages (message_id, session_id, role, content, prompt_type, verbosity,
				retrieved_chunk_ids_json, citations_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, message.MessageID, sessionID, message.Role, message.Content, message.PromptType, message.Verbosity,
			jsonArrayOrEmpty(message.ChunkIDsJSON), jsonArrayOrEmpty(message.CitationsJSON), message.CreatedAt); err != nil {
			return false, fmt.Errorf("restore message: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chat_archives WHERE session_id = ?`, sessionID); err != nil {
		return false, fmt.Errorf("drop archive: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_sessions SET compressed = 0, compressed_at = NULL WHERE session_id = ?`, sessionID); err != nil {
		return false, fmt.Errorf("clear compressed marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SweepForCompression compresses every eligible not-yet-compressed session: an ACTIVE session idle since
// before activeCutoff, or an ARCHIVED session idle since before archivedCutoff (a shorter window). Bounded to
// maxSweepPerRun per call. Returns how many it compressed.
func (store *SQLiteChatSessionStore) SweepForCompression(ctx context.Context, activeCutoff, archivedCutoff time.Time) (int, error) {
	rows, err := store.db.QueryContext(ctx, `
		SELECT session_id FROM chat_sessions
		WHERE compressed = 0 AND message_count > 0
		  AND ( (archived = 0 AND updated_at < ?) OR (archived = 1 AND updated_at < ?) )
		ORDER BY updated_at ASC
		LIMIT ?
	`, formatSQLiteTime(activeCutoff.UTC()), formatSQLiteTime(archivedCutoff.UTC()), maxSweepPerRun)
	if err != nil {
		return 0, fmt.Errorf("select sweep candidates: %w", err)
	}
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan sweep candidate: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	// Close the cursor BEFORE the per-session writes: the store pins a single SQLite connection, so an open
	// cursor would block CompressSession's transaction.
	_ = rows.Close()

	compressed := 0
	for _, id := range ids {
		if err := store.CompressSession(ctx, id); err != nil {
			return compressed, fmt.Errorf("compress %s: %w", id, err)
		}
		compressed++
	}
	return compressed, nil
}

// DismissRestoreNotice clears the cold-storage banner for a session (the user acknowledged it).
func (store *SQLiteChatSessionStore) DismissRestoreNotice(ctx context.Context, sessionID string) error {
	if _, err := store.db.ExecContext(ctx, `UPDATE chat_sessions SET restore_notice = 0 WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("dismiss restore notice: %w", err)
	}
	return nil
}

// DisplayMessage is a turn shaped for the session browser (what the client needs to re-render a thread).
type DisplayMessage struct {
	Role          string
	Content       string
	CitationsJSON string
	CreatedAt     string
}

// ReadSessionMessages returns a session's turns for DISPLAY, oldest-first. If the session is in cold storage it
// reads from the archive WITHOUT rehydrating — viewing an archived chat must not un-archive it (only continuing
// it, via the Chat handler, restores the hot rows). An unknown/empty session yields no messages.
func (store *SQLiteChatSessionStore) ReadSessionMessages(ctx context.Context, sessionID string) ([]DisplayMessage, error) {
	hot, err := store.readDisplayFromHot(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if len(hot) > 0 {
		return hot, nil
	}
	return store.readDisplayFromArchive(ctx, sessionID)
}

func (store *SQLiteChatSessionStore) readDisplayFromHot(ctx context.Context, sessionID string) ([]DisplayMessage, error) {
	rows, err := store.db.QueryContext(ctx, `
		SELECT role, content, citations_json, created_at
		FROM chat_messages WHERE session_id = ?
		ORDER BY rowid ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("read display messages: %w", err)
	}
	defer rows.Close()
	out := make([]DisplayMessage, 0)
	for rows.Next() {
		var message DisplayMessage
		if err := rows.Scan(&message.Role, &message.Content, &message.CitationsJSON, &message.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan display message: %w", err)
		}
		out = append(out, message)
	}
	return out, rows.Err()
}

func (store *SQLiteChatSessionStore) readDisplayFromArchive(ctx context.Context, sessionID string) ([]DisplayMessage, error) {
	var blob []byte
	err := store.db.QueryRowContext(ctx, `SELECT payload_gzip FROM chat_archives WHERE session_id = ?`, sessionID).Scan(&blob)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read archive for display: %w", err)
	}
	raw, err := gunzipBytes(blob)
	if err != nil {
		return nil, err
	}
	var archived []archivedMessage
	if err := json.Unmarshal(raw, &archived); err != nil {
		return nil, fmt.Errorf("unmarshal archive for display: %w", err)
	}
	out := make([]DisplayMessage, 0, len(archived))
	for _, message := range archived {
		out = append(out, DisplayMessage{
			Role:          message.Role,
			Content:       message.Content,
			CitationsJSON: message.CitationsJSON,
			CreatedAt:     message.CreatedAt,
		})
	}
	return out, nil
}

// readAllMessages returns every hot turn of a session, oldest-first, with all columns for a faithful archive.
func (store *SQLiteChatSessionStore) readAllMessages(ctx context.Context, sessionID string) ([]archivedMessage, error) {
	rows, err := store.db.QueryContext(ctx, `
		SELECT message_id, role, content, prompt_type, verbosity, retrieved_chunk_ids_json, citations_json, created_at
		FROM chat_messages WHERE session_id = ?
		ORDER BY rowid ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("read messages: %w", err)
	}
	defer rows.Close()
	out := make([]archivedMessage, 0)
	for rows.Next() {
		var message archivedMessage
		var promptType, verbosity sql.NullString
		if err := rows.Scan(&message.MessageID, &message.Role, &message.Content, &promptType, &verbosity,
			&message.ChunkIDsJSON, &message.CitationsJSON, &message.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		message.PromptType = promptType.String
		message.Verbosity = verbosity.String
		out = append(out, message)
	}
	return out, rows.Err()
}

func gzipBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	if _, err := writer.Write(raw); err != nil {
		return nil, fmt.Errorf("gzip write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("gzip close: %w", err)
	}
	return buf.Bytes(), nil
}

func gunzipBytes(blob []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return nil, fmt.Errorf("gzip reader: %w", err)
	}
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("gzip read: %w", err)
	}
	return raw, nil
}

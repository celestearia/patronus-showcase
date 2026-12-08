// Session-store statistics for the Admin "DB health" surface.
//
// BUSINESS PURPOSE: that panel reported "SQLite · local" and a promise that "detailed gauges land in a
// later build" — a fixture standing in for the one store the gateway actually owns. These are the counts
// an operator needs to answer "is my history being kept, and is it growing".
//
// COUNTED, NOT ESTIMATED. Every number is a COUNT(*) or a file stat. The on-disk size includes the WAL,
// because a WAL-mode database keeps recent writes there: reporting the main file alone would show a
// database that appeared not to grow while it was being written to all day.
// CRITICALITY: MED - observability over the store; no answer path depends on it.
package storage

import (
	"context"
	"fmt"
	"os"
)

// SessionStoreStats is a measured snapshot of the gateway's own database.
type SessionStoreStats struct {
	Path string `json:"path"`
	// SizeBytes is the main database plus its WAL and shared-memory files, which is what the store
	// actually occupies between checkpoints.
	SizeBytes  int64 `json:"size_bytes"`
	Sessions   int   `json:"sessions"`
	Archived   int   `json:"archived"`
	Compressed int   `json:"compressed"`
	Messages   int   `json:"messages"`
	// ColdArchives is the number of sessions whose messages live only in compressed cold storage.
	ColdArchives int `json:"cold_archives"`
	Roles        int `json:"roles"`
	Settings     int `json:"settings"`
}

// SessionStoreStats reads the counts in one pass. A failing count fails the whole call rather than
// returning a partial snapshot: a zero that means "we could not count" is indistinguishable from a zero
// that means "there are none", and the panel would render the wrong one confidently.
func (store *SQLiteChatSessionStore) SessionStoreStats(ctx context.Context, path string) (SessionStoreStats, error) {
	stats := SessionStoreStats{Path: path}
	counts := []struct {
		into  *int
		query string
	}{
		{&stats.Sessions, `SELECT COUNT(*) FROM chat_sessions`},
		{&stats.Archived, `SELECT COUNT(*) FROM chat_sessions WHERE archived = 1`},
		{&stats.Compressed, `SELECT COUNT(*) FROM chat_sessions WHERE compressed = 1`},
		{&stats.Messages, `SELECT COUNT(*) FROM chat_messages`},
		{&stats.ColdArchives, `SELECT COUNT(*) FROM chat_archives`},
		{&stats.Roles, `SELECT COUNT(*) FROM roles`},
		{&stats.Settings, `SELECT COUNT(*) FROM instance_settings`},
	}
	for _, count := range counts {
		if err := store.db.QueryRowContext(ctx, count.query).Scan(count.into); err != nil {
			return SessionStoreStats{}, fmt.Errorf("count via %q: %w", count.query, err)
		}
	}
	stats.SizeBytes = databaseBytes(path)
	return stats, nil
}

// databaseBytes sums the SQLite file set. Returns 0 when the path is unreadable — the caller renders an
// absent size as unknown rather than as an empty database.
func databaseBytes(path string) int64 {
	if path == "" {
		return 0
	}
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, err := os.Stat(path + suffix); err == nil {
			total += info.Size()
		}
	}
	return total
}

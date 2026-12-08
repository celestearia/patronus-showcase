package obsd

import (
	"os"
	"path/filepath"
	"sync"
)

// rotatingFile is a size-bounded event sink: append to <path>, and when it would exceed maxBytes, rename
// it to <path>.1 (replacing any previous) and start a fresh file.
//
// ROTATION LIVES HERE AND NOWHERE ELSE. The gateway's fallback writer appends to the same path when this
// daemon is unreachable, and two rotating writers would race on the rename and could discard each
// other's generation. The fallback therefore never rotates; this process brings the file back under its
// cap when it returns. A briefly oversized file is a much smaller problem than a lost generation.
//
// WHY TWO FILES AND NOT N: this runs on a laptop, and the question it serves is "what happened before I
// restarted the gateway five minutes ago" — not "what happened last Tuesday". Two files give a hard,
// predictable ceiling (2 × maxBytes) with no retention policy to reason about and no dependency. An
// N-file scheme would be more code for a question nobody is asking.
//
// The rename-and-replace is deliberate: the previous .1 is DISCARDED, so disk use cannot creep.
type rotatingFile struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	file     *os.File
	written  int64
}

// newRotatingFile opens (or creates) the log file and sizes the counter from what is already on disk, so
// a restart does not reset the budget and let the file grow past the cap.
func newRotatingFile(path string, maxBytes int64) (*rotatingFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &rotatingFile{path: path, maxBytes: maxBytes, file: file, written: info.Size()}, nil
}

// Write appends, rotating first when this write would cross the cap.
//
// A single write larger than the whole budget is still written in full rather than split or dropped: a
// truncated log line is worse than a briefly oversized file, and the next write rotates it away.
func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.written > 0 && r.written+int64(len(p)) > r.maxBytes {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.file.Write(p)
	r.written += int64(n)
	return n, err
}

// rotate closes the current file, moves it to <path>.1 (overwriting the previous generation), and opens a
// fresh one. Caller holds the lock.
func (r *rotatingFile) rotate() error {
	if err := r.file.Close(); err != nil {
		return err
	}
	if err := os.Rename(r.path, r.path+".1"); err != nil {
		// A failed rename must not lose the sink: reopen the original and keep appending. The file
		// exceeds its cap until the next attempt, which is strictly better than logging nothing.
		file, openErr := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if openErr != nil {
			return openErr
		}
		r.file = file
		return err
	}
	file, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	r.file, r.written = file, 0
	return nil
}

// Close releases the file.
// Path is where this file lives, for the daemon's health report.
func (r *rotatingFile) Path() string { return r.path }

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

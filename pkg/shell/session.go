// Package shell manages interactive PTY sessions for the operator Admin console.
//
// BUSINESS PURPOSE: back the Admin "operator console" with a real login shell on the gateway host — the
// operator's own machine — so control that isn't a dashboard button is one terminal away (like SSH). A
// session is one PTY running the login shell; the manager tracks live sessions so keystrokes/resize can
// reach the right PTY and every session is torn down on disconnect.
//
// CRITICALITY: HIGH — remote code execution BY DESIGN. It is reachable ONLY behind admin elevation (the
// route gate, pkg/api/shell.go) on a loopback / trusted-network gateway; the compensating control is that
// admin access must be network-restricted (see memory: patronus-admin-shell-network-trust). Bounds here:
// a max on concurrent sessions, an idle timeout, and the PTY process is killed when its stream ends or the
// session is closed. No client input reaches the spawned command's argv — only the shell's own stdin.
//
// DEPENDENCIES: github.com/creack/pty; consumed by pkg/api/shell.go.
package shell

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/creack/pty"
)

// DefaultMaxSessions and DefaultIdleTimeout bound resource use — a single local operator never needs many
// shells, and an abandoned one must not linger with a live process.
const (
	DefaultMaxSessions = 4
	DefaultIdleTimeout = 15 * time.Minute
)

var (
	// ErrTooManySessions is returned by Open when the concurrent-session cap is reached.
	ErrTooManySessions = errors.New("too many shell sessions")
)

// spawnFunc starts a PTY-backed process; injected so tests exercise the manager without a real shell.
type spawnFunc func(shellPath, dir string) (*os.File, *exec.Cmd, error)

// Manager owns the live PTY sessions. All fields are guarded by mu; the injectable seams (spawn, newID)
// are set once at construction and never mutated concurrently.
type Manager struct {
	mu          sync.Mutex
	sessions    map[string]*Session
	maxSessions int
	idleTimeout time.Duration
	shell       string
	dir         string
	newID       func() string
	spawn       spawnFunc
}

// NewManager builds a Manager with production defaults: the operator's login shell, the gateway's working
// directory, and real PTY spawning.
func NewManager() *Manager {
	return &Manager{
		sessions:    make(map[string]*Session),
		maxSessions: DefaultMaxSessions,
		idleTimeout: DefaultIdleTimeout,
		shell:       defaultShell(),
		dir:         defaultDir(),
		newID:       randomID,
		spawn:       spawnPTY,
	}
}

// Open spawns a new PTY session, or ErrTooManySessions when the cap is reached. The count check, spawn,
// and registration happen under one lock so the cap is a hard invariant even under concurrent Opens.
func (m *Manager) Open() (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sessions) >= m.maxSessions {
		return nil, ErrTooManySessions
	}
	ptmx, cmd, err := m.spawn(m.shell, m.dir)
	if err != nil {
		return nil, err
	}
	sess := &Session{id: m.newID(), ptmx: ptmx, cmd: cmd, mgr: m}
	sess.idle = time.AfterFunc(m.idleTimeout, sess.Close)
	m.sessions[sess.id] = sess
	return sess, nil
}

// Get returns the live session for id, or (nil, false) if none — so a stray input/resize is a 404, never
// a write into the wrong PTY.
func (m *Manager) Get(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[id]
	return sess, ok
}

// Len is the number of live sessions (used by tests and, later, an admin gauge).
func (m *Manager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Session is one live PTY plus the process attached to it.
type Session struct {
	id      string
	ptmx    *os.File
	cmd     *exec.Cmd
	mgr     *Manager
	idle    *time.Timer
	closing sync.Once
}

// ID is the opaque session handle the browser echoes back on input/resize.
func (s *Session) ID() string { return s.id }

// Read pulls the next chunk of shell output (blocks until data or the PTY closes). Closing the session
// unblocks it with an error, which the streaming handler treats as end-of-session.
func (s *Session) Read(p []byte) (int, error) { return s.ptmx.Read(p) }

// Write feeds keystrokes to the shell's stdin and resets the idle timer (input == activity).
func (s *Session) Write(data []byte) (int, error) {
	if s.idle != nil {
		s.idle.Reset(s.mgr.idleTimeout)
	}
	return s.ptmx.Write(data)
}

// Resize matches the PTY window to the browser terminal so full-screen programs (vim, htop) render right.
func (s *Session) Resize(cols, rows uint16) error {
	return pty.Setsize(s.ptmx, &pty.Winsize{Cols: cols, Rows: rows})
}

// Close tears the session down exactly once: stop the idle timer, drop it from the manager, then close
// the PTY and kill the process. The idle-timer field and the map are touched under the manager lock (so
// they don't race with Open, which assigns s.idle under the same lock); the blocking teardown (PTY close,
// process reap) happens outside the lock. Idempotent — the idle timer and the stream handler both call it.
func (s *Session) Close() {
	s.closing.Do(func() {
		s.mgr.mu.Lock()
		if s.idle != nil {
			s.idle.Stop()
		}
		delete(s.mgr.sessions, s.id)
		s.mgr.mu.Unlock()
		_ = s.ptmx.Close()
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
			_ = s.cmd.Wait() // reap the process so it doesn't linger as a zombie
		}
	})
}

// spawnPTY starts the login shell attached to a fresh PTY, in the given directory, advertising a modern
// terminal so colour + cursor addressing work.
func spawnPTY(shellPath, dir string) (*os.File, *exec.Cmd, error) {
	cmd := exec.Command(shellPath, "-i")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	ptmx, err := pty.Start(cmd)
	if err != nil {
		return nil, nil, err
	}
	return ptmx, cmd, nil
}

func defaultShell() string {
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}

func defaultDir() string {
	if dir := os.Getenv("PATRONUS_SHELL_DIR"); dir != "" {
		return dir
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "/"
}

func randomID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is catastrophic; a time-seeded fallback still yields a usable handle.
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(buf)
}

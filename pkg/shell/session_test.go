package shell

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

// fakeSpawn returns a harmless *os.File (a temp file) as the "PTY" and a process-less command, so the
// manager's bookkeeping (caps, lookup, close, idle) can be exercised without a real shell.
func fakeSpawn(t *testing.T) spawnFunc {
	return func(_, _ string) (*os.File, *exec.Cmd, error) {
		f, err := os.CreateTemp(t.TempDir(), "pty")
		if err != nil {
			return nil, nil, err
		}
		return f, &exec.Cmd{}, nil
	}
}

func newTestManager(max int, idle time.Duration, spawn spawnFunc) *Manager {
	var i int
	return &Manager{
		sessions:    make(map[string]*Session),
		maxSessions: max,
		idleTimeout: idle,
		shell:       "sh",
		dir:         "/",
		newID:       func() string { i++; return fmt.Sprintf("s%d", i) },
		spawn:       spawn,
	}
}

func TestOpenEnforcesMaxSessions(t *testing.T) {
	m := newTestManager(2, time.Minute, fakeSpawn(t))
	if _, err := m.Open(); err != nil {
		t.Fatalf("open 1: %v", err)
	}
	if _, err := m.Open(); err != nil {
		t.Fatalf("open 2: %v", err)
	}
	if _, err := m.Open(); err != ErrTooManySessions {
		t.Fatalf("open 3 err = %v, want ErrTooManySessions", err)
	}
	if m.Len() != 2 {
		t.Fatalf("len = %d, want 2", m.Len())
	}
}

func TestGetThenCloseRemovesSession(t *testing.T) {
	m := newTestManager(4, time.Minute, fakeSpawn(t))
	sess, err := m.Open()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Get(sess.ID()); !ok || got != sess {
		t.Fatalf("Get(%q) did not return the live session", sess.ID())
	}
	if _, ok := m.Get("nope"); ok {
		t.Fatalf("Get of unknown id should be false")
	}
	sess.Close()
	if _, ok := m.Get(sess.ID()); ok {
		t.Fatalf("session still present after Close")
	}
	if m.Len() != 0 {
		t.Fatalf("len = %d, want 0", m.Len())
	}
	// A freed slot lets a new session open even at cap boundaries.
	if _, err := m.Open(); err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	m := newTestManager(4, time.Minute, fakeSpawn(t))
	sess, err := m.Open()
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
	sess.Close() // must not panic or double-delete
	if m.Len() != 0 {
		t.Fatalf("len = %d, want 0", m.Len())
	}
}

func TestIdleTimeoutClosesSession(t *testing.T) {
	m := newTestManager(4, 15*time.Millisecond, fakeSpawn(t))
	if _, err := m.Open(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for m.Len() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("idle session never closed; len = %d", m.Len())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Hammer Open/Get/Close from many goroutines; run under -race. The cap must never be exceeded and the
// map must survive concurrent mutation, with every opened session closed at the end.
func TestConcurrentOpenCloseNoRace(t *testing.T) {
	m := newTestManager(4, time.Minute, fakeSpawn(t))
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				sess, err := m.Open()
				_ = m.Len()
				if err != nil {
					continue // cap reached — legitimate
				}
				if l := m.Len(); l > 4 {
					t.Errorf("cap exceeded: len = %d", l)
				}
				_, _ = m.Get(sess.ID())
				sess.Close()
			}
		}()
	}
	wg.Wait()
	if m.Len() != 0 {
		t.Fatalf("len = %d after drain, want 0", m.Len())
	}
}

// A real PTY: `cat` echoes stdin, so a write comes back out; resize must succeed on a genuine tty.
// Skipped where a PTY can't be allocated.
func TestRealPTYEchoAndResize(t *testing.T) {
	catSpawn := func(_, _ string) (*os.File, *exec.Cmd, error) {
		cmd := exec.Command("cat")
		ptmx, err := pty.Start(cmd)
		return ptmx, cmd, err
	}
	m := newTestManager(4, time.Minute, catSpawn)
	sess, err := m.Open()
	requirePTY(t, err)
	defer sess.Close()

	if err := sess.Resize(80, 24); err != nil {
		t.Fatalf("resize a real pty: %v", err)
	}
	if _, err := sess.Write([]byte("hello\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 256)
		n, _ := sess.Read(buf)
		got <- string(buf[:n])
	}()
	select {
	case out := <-got:
		if !strings.Contains(out, "hello") {
			t.Fatalf("echo = %q, want it to contain \"hello\"", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no echo from the pty within 3s")
	}
}

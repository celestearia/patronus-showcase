package shell

import (
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"testing"
)

// NewManager and the three default-resolution helpers behind it were at 0%: the production
// construction path was never exercised, so a bad default (an empty shell, a "/" working directory,
// a colliding session id) would only ever have shown up on a live Admin shell.

func TestNewManagerUsesProductionDefaults(t *testing.T) {
	m := NewManager()
	if m.sessions == nil {
		t.Error("session map must be initialised, or Open panics")
	}
	if m.maxSessions != DefaultMaxSessions {
		t.Errorf("maxSessions = %d, want %d", m.maxSessions, DefaultMaxSessions)
	}
	if m.idleTimeout != DefaultIdleTimeout {
		t.Errorf("idleTimeout = %v, want %v", m.idleTimeout, DefaultIdleTimeout)
	}
	if m.shell == "" {
		t.Error("shell must never be empty — exec.Command(\"\") spawns nothing")
	}
	if m.dir == "" {
		t.Error("dir must never be empty")
	}
	if m.newID == nil || m.spawn == nil {
		t.Error("newID and spawn must both be wired")
	}
}

func TestDefaultShellPrefersSHELLThenFallsBack(t *testing.T) {
	t.Setenv("SHELL", "/usr/bin/fish")
	if got := defaultShell(); got != "/usr/bin/fish" {
		t.Errorf("want the SHELL env var, got %q", got)
	}
	t.Setenv("SHELL", "")
	got := defaultShell()
	if got != "/bin/bash" && got != "/bin/sh" {
		t.Errorf("fallback must be a real shell, got %q", got)
	}
	if _, err := os.Stat(got); err != nil {
		t.Errorf("the fallback shell %q does not exist: %v", got, err)
	}
}

func TestDefaultDirPrefersTheOverrideAndIsNeverEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATRONUS_SHELL_DIR", dir)
	if got := defaultDir(); got != dir {
		t.Errorf("want the override %q, got %q", dir, got)
	}
	t.Setenv("PATRONUS_SHELL_DIR", "")
	if got := defaultDir(); got == "" {
		t.Error("defaultDir must never return an empty path")
	}
}

// Session ids address a live PTY over HTTP. A short, guessable, or colliding id would let one admin
// request land on another admin's shell, so the shape and uniqueness are part of the contract.
func TestRandomIDIsLongHexAndUnique(t *testing.T) {
	const n = 2000
	seen := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		id := randomID()
		if len(id) != 32 {
			t.Fatalf("id %q has length %d, want 32 hex chars (16 bytes)", id, len(id))
		}
		if _, err := hex.DecodeString(id); err != nil {
			t.Fatalf("id %q is not hex: %v", id, err)
		}
		if id != strings.ToLower(id) {
			t.Fatalf("id %q must be lower-case hex so comparisons are stable", id)
		}
		if seen[id] {
			t.Fatalf("duplicate session id after %d draws: %q", i, id)
		}
		seen[id] = true
	}
}

func TestRandomIDIsSafeUnderConcurrency(t *testing.T) {
	const workers, each = 16, 200
	var mu sync.Mutex
	seen := make(map[string]bool, workers*each)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]string, 0, each)
			for i := 0; i < each; i++ {
				local = append(local, randomID())
			}
			mu.Lock()
			defer mu.Unlock()
			for _, id := range local {
				if seen[id] {
					t.Errorf("duplicate id across goroutines: %q", id)
				}
				seen[id] = true
			}
		}()
	}
	wg.Wait()
}

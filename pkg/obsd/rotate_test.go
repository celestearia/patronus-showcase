package obsd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// files reports which generations exist, so "exactly two, never three" is checkable.
func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func totalBytes(t *testing.T, dir string) int64 {
	t.Helper()
	var total int64
	for _, name := range files(t, dir) {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	return total
}

// The whole point of the two-generation scheme: disk use has a ceiling that does not creep.
func TestRotationIsBoundedToTwoGenerations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "patronus.log")
	const cap0 = 1024

	w, err := newRotatingFile(path, cap0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Write far past the cap — enough for many rotations.
	line := []byte(strings.Repeat("x", 100) + "\n")
	for i := 0; i < 500; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}

	got := files(t, dir)
	if len(got) != 2 {
		t.Fatalf("after 50KB through a 1KB cap there are %d files (%v), want exactly 2", len(got), got)
	}
	if total := totalBytes(t, dir); total > 2*cap0+int64(len(line)) {
		t.Errorf("total on disk %d exceeds the 2x cap ceiling (%d)", total, 2*cap0)
	}
}

// A line bigger than the entire budget must still be written whole. A truncated log line is worse than a
// briefly oversized file, and the next write rotates it away.
func TestWriteLargerThanCapIsNotTruncated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "patronus.log")
	w, err := newRotatingFile(path, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	big := []byte(strings.Repeat("y", 500))
	n, err := w.Write(big)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(big) {
		t.Fatalf("wrote %d of %d bytes — the line was truncated", n, len(big))
	}
}

// A restart must not reset the size budget, or the file grows past the cap one restart at a time.
func TestSizeAccountingSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "patronus.log")

	w1, err := newRotatingFile(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w1.Write([]byte(strings.Repeat("a", 150))); err != nil {
		t.Fatal(err)
	}
	if err := w1.Close(); err != nil {
		t.Fatal(err)
	}

	w2, err := newRotatingFile(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	if w2.written != 150 {
		t.Fatalf("reopened with written=%d, want 150 — a restart would reset the budget", w2.written)
	}
	// This write crosses the cap, so it must rotate rather than append.
	if _, err := w2.Write([]byte(strings.Repeat("b", 100))); err != nil {
		t.Fatal(err)
	}
	if got := files(t, dir); len(got) != 2 {
		t.Errorf("expected rotation on reopen+write, got files %v", got)
	}
}

// Empty and zero-length writes must not rotate or panic.
func TestDegenerateWrites(t *testing.T) {
	dir := t.TempDir()
	w, err := newRotatingFile(filepath.Join(dir, "patronus.log"), 128)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for _, p := range [][]byte{nil, {}, []byte("\n")} {
		if _, err := w.Write(p); err != nil {
			t.Fatalf("degenerate write failed: %v", err)
		}
	}
	if got := files(t, dir); len(got) != 1 {
		t.Errorf("degenerate writes rotated: %v", got)
	}
}

// Close must be idempotent — the server may close on a path that already closed.
func TestCloseIsIdempotent(t *testing.T) {
	w, err := newRotatingFile(filepath.Join(t.TempDir(), "p.log"), 128)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("second Close returned %v, want nil", err)
	}
}

// Many goroutines serve requests concurrently; the sink is shared. Run under -race.
func TestRotationIsConcurrencySafe(t *testing.T) {
	dir := t.TempDir()
	w, err := newRotatingFile(filepath.Join(dir, "patronus.log"), 2048)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := w.Write([]byte(fmt.Sprintf("g%02d-%02d %s\n", i, j, strings.Repeat("z", 40)))); err != nil {
					t.Errorf("concurrent write: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	if got := files(t, dir); len(got) > 2 {
		t.Errorf("concurrent rotation produced %d files: %v", len(got), got)
	}
}

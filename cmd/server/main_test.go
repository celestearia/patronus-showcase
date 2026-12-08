// Lifecycle events: a restart must be visible in the console.
//
// BUSINESS PURPOSE: the gateway announced its start and stop with log.Printf, which goes to stderr and
// never reaches the observability sink — so the console showed no boundary between one process's events
// and the next's, and a restart was only inferable from a burst of subsystem.state lines. Worse, a bind
// failure used log.Fatal, whose os.Exit skipped the deferred sink flush: the single event that mattered
// ("this gateway could not start") was lost along with anything still buffered.
//
// These tests drive the REAL run() through the REAL sink (socket disabled, fallback file in a temp dir),
// so they cover the event, its attributes, and the flush — not just the call.
// CRITICALITY LEVEL: HIGH - without the marker, the event stream cannot be attributed to a process run.
package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gatewayEnv points the process at a temp event file and a free (or deliberately taken) port.
func gatewayEnv(t *testing.T, bindAddr string) (eventFile string) {
	t.Helper()
	dir := t.TempDir()
	eventFile = filepath.Join(dir, "events.log")
	for key, value := range map[string]string{
		"PATRONUS_BIND_ADDRESS":    bindAddr,
		"PATRONUS_OBS_SOCKET":      "off", // no daemon in a test; fall straight through to the file
		"PATRONUS_OBS_FILE":        eventFile,
		"PATRONUS_SQLITE_PATH":     filepath.Join(dir, "gateway.sqlite3"),
		"PATRONUS_GO_RAG_SNAPSHOT": "off", // no corpus in a unit test; the worker path is the fallback
	} {
		t.Setenv(key, value)
	}
	return eventFile
}

// TestRun_ReportsABindFailureInsteadOfDyingSilently is the restart-too-soon case: the previous gateway
// still holds the port. It must produce an event AND flush it, which the old log.Fatal could not do.
func TestRun_ReportsABindFailureInsteadOfDyingSilently(t *testing.T) {
	// Hold a port so the bind cannot succeed.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()

	eventFile := gatewayEnv(t, occupied.Addr().String())
	if code := run(); code != 1 {
		t.Errorf("run() returned %d for an unbindable address, want 1 so a supervisor notices", code)
	}

	written, err := os.ReadFile(eventFile)
	if err != nil {
		t.Fatalf("the sink wrote no file, so the failure was lost exactly as log.Fatal lost it: %v", err)
	}
	events := string(written)
	// The fallback file is JSON-framed (the daemon's wire format), not the key=value text handler.
	for _, want := range []string{`"event":"gateway.start"`, `"outcome":"error"`, `"level":"ERROR"`} {
		if !strings.Contains(events, want) {
			t.Errorf("the bind failure should be visible as %q in the event stream; got:\n%s", want, events)
		}
	}
}

// TestRun_EmitsTheRestartMarkerAndUptime covers the happy path end to end: bind, announce, take a signal,
// announce the stop with how long the run lasted.
func TestRun_EmitsTheRestartMarkerAndUptime(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	if err := free.Close(); err != nil { // release it for run() to take
		t.Fatal(err)
	}
	eventFile := gatewayEnv(t, addr)

	done := make(chan int, 1)
	go func() { done <- run() }()

	// Wait for the port to answer before signalling, so the stop cannot race the start.
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the gateway never started listening")
		}
		time.Sleep(20 * time.Millisecond)
	}

	process, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Signal(os.Interrupt); err != nil { // run() holds a NotifyContext for this
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("a clean shutdown returned %d, want 0", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run() did not return after a signal")
	}

	written, err := os.ReadFile(eventFile)
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	events := string(written)
	for _, want := range []string{
		`"event":"gateway.start"`, `"event":"gateway.stop"`, `"reason":"signal"`, `"duration_ms"`,
	} {
		if !strings.Contains(events, want) {
			t.Errorf("the lifecycle stream should contain %q; got:\n%s", want, events)
		}
	}
}

// The placeholder banner must tell the operator how to fix it; the local one must name the organisation.
func TestDeploymentBannerSaysWhichDeploymentIsServed(t *testing.T) {
	if got := deploymentBanner(true, "Orbit"); !strings.Contains(got, "Orbit") || strings.Contains(got, "PLACEHOLDER") {
		t.Errorf("local banner = %q", got)
	}
	got := deploymentBanner(false, "Acme")
	for _, want := range []string{"Acme", "NEUTRAL PLACEHOLDER", "-tags deployment_local"} {
		if !strings.Contains(got, want) {
			t.Errorf("placeholder banner %q does not say %q", got, want)
		}
	}
}

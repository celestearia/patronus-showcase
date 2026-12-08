// patronus-obsd — the observability daemon.
//
// BUSINESS PURPOSE: keep telemetry off the gateway. Events arrive from the gateway over a Unix socket,
// land in a ring the console reads instantly, and are appended to a file that safeguards them. Running as
// its own process is the point: the history SURVIVES A GATEWAY RESTART, which is exactly when an operator
// wants it and exactly when it used to be lost.
//
// CRITICALITY: LOW to the gateway (nothing here can break an answer), HIGH to explaining one.
//
// DEPENDENCIES: pkg/obsd (daemon + store + HTTP surface), pkg/obs (Event contract).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"patronus/pkg/obsd"
)

func main() {
	var (
		socket   = flag.String("socket", envOr("PATRONUS_OBS_SOCKET", "data/obsd.sock"), "Unix socket the gateway sends events to")
		addr     = flag.String("addr", envOr("PATRONUS_OBS_ADDR", "127.0.0.1:8010"), "loopback address for the console API")
		file     = flag.String("file", envOr("PATRONUS_OBS_FILE", "data/patronus.events"), "durable event file (safeguard)")
		capacity = flag.Int("ring", 5000, "events held in memory for the console")
		maxBytes = flag.Int64("max-bytes", 10<<20, "cap per file generation")
		// Sampling is opt-OUT rather than opt-in: the numbers the Admin model page shows come from
		// Ollama's own accounting, which measured 27% above real RSS, so the corrective measurement
		// should be on by default or nobody will know to ask for it.
		sampleNames = flag.String("sample-memory", "ollama,llama-server",
			"comma-separated command substrings whose RSS to sample (empty disables sampling)")
		sampleEvery = flag.Duration("sample-interval", obsd.DefaultSampleInterval,
			"how often to measure process memory")
	)
	flag.Parse()

	daemon, err := obsd.New(obsd.Config{
		SocketPath: *socket, FilePath: *file, MaxBytes: *maxBytes, Capacity: *capacity,
	})
	if err != nil {
		log.Fatalf("obsd: %v", err)
	}

	// Rebuild history before accepting anything new. This is where events the GATEWAY wrote during an
	// obsd outage come back into the console — the fallback's whole purpose.
	if loaded := daemon.Replay(*file, *capacity); loaded > 0 {
		log.Printf("obsd: replayed %d events from %s", loaded, *file)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The console API. LOOPBACK BY DEFAULT and that is the whole access control: anyone who can reach it
	// can already read the event file off the same disk, so a passcode would protect nothing while
	// locking the operator out of their own diagnostics.
	server := &http.Server{
		Addr:              *addr,
		Handler:           daemon.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	// A LISTENER THAT DIES TAKES THE DAEMON WITH IT. Both of these are the daemon's entire job: one
	// receives events, the other serves them. Logging a line and carrying on produces the worst possible
	// state — a process that answers /healthz with 200 while silently doing nothing. Measured: a second
	// obsd whose console port was taken kept running and swallowed every event the gateway sent, and the
	// console, talking to the first daemon, stayed empty with no error anywhere.
	fatal := make(chan error, 2)
	go func() {
		log.Printf("obsd: console on http://%s, ingest on %s, safeguard %s", *addr, *socket, *file)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fatal <- fmt.Errorf("console listener stopped: %w", err)
		}
	}()

	go func() {
		// Serve returns nil once ctx is cancelled, so anything non-nil here is a real failure.
		if err := daemon.Serve(ctx); err != nil {
			fatal <- fmt.Errorf("ingest listener stopped: %w", err)
		}
	}()

	// Process-memory sampling. NOT in the fatal set: unlike the two listeners above, a sampler that stops
	// costs a diagnostic, not the daemon's job. Taking obsd down because `ps` failed would trade an
	// observability gap for an outage.
	if names := splitNames(*sampleNames); len(names) > 0 {
		sampler := obsd.NewMemorySampler(daemon, names, *sampleEvery)
		log.Printf("obsd: sampling RSS of %s every %s", strings.Join(names, ", "), *sampleEvery)
		go sampler.Run(ctx)
	}

	exit := 0
	select {
	case <-ctx.Done():
		log.Print("obsd: shutting down")
	case err := <-fatal:
		log.Printf("obsd: %v", err)
		log.Print("obsd: refusing to run half-deaf — is another obsd already running?")
		exit = 1
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
	daemon.Close()
	if exit != 0 {
		os.Exit(exit)
	}
}

// splitNames parses the comma-separated match list, dropping blanks so a trailing comma is harmless.
func splitNames(raw string) []string {
	names := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	return names
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// Command server starts the Patronus Go gateway.
//
// Business purpose: boot the local gateway process that fronts Chat/Admin and
// mediates access to worker, Ollama, SQLite, and future Admin controls.
// Criticality: HIGH - binding, timeout defaults, and graceful shutdown protect the
// local boundary and the SQLite WAL.
// Interconnections: composes pkg/config and pkg/server; later production boot will
// add auth, audit, and dependency health checks.
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"log/slog"

	"patronus/pkg/config"
	"patronus/pkg/deployment"
	"patronus/pkg/obs"
	"patronus/pkg/server"
)

// main defers everything to run() so that os.Exit happens in ONE place, after run's defers have executed.
// The previous shape used log.Fatal on a bind failure, which calls os.Exit directly: the deferred
// obs.StopSink() never ran, so the one event that mattered — "this gateway could not start" — was lost
// along with anything still buffered. A failed bind is exactly what a restart-too-soon produces.
func main() {
	os.Exit(run())
}

func run() int {
	cfg := config.Default()

	// Install the event sink before anything else can log. The gateway does NOT own a log file: events go
	// to the observability daemon over a Unix socket, and only fall back to writing the file directly when
	// the daemon is unreachable. Lazy dial, so a gateway started before obsd is not delayed by it.
	obs.Init(obs.Options{Sink: obs.SinkOptions{
		SocketPath:   cfg.ObsSocket,
		FallbackFile: cfg.ObsFallbackFile,
	}})
	// Flush anything the daemon took but may not have written down. On a clean shutdown these are exactly
	// the events whose durability is unknown, and this is the last chance to save them.
	defer obs.StopSink()
	// net/http writes its own transport errors (malformed requests, TLS handshakes) straight to stderr,
	// bypassing everything above. Route them through the same guarded sink.
	httpErrorLog := slog.NewLogLogger(obs.Logger().Handler(), slog.LevelWarn)

	handler, shutdownStore := server.NewWithShutdown(cfg)
	httpServer := &http.Server{
		Addr:              cfg.BindAddress,
		Handler:           handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.RequestTimeout, // bound slow-body reads; SSE is a response, unaffected
		IdleTimeout:       120 * time.Second,  // reap idle keep-alive connections
		// No WriteTimeout: it would kill in-flight SSE streams.
		ErrorLog: httpErrorLog,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Bind EXPLICITLY rather than letting ListenAndServe do it, so "started" is something we observed
	// rather than something we announced and hoped for. It also makes a bind failure — the port still held
	// by a predecessor that has not finished draining — a reportable event instead of a fatal exit.
	listener, err := net.Listen("tcp", cfg.BindAddress)
	if err != nil {
		obs.Error(ctx, "gateway.start", obs.Enum("outcome", "error"), obs.Err(err))
		log.Printf("gateway: *** ALARM: cannot bind %s: %v ***\n"+
			"  nothing is serving. If a previous gateway is still shutting down, wait for it and retry.",
			cfg.BindAddress, err)
		return 1
	}

	// THE RESTART MARKER. Without this the console showed no boundary between one process's events and the
	// next's — a restart was only inferable from a burst of subsystem.state lines, so "which run was this?"
	// could not be answered from the stream the console actually has.
	started := time.Now()
	obs.Info(ctx, "gateway.start", obs.Enum("outcome", "ok"))
	log.Printf("patronus gateway listening on %s", cfg.BindAddress)
	log.Print(deploymentBanner(deployment.Local, deployment.Default.Organisation.Name))

	go func() {
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			obs.Error(ctx, "gateway.serve", obs.Enum("outcome", "error"), obs.Err(err))
			log.Printf("gateway: serve error: %v", err)
		}
	}()

	<-ctx.Done()
	stop()
	obs.Info(ctx, "gateway.stop", obs.Enum("outcome", "ok"), obs.Enum("reason", "signal"),
		obs.Dur("duration_ms", time.Since(started)))
	log.Print("patronus gateway shutting down")

	// context.Background, not ctx: ctx is already cancelled by the signal that brought us here, so a
	// shutdown context derived from it would expire immediately and drop every in-flight answer.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exit := 0
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		obs.Error(shutdownCtx, "gateway.stop", obs.Enum("outcome", "error"), obs.Enum("reason", "drain_timeout"), obs.Err(err))
		log.Printf("gateway: graceful shutdown error: %v", err)
		exit = 1
	}
	if err := shutdownStore(); err != nil {
		obs.Error(shutdownCtx, "gateway.stop", obs.Enum("outcome", "error"), obs.Enum("reason", "store_close"), obs.Err(err))
		log.Printf("gateway: store close error: %v", err)
		exit = 1
	}
	return exit
}

// deploymentBanner says, at boot, whose deployment this binary serves. A real deployment built WITHOUT its
// overlay (`-tags deployment_local`) would otherwise answer as the neutral placeholder organisation with no
// visible symptom, so the placeholder case says plainly how to fix it.
func deploymentBanner(local bool, organisation string) string {
	if local {
		return "gateway: deployment " + organisation + " (local overlay)"
	}
	return "gateway: deployment " + organisation + " — the NEUTRAL PLACEHOLDER. A real deployment is built with " +
		"-tags deployment_local (the Makefile adds it when pkg/deployment/data/vocabulary.local.json exists)"
}

package obsd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"patronus/pkg/obs"
)

// dialProbeTimeout bounds the "is another daemon alive?" probe. Local, so a live peer answers
// immediately; the timeout only bounds the pathological case of a socket file whose owner is wedged.
const dialProbeTimeout = 250 * time.Millisecond

// BUSINESS PURPOSE: accept events on a Unix socket, project them into the ring the console reads, and
// append them to the file that safeguards them.
//
// ORDER MATTERS, AND IT IS THE ORDER THE LEAD ASKED FOR: ring first, file second. The console is the
// live surface and must never wait on disk; the file is durability, which tolerates being a step behind.
//
// CRITICALITY: MEDIUM. DEPENDENCIES: pkg/obs (Event + frame codec).

// Config configures the daemon.
type Config struct {
	// SocketPath is the Unix socket the gateway connects to. Local-only by construction: a filesystem
	// path has no network surface at all, so there is no bind address to get wrong and no CIDR guard to
	// maintain.
	SocketPath string
	// FilePath is the safeguard, rotated by THIS process and no other.
	FilePath string
	// MaxBytes caps each of the two file generations.
	MaxBytes int64
	// Capacity is the in-memory ring size.
	Capacity int
}

// Daemon receives events and holds them.
type Daemon struct {
	store  *Store
	file   *rotatingFile
	socket string

	mu         sync.Mutex
	listener   net.Listener
	conns      map[net.Conn]struct{}
	fileErrs   int64
	badFrames  int64
	duplicates int64

	// Live subscribers for the terminal stream. Separate lock from mu: a fan-out happens on every event
	// and must not contend with connection bookkeeping.
	subMu sync.RWMutex
	subs  map[*subscriber]struct{}
}

// New prepares a daemon. The socket is not bound until Serve.
func New(cfg Config) (*Daemon, error) {
	d := &Daemon{
		store:  NewStore(cfg.Capacity),
		socket: cfg.SocketPath,
		conns:  make(map[net.Conn]struct{}),
	}
	if cfg.FilePath != "" {
		file, err := newRotatingFile(cfg.FilePath, cfg.MaxBytes)
		if err != nil {
			// Fail-open: a daemon that cannot write its file is still worth running, because the ring and
			// the console still work. Losing durability is not a reason to lose visibility too.
			log.Printf("obsd: file safeguard unavailable (%v); serving from memory only", err)
		} else {
			d.file = file
		}
	}
	return d, nil
}

// Store exposes the ring for the console API.
func (d *Daemon) Store() *Store { return d.store }

// Serve binds the socket and accepts producers until ctx is cancelled.
func (d *Daemon) Serve(ctx context.Context) error {
	// Checked here so the failure names the cause. sockaddr_un.sun_path is 104 bytes on Darwin and the
	// kernel reports only "invalid argument", which says nothing about why.
	if obs.SocketPathTooLong(d.socket) {
		return fmt.Errorf("obsd: socket path is %d bytes, over the %d-byte limit: %s",
			len(d.socket), 100, d.socket)
	}
	if err := os.MkdirAll(filepath.Dir(d.socket), 0o755); err != nil {
		return err
	}
	// A socket file left by a previous run would make Listen fail with "address already in use" even
	// though nothing holds it, so a stale path has to go. But removing it UNCONDITIONALLY steals ingest
	// from a daemon that is still running — measured: the second obsd unlinks the first one's socket,
	// binds its own, and every gateway event lands in a process whose console port failed to bind, while
	// the console talks to the original daemon and shows nothing for the rest of the session.
	//
	// So probe before removing. A successful dial means somebody is listening and this process must not
	// take the path; a refused dial means the file is a leftover and is safe to clear.
	if conn, err := net.DialTimeout("unix", d.socket, dialProbeTimeout); err == nil {
		_ = conn.Close()
		return fmt.Errorf("obsd: another daemon is already listening on %s", d.socket)
	}
	if err := os.Remove(d.socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", d.socket)
	if err != nil {
		return err
	}
	// Owner-only: the socket is the ingest path, and nothing but this user's gateway should reach it.
	if err := os.Chmod(d.socket, 0o600); err != nil {
		_ = listener.Close()
		return err
	}
	d.mu.Lock()
	d.listener = listener
	d.mu.Unlock()

	go func() {
		<-ctx.Done()
		d.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil // shutting down
			}
			return err
		}
		d.track(conn)
		go d.readConn(conn)
	}
}

func (d *Daemon) track(conn net.Conn) {
	d.mu.Lock()
	d.conns[conn] = struct{}{}
	d.mu.Unlock()
}

func (d *Daemon) untrack(conn net.Conn) {
	d.mu.Lock()
	delete(d.conns, conn)
	d.mu.Unlock()
	_ = conn.Close()
}

// readConn consumes frames until the producer goes away.
func (d *Daemon) readConn(conn net.Conn) {
	defer d.untrack(conn)
	reader := bufio.NewReader(conn)
	for {
		event, err := obs.ReadFrame(reader)
		if err != nil {
			if err != io.EOF && !errors.Is(err, net.ErrClosed) {
				// A desynchronised stream is not recoverable by guessing, so the connection is dropped
				// and the producer reconnects with a fresh frame boundary.
				d.mu.Lock()
				d.badFrames++
				d.mu.Unlock()
			}
			return
		}
		d.Ingest(event)
	}
}

// Ingest projects one event to the console's ring, then to the file. Exported so the file-replay path
// and tests use exactly the same route as the socket.
func (d *Daemon) Ingest(event obs.Event) {
	d.store.Add(event)
	// Live first: a terminal watching the stream should see an event at the same moment the ring does,
	// not after a disk write.
	d.fanout(event)
	if d.file == nil {
		return
	}
	if err := obs.WriteFrame(d.file, event); err != nil {
		d.mu.Lock()
		d.fileErrs++
		d.mu.Unlock()
	}
}

// Close releases the listener, the connections and the file.
func (d *Daemon) Close() {
	d.mu.Lock()
	listener, conns := d.listener, d.conns
	d.listener, d.conns = nil, make(map[net.Conn]struct{})
	d.mu.Unlock()

	if listener != nil {
		_ = listener.Close()
	}
	for conn := range conns {
		_ = conn.Close()
	}
	if d.file != nil {
		_ = d.file.Close()
	}
	// NO unconditional unlink here. The path is only ours if we actually BOUND it, and Close runs on
	// daemons that never did — including one that just refused to steal a live socket. Removing it then
	// sabotages the running daemon exactly as the theft did: measured, the gateway's next connect found
	// no socket at all. net.Listen's UnixListener unlinks the path it created when it is closed, which is
	// ownership-correct by construction, so the listener above is the whole cleanup.
}

// Health reports the daemon's own state for the console.
type Health struct {
	Held      int   `json:"held"`
	Received  int64 `json:"received"`
	FileErrs  int64 `json:"file_errors"`
	BadFrames int64 `json:"bad_frames"`
	// Duplicates counts events the replay recognised as already-seen — the cost of the gateway's at-risk
	// flush preferring a duplicate over a hole. A non-zero value means the handoff did its job.
	Duplicates int64  `json:"duplicates"`
	ReplayedOK int64  `json:"replayed"`
	FilePath   string `json:"file_path"`
	FileState  string `json:"file_state"` // "active" | "unavailable"
}

// Health snapshots daemon state.
func (d *Daemon) Health() Health {
	held, received := d.store.Stats()
	d.mu.Lock()
	fileErrs, badFrames, duplicates := d.fileErrs, d.badFrames, d.duplicates
	d.mu.Unlock()

	state, path := "unavailable", ""
	if d.file != nil {
		state, path = "active", d.file.path
	}
	return Health{
		Held: held, Received: received,
		FileErrs: fileErrs, BadFrames: badFrames, Duplicates: duplicates,
		FilePath: path, FileState: state,
	}
}

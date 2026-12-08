package obs

import (
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// BUSINESS PURPOSE: get an Event from the gateway to the observability daemon without ever making the
// answer path wait. The daemon owns the console, the history and the file; this side's only job is to
// hand the event over and get back to serving the request.
//
// CRITICALITY: MEDIUM. It must never block, never panic, and never lose an event silently.
//
// THE FALLBACK, AND THE TWO INVARIANTS IT RESTS ON. When the daemon is unreachable the gateway appends to
// the file itself, so nothing is lost across an obsd restart. That means two processes can hold the same
// file open, which is safe here for two specific reasons, both of which are enforced rather than assumed:
//
//  1. ONE write() PER EVENT. POSIX gives O_APPEND an atomic seek-to-end-then-write, so whole frames from
//     different processes cannot overwrite each other. A frame split across two write() calls would lose
//     that guarantee, so WriteFrame builds the whole frame and writes it once.
//  2. ONLY obsd ROTATES. Two rotating writers would race on the rename and could discard each other's
//     generation. The fallback appends and never rotates; obsd brings the file back under its cap when it
//     returns. A file that is briefly oversized is a far smaller problem than a lost generation.
//
// DEPENDENCIES: stdlib only.

// SinkOptions configure where events go.
type SinkOptions struct {
	// SocketPath is the daemon's Unix socket. Empty disables the daemon path entirely (file only).
	SocketPath string
	// FallbackFile receives events whenever the daemon cannot be reached. Empty disables the fallback,
	// which means events are dropped while obsd is down — counted, never silent.
	FallbackFile string
	// DialTimeout bounds a reconnect attempt. Short on purpose: this runs on the answer path.
	DialTimeout time.Duration
}

const defaultDialTimeout = 150 * time.Millisecond

// maxSocketPath is the portable floor for sockaddr_un.sun_path: 104 bytes on Darwin, 108 on Linux.
// Exceeding it fails with a bare "bind: invalid argument" that names nothing — so it is checked here,
// where the path can be reported, rather than left to surface as a mystery at the syscall.
const maxSocketPath = 100

// SocketPathTooLong reports whether a path cannot be used as a Unix socket address.
func SocketPathTooLong(path string) bool { return len(path) > maxSocketPath }

// sink holds the daemon connection and the fallback handle.
type sink struct {
	mu       sync.Mutex
	opts     SinkOptions
	conn     net.Conn
	fallback *os.File
	// nextDial throttles reconnection. Without it every event during an obsd outage would attempt a
	// connect, and a connect on the answer path is exactly what this design exists to avoid.
	nextDial time.Time
	dropped  int64
	viaFile  int64
	rescued  int64

	// atRisk holds the most recent events handed to the daemon but NOT KNOWN DURABLE.
	//
	// A successful socket write means the bytes left this process, not that obsd wrote them down. If obsd
	// dies between accepting a frame and appending it, that event exists nowhere — and the plain fallback
	// cannot save it, because the failure only becomes visible on the NEXT event. This ring is the
	// handoff: the moment the link breaks, everything still in it is flushed to the file.
	//
	// Bounded small on purpose. obsd appends each event as it arrives, so the genuinely at-risk window is
	// the frame in flight; 64 is generous cover for that window while bounding how much can be written
	// twice. Duplicates are the accepted cost of not losing events — see dedupe on the replay side.
	atRisk    []Event
	atRiskPos int
}

const atRiskWindow = 64

const redialInterval = 2 * time.Second

var activeSink = &sink{}

// StartSink installs the process sink. It does NOT dial — the first event does, so a gateway whose daemon
// is not up yet still starts instantly.
func StartSink(opts SinkOptions) {
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = defaultDialTimeout
	}
	activeSink.mu.Lock()
	defer activeSink.mu.Unlock()
	activeSink.closeLocked()
	activeSink.opts = opts
	// Reset the connection state, not just the handles. The redial throttle is a backoff against a
	// KNOWN-BAD daemon; carrying it into a fresh configuration means the new socket is ignored until the
	// old backoff expires, and every event in that window goes to the fallback for no reason. The
	// at-risk ring belongs to the previous link too — flushing it here would write events to a file the
	// new configuration may not even use.
	activeSink.nextDial = time.Time{}
	activeSink.atRisk, activeSink.atRiskPos = nil, 0
}

// StopSink flushes anything unconfirmed to the file, then releases the connection and file handle.
//
// The flush is the point: on a clean gateway shutdown the events most recently handed to the daemon are
// exactly the ones whose durability is unknown, and this is the last chance to write them down.
func StopSink() {
	activeSink.mu.Lock()
	defer activeSink.mu.Unlock()
	activeSink.flushAtRiskLocked()
	activeSink.closeLocked()
}

func (s *sink) closeLocked() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
	if s.fallback != nil {
		_ = s.fallback.Close()
		s.fallback = nil
	}
}

// send delivers one event: daemon first, file second, counted third.
func (s *sink) send(event Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.writeDaemonLocked(event) {
		s.rememberLocked(event)
		return
	}
	// The link just failed (or was already down). Anything the daemon took but may not have written down
	// goes to the file NOW, ahead of this event, so the file keeps them in the order they happened.
	s.flushAtRiskLocked()
	if s.writeFallbackLocked(event) {
		s.viaFile++
		return
	}
	s.dropped++
}

// rememberLocked records an event as handed-over-but-unconfirmed.
func (s *sink) rememberLocked(event Event) {
	if s.atRisk == nil {
		s.atRisk = make([]Event, atRiskWindow)
	}
	s.atRisk[s.atRiskPos] = event
	s.atRiskPos = (s.atRiskPos + 1) % atRiskWindow
}

// flushAtRiskLocked writes every unconfirmed event to the file, oldest first, and empties the ring.
//
// Called when the daemon link breaks and on shutdown. Writing them in arrival order matters: the file is
// what the daemon replays into the console, and an out-of-order tail would render as an out-of-order
// history.
func (s *sink) flushAtRiskLocked() {
	if s.atRisk == nil || s.opts.FallbackFile == "" {
		return
	}
	for i := 0; i < atRiskWindow; i++ {
		event := s.atRisk[(s.atRiskPos+i)%atRiskWindow]
		if event.Event == "" {
			continue // an unused slot
		}
		if s.writeFallbackLocked(event) {
			s.rescued++
		}
	}
	s.atRisk, s.atRiskPos = nil, 0
}

// writeDaemonLocked attempts the socket, redialing at most once per redialInterval.
func (s *sink) writeDaemonLocked(event Event) bool {
	if s.opts.SocketPath == "" || SocketPathTooLong(s.opts.SocketPath) {
		return false
	}
	if s.conn == nil {
		if time.Now().Before(s.nextDial) {
			return false
		}
		s.nextDial = time.Now().Add(redialInterval)
		conn, err := net.DialTimeout("unix", s.opts.SocketPath, s.opts.DialTimeout)
		if err != nil {
			return false
		}
		s.conn = conn
	}
	// A write deadline keeps a wedged daemon from holding the answer path. A daemon that cannot accept a
	// few hundred bytes in this long is not one to wait for.
	_ = s.conn.SetWriteDeadline(time.Now().Add(s.opts.DialTimeout))
	if err := WriteFrame(s.conn, event); err != nil {
		_ = s.conn.Close()
		s.conn = nil
		return false
	}
	return true
}

// writeFallbackLocked appends to the file. It NEVER rotates — see the package comment.
func (s *sink) writeFallbackLocked(event Event) bool {
	if s.opts.FallbackFile == "" {
		return false
	}
	if s.fallback == nil {
		if err := os.MkdirAll(filepath.Dir(s.opts.FallbackFile), 0o755); err != nil {
			return false
		}
		file, err := os.OpenFile(s.opts.FallbackFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return false
		}
		s.fallback = file
	}
	if err := WriteFrame(s.fallback, event); err != nil {
		_ = s.fallback.Close()
		s.fallback = nil
		return false
	}
	return true
}

// SinkStats reports delivery health, so a gap in the console is explainable rather than mysterious.
type SinkStats struct {
	// ViaFile counts events the daemon did not take, which the fallback saved.
	ViaFile int64
	// Dropped counts events neither path accepted.
	Dropped int64
	// Rescued counts events the daemon had taken but not confirmed, which the at-risk flush wrote to the
	// file when the link broke. These are the ones that would otherwise have vanished silently.
	Rescued int64
	// Connected reports whether the daemon link is currently up.
	Connected bool
}

// Stats returns a snapshot.
func Stats() SinkStats {
	activeSink.mu.Lock()
	defer activeSink.mu.Unlock()
	return SinkStats{
		ViaFile:   activeSink.viaFile,
		Dropped:   activeSink.dropped,
		Rescued:   activeSink.rescued,
		Connected: activeSink.conn != nil,
	}
}

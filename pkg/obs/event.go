package obs

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// BUSINESS PURPOSE: the typed message that crosses the boundary between the gateway and the
// observability daemon.
//
// WHY A MESSAGE AND NOT A LOG LINE. The first design serialised structure into logfmt, wrote a file, and
// had the console parse it back. Everything downstream then paid for that round trip: a backward chunked
// reader, a quoting-aware parser, and a line-splicing hazard at every 64 KiB boundary — all of it
// machinery for recovering structure that was thrown away on purpose one layer earlier. An Event is
// produced once, travels as itself, and is rendered by the console without ever being re-parsed.
//
// The file still exists, but its role is inverted: it is a SAFEGUARD written from events, not the medium
// events travel through.
//
// CRITICALITY: MEDIUM. The contract between two processes; a change here is a change to both.
//
// DEPENDENCIES: stdlib only.

// Event is one observation. Attrs has already passed the allowlist guard on the producing side, so a
// consumer may render it verbatim — the boundary is not a second place to sanitise, it is downstream of
// the only place that does.
type Event struct {
	Time  time.Time         `json:"time"`
	Level string            `json:"level"`
	Event string            `json:"event"`
	Attrs map[string]string `json:"attrs,omitempty"`
}

// maxFrameBytes bounds one message. An Event is counts, flags and short tokens by construction, so real
// ones are a few hundred bytes; this is a guard against a corrupt length prefix causing a huge allocation
// on the daemon side, not a real limit on content.
const maxFrameBytes = 1 << 16

// WriteFrame writes one length-prefixed JSON event.
//
// Length-prefixed rather than newline-delimited: a frame boundary that does not depend on scanning the
// payload cannot be confused by anything inside it, and the reader never has to buffer an unbounded line
// looking for a terminator.
func WriteFrame(w io.Writer, event Event) error {
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if len(body) > maxFrameBytes {
		return fmt.Errorf("obs: event too large (%d bytes)", len(body))
	}
	frame := make([]byte, 4+len(body))
	frame[0] = byte(len(body) >> 24)
	frame[1] = byte(len(body) >> 16)
	frame[2] = byte(len(body) >> 8)
	frame[3] = byte(len(body))
	copy(frame[4:], body)
	// ONE Write for the whole frame. A split write would let a concurrent producer interleave bytes mid
	// frame; keeping it single also preserves the atomicity O_APPEND gives the file fallback.
	_, err = w.Write(frame)
	return err
}

// ReadFrame reads one length-prefixed JSON event.
func ReadFrame(r io.Reader) (Event, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Event{}, err
	}
	size := int(header[0])<<24 | int(header[1])<<16 | int(header[2])<<8 | int(header[3])
	if size <= 0 || size > maxFrameBytes {
		// A bad length means the stream is desynchronised. Reporting it beats reading an arbitrary number
		// of bytes and pretending to recover.
		return Event{}, fmt.Errorf("obs: bad frame length %d", size)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return Event{}, err
	}
	var event Event
	if err := json.Unmarshal(body, &event); err != nil {
		return Event{}, err
	}
	return event, nil
}

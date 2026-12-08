package obsd

import (
	"bufio"
	"errors"
	"io"
	"os"
	"time"

	"patronus/pkg/obs"
)

// BUSINESS PURPOSE: rebuild the console's history at startup from the file.
//
// This is what closes the loop on the fallback. While the daemon was down the gateway appended frames to
// the same file; on the way back up those frames are read into the ring, so events written during the
// outage appear in the console rather than existing only on disk. The file is the safeguard, and this is
// the daemon collecting what the safeguard saved.
//
// CRITICALITY: LOW. A replay that fails costs history, never correctness — the daemon serves what it
// managed to load and keeps going.
//
// DEPENDENCIES: pkg/obs for the frame codec.

// Replay loads up to `limit` of the most recent events from the file (and its rotated generation) into
// the store. Returns how many were loaded.
//
// Reads OLDEST generation first so the ring ends up holding the newest events, exactly as if they had
// arrived live.
func (d *Daemon) Replay(path string, limit int) int {
	if path == "" || limit <= 0 {
		return 0
	}
	loaded := 0
	seen := make(map[string]bool, limit)
	for _, candidate := range []string{path + ".1", path} {
		events, err := readFrames(candidate, limit)
		if err != nil {
			continue // a missing or unreadable generation costs history, not correctness
		}
		// Keep only the tail: the ring is bounded, and older events would just be overwritten.
		if len(events) > limit {
			events = events[len(events)-limit:]
		}
		for _, event := range events {
			// DEDUPE. The gateway's at-risk flush deliberately rewrites events the daemon had already
			// taken but not confirmed, because a duplicate is a far better outcome than a hole. That
			// trade only holds if the duplicate is removed on the way back in — otherwise every obsd
			// restart shows the same events twice and the console stops being trustworthy.
			if seen[fingerprint(event)] {
				d.duplicates++
				continue
			}
			seen[fingerprint(event)] = true
			// Straight into the ring. NOT through Ingest — that would append them to the file again and
			// duplicate on every restart, growing the file without bound.
			d.store.Add(event)
			loaded++
		}
	}
	return loaded
}

// readFrames decodes every frame in a file, stopping at the first malformed one.
//
// A truncated tail is EXPECTED, not exceptional: the gateway may have been killed mid-frame while
// writing a fallback event. Everything before the damage is still good, so a partial read returns what
// it got rather than discarding the file.
func readFrames(path string, cap int) ([]obs.Event, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	reader := bufio.NewReader(file)
	out := make([]obs.Event, 0, min(cap, 1024))
	for {
		event, err := obs.ReadFrame(reader)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return out, nil // clean end, or a truncated final frame
			}
			// A corrupt length means the rest cannot be trusted; keep what came before it.
			return out, nil
		}
		out = append(out, event)
		// Bound memory: only the tail can survive the ring anyway.
		if len(out) > cap*2 {
			out = out[len(out)-cap:]
		}
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// fingerprint identifies one occurrence of an event.
//
// Timestamp plus event name plus request id: two genuinely distinct events share all three only if they
// were emitted in the same nanosecond, under the same request, with the same name — which is the same
// event. Attributes are deliberately excluded: they are large, and they cannot make two records of the
// same occurrence differ.
func fingerprint(e obs.Event) string {
	return e.Time.UTC().Format(time.RFC3339Nano) + "|" + e.Event + "|" + e.Attrs["request_id"]
}

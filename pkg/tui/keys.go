// Incremental key decoding, so one stdin reader can serve both the shell and the panes.
//
// BUSINESS PURPOSE: the shell pane is a byte PASSTHROUGH — every keystroke belongs to the remote PTY — while
// the panes want decoded keys. The obvious implementation swaps readers when the mode changes, and that
// loses whatever the old reader had already buffered: a multi-byte escape sequence read as one chunk, with
// its tail dropped at the switch, arrives at the shell as a stray ESC. A terminal session where the first
// keystroke can corrupt is not one you would trust.
//
// So there is ONE reader of raw bytes and this decoder in front of it. It consumes what it can, keeps a
// partial escape sequence for the next chunk, and hands back anything undecoded when the mode flips — which
// makes the switch lossless and, because it is pure, testable without a terminal.
//
// CRITICALITY: MED — a dropped byte is a corrupted shell session or a key that does nothing.
// DEPENDENCIES: pkg/obsctl for the Key type the panes already speak.
package tui

import "patronus/pkg/obsctl"

// Decoder turns a byte stream into keys, remembering an incomplete escape sequence between feeds.
type Decoder struct {
	buf []byte
}

// Feed consumes a chunk and returns every COMPLETE key in it.
//
// A trailing partial escape sequence is kept rather than guessed at: "\x1b[" could still become an arrow,
// and emitting ESC now would send a spurious key AND lose the tail.
func (d *Decoder) Feed(chunk []byte) []obsctl.Key {
	d.buf = append(d.buf, chunk...)
	var keys []obsctl.Key
	for len(d.buf) > 0 {
		key, consumed, complete := decodeOne(d.buf)
		if !complete {
			break // wait for more bytes
		}
		d.buf = d.buf[consumed:]
		if key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// Pending returns and clears any bytes the decoder is still holding.
//
// Called when the mode flips to the shell: those bytes were typed for the terminal and must follow the
// operator into it, not be discarded because they happened to arrive mid-sequence.
func (d *Decoder) Pending() []byte {
	if len(d.buf) == 0 {
		return nil
	}
	out := make([]byte, len(d.buf))
	copy(out, d.buf)
	d.buf = d.buf[:0]
	return out
}

// decodeOne reads one key from the front of buf. complete is false when more bytes are needed; key may be
// empty for a sequence that is recognised but not bound, which is consumed rather than passed through.
func decodeOne(buf []byte) (key obsctl.Key, consumed int, complete bool) {
	switch buf[0] {
	case 3:
		return "ctrl-c", 1, true
	case 9:
		return "tab", 1, true
	case 13, 10:
		return "enter", 1, true
	case 27: // ESC
		if len(buf) < 2 {
			return "", 0, false // might still become a CSI sequence
		}
		if buf[1] != '[' {
			// A bare ESC followed by something else: consume the ESC alone rather than swallowing the
			// next key, which an operator did mean to press.
			return "", 1, true
		}
		return decodeCSISeq(buf)
	}
	return obsctl.Key(string(rune(buf[0]))), 1, true
}

// decodeCSISeq decodes ESC [ … . buf is known to start with ESC [.
func decodeCSISeq(buf []byte) (obsctl.Key, int, bool) {
	if len(buf) < 3 {
		return "", 0, false
	}
	switch buf[2] {
	case 'A':
		return "up", 3, true
	case 'B':
		return "down", 3, true
	case 'Z':
		return "tab", 3, true // shift-tab; one cycle direction is enough for six panes
	case '5', '6':
		// PgUp/PgDn are ESC [ 5 ~ and ESC [ 6 ~ — the tilde must be consumed or it arrives as a key.
		if len(buf) < 4 {
			return "", 0, false
		}
		if buf[2] == '5' {
			return "pgup", 4, true
		}
		return "pgdn", 4, true
	}
	// An unbound CSI sequence (right arrow, F-keys, mouse): consume the three bytes we know about so its
	// final byte never leaks through as a keypress — "\x1b[C" must not become "C".
	return "", 3, true
}

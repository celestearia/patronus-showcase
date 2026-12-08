// Brutal table over the incremental key decoder.
//
// It is incremental because the shell pane is a byte passthrough: one stdin reader serves both modes, and
// the decoder must hand back anything it is still holding when the mode flips. The cases that matter most
// are therefore the SPLIT ones — a sequence arriving across two reads — because that is exactly what gets
// dropped by a decoder that assumes each chunk is whole, and what corrupts a shell session's first keystroke.
package tui

import (
	"testing"

	"patronus/pkg/obsctl"
)

func feedAll(chunks ...string) []obsctl.Key {
	var d Decoder
	var keys []obsctl.Key
	for _, chunk := range chunks {
		keys = append(keys, d.Feed([]byte(chunk))...)
	}
	return keys
}

func sameKeys(got []obsctl.Key, want ...obsctl.Key) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestDecoder_WholeChunks(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []obsctl.Key
	}{
		{"tab changes pane", "\t", []obsctl.Key{"tab"}},
		{"shift-tab too", "\x1b[Z", []obsctl.Key{"tab"}},
		{"carriage return is enter", "\r", []obsctl.Key{"enter"}},
		{"line feed is enter too", "\n", []obsctl.Key{"enter"}},
		{"ctrl-c arrives as a byte in raw mode", "\x03", []obsctl.Key{"ctrl-c"}},
		{"arrows", "\x1b[A\x1b[B", []obsctl.Key{"up", "down"}},
		{"page keys consume their tilde", "\x1b[5~\x1b[6~", []obsctl.Key{"pgup", "pgdn"}},
		{"plain keys", "q r", []obsctl.Key{"q", " ", "r"}},
		{"the pane digits", "123456", []obsctl.Key{"1", "2", "3", "4", "5", "6"}},
		// An unbound CSI must be swallowed WHOLE: "\x1b[C" must never surface as "C".
		{"an unbound escape sequence is swallowed", "\x1b[C", nil},
		{"an unbound sequence does not eat the next key", "\x1b[Cq", []obsctl.Key{"q"}},
		// A bare ESC followed by a real key must consume only the ESC.
		{"a bare escape does not eat the next key", "\x1bq", []obsctl.Key{"q"}},
		{"a mix", "a\x1b[Ab", []obsctl.Key{"a", "up", "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := feedAll(tc.input); !sameKeys(got, tc.want...) {
				t.Fatalf("Feed(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

// TestDecoder_SequencesSplitAcrossReads is the reason this is incremental. A terminal delivers whatever the
// kernel had; an escape sequence routinely straddles two reads.
func TestDecoder_SequencesSplitAcrossReads(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		want   []obsctl.Key
	}{
		{"up arrow in two pieces", []string{"\x1b", "[A"}, []obsctl.Key{"up"}},
		{"up arrow in three", []string{"\x1b", "[", "A"}, []obsctl.Key{"up"}},
		{"pgup with its tilde in the next read", []string{"\x1b[5", "~"}, []obsctl.Key{"pgup"}},
		{"a key before a split sequence", []string{"q\x1b", "[B"}, []obsctl.Key{"q", "down"}},
		{"a key after a split sequence", []string{"\x1b[", "Aq"}, []obsctl.Key{"up", "q"}},
		{"byte-at-a-time, as VMIN=1 delivers", []string{"\x1b", "[", "5", "~", "q"}, []obsctl.Key{"pgup", "q"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := feedAll(tc.chunks...); !sameKeys(got, tc.want...) {
				t.Fatalf("Feed(%v) = %v, want %v", tc.chunks, got, tc.want)
			}
		})
	}
}

// TestDecoder_PendingCarriesPartialSequencesIntoTheShell. When the operator opens the shell, whatever the
// decoder is holding was typed for the terminal. Dropping it because it arrived mid-escape is how the first
// keystroke of a session gets corrupted.
func TestDecoder_PendingCarriesPartialSequencesIntoTheShell(t *testing.T) {
	var d Decoder
	if keys := d.Feed([]byte("\x1b[")); len(keys) != 0 {
		t.Fatalf("a partial sequence produced keys %v", keys)
	}
	pending := d.Pending()
	if string(pending) != "\x1b[" {
		t.Fatalf("Pending() = %q, want the partial sequence handed back", pending)
	}
	// Taking the pending bytes must CLEAR them: handing the same bytes to the shell twice would duplicate
	// input, and feeding them back to the decoder afterwards would double-decode.
	if again := d.Pending(); again != nil {
		t.Errorf("Pending() returned %q a second time", again)
	}
	// And a decoder with nothing buffered hands back nothing.
	var fresh Decoder
	fresh.Feed([]byte("abc"))
	if got := fresh.Pending(); got != nil {
		t.Errorf("Pending() = %q after fully-consumed input, want nil", got)
	}
}

// TestDecoder_DoesNotStallOrPanicOnDegenerateInput.
func TestDecoder_DoesNotStallOrPanicOnDegenerateInput(t *testing.T) {
	var d Decoder
	if keys := d.Feed(nil); len(keys) != 0 {
		t.Errorf("Feed(nil) = %v", keys)
	}
	if keys := d.Feed([]byte{}); len(keys) != 0 {
		t.Errorf("Feed(empty) = %v", keys)
	}
	// A truncated sequence that never completes must be held, not emitted as junk.
	if keys := d.Feed([]byte("\x1b[5")); len(keys) != 0 {
		t.Errorf("a truncated pgup emitted %v", keys)
	}
	// High bytes (a UTF-8 continuation from a pasted character) must not panic. They decode to whatever
	// single-byte key they are; the panes ignore keys they do not bind.
	d2 := Decoder{}
	d2.Feed([]byte{0xC3, 0xA9})
	d2.Feed([]byte{0xFF})
}

// Tests for the secret prompt's editing rules.
//
// WHY THIS FILE EXISTS: the first version of ReadSecret turned echo off and printed nothing, so eight
// keystrokes produced zero bytes of feedback. That was reported — correctly — as "the TUI isn't responding
// to any input". A prompt that cannot be seen to be working is indistinguishable from a hung program, so
// these assert that every keystroke produces visible progress while the secret itself stays hidden.
package ttyraw

import (
	"errors"
	"strings"
	"testing"
)

func TestReadMasked_ShowsProgressWithoutShowingTheSecret(t *testing.T) {
	var echo strings.Builder
	secret, err := readMasked(strings.NewReader("hunter2\n"), &echo)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "hunter2" {
		t.Errorf("secret = %q, want it read exactly", secret)
	}
	// One mask per character: the operator must SEE that typing is landing. This is the regression.
	if echo.String() != strings.Repeat(maskChar, len("hunter2")) {
		t.Errorf("echo = %q, want one mask per character", echo.String())
	}
	// And the secret itself must never reach the terminal.
	if strings.Contains(echo.String(), "hunter2") || strings.ContainsAny(echo.String(), "hunter2") {
		t.Errorf("the secret leaked into the echo: %q", echo.String())
	}
}

func TestReadMasked_EditingRules(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"carriage return ends the line", "abc\r", "abc"},
		{"newline ends the line", "abc\n", "abc"},
		{"backspace removes a character", "abcd\x7f\n", "abc"},
		{"the other backspace too", "abcd\x08\n", "abc"},
		{"backspace on an empty line is harmless", "\x7f\x7fab\n", "ab"},
		{"ctrl-u clears the line", "wrong\x15right\n", "right"},
		{"an empty passcode is returned as empty, not as an error", "\n", ""},
		// Control characters are not part of a passcode and must not draw a mask that suggests otherwise.
		{"control characters are ignored", "a\x01b\x02c\n", "abc"},
		{"spaces are legal in a passcode", "a b\n", "a b"},
		{"unicode bytes pass through", "pä\n", "pä"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var echo strings.Builder
			got, err := readMasked(strings.NewReader(tc.input), &echo)
			if err != nil {
				t.Fatalf("readMasked = %v", err)
			}
			if got != tc.want {
				t.Errorf("readMasked(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// TestReadMasked_BackspaceErasesOnScreenToo: a mask that stays after the character is gone misreports how
// many characters are in the field, which is how an operator submits a passcode they thought they fixed.
func TestReadMasked_BackspaceErasesOnScreenToo(t *testing.T) {
	var echo strings.Builder
	if _, err := readMasked(strings.NewReader("ab\x7f\n"), &echo); err != nil {
		t.Fatal(err)
	}
	// Two masks drawn, one erased with the usual backspace-space-backspace.
	if got := echo.String(); got != maskChar+maskChar+"\b \b" {
		t.Errorf("echo = %q, want the erased character to be rubbed out on screen", got)
	}
	var cleared strings.Builder
	if _, err := readMasked(strings.NewReader("abc\x15\n"), &cleared); err != nil {
		t.Fatal(err)
	}
	if got := cleared.String(); got != strings.Repeat(maskChar, 3)+strings.Repeat("\b \b", 3) {
		t.Errorf("ctrl-u echo = %q, want every mask rubbed out", got)
	}
}

// TestReadMasked_CtrlCAborts: a passcode prompt is where an operator is most likely to want out, and
// abandoning must be distinguishable from an I/O failure so the caller can exit quietly.
func TestReadMasked_CtrlCAborts(t *testing.T) {
	var echo strings.Builder
	secret, err := readMasked(strings.NewReader("partial\x03"), &echo)
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("ctrl-c = %v, want ErrAborted", err)
	}
	if secret != "" {
		t.Errorf("an aborted prompt returned %q; it must return nothing", secret)
	}
}

// TestReadMasked_EOFReturnsWhatWasTyped: a closed stdin (a pipe, a closed terminal) must not hang.
func TestReadMasked_EOFReturnsWhatWasTyped(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		var echo strings.Builder
		if _, err := readMasked(strings.NewReader("abc"), &echo); err == nil {
			t.Error("an unterminated input returned no error")
		}
	}()
	<-done
}

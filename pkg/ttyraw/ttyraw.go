// Raw terminal mode, shared by every interactive command.
//
// BUSINESS PURPOSE: two commands now need a terminal in raw mode — the event console and the operator TUI —
// and the alternative was a second copy of the termios dance, with its own build tags and its own chance of
// restoring the terminal incorrectly. A command that fails to restore leaves the operator's shell with no
// echo and no Ctrl-C, which is a bad way to find out the copies had drifted. One copy, one restore path.
//
// CRITICALITY: MED — getting it wrong wrecks the operator's terminal, not the gateway.
// DEPENDENCIES: golang.org/x/sys/unix. The ioctl request numbers differ between the BSDs and Linux; that is
// the whole of the portability gap and it lives in the two build-tagged files beside this one.
package ttyraw

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// IsTerminal reports whether stdin is a terminal. A command that is piped must not try to enter raw mode.
func IsTerminal() bool {
	_, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), ioctlGetTermios)
	return err == nil
}

// Enter puts stdin in raw mode — no line buffering, no echo, keys delivered immediately — and returns the
// function that restores it.
//
// THE RESTORE FUNC IS THE IMPORTANT HALF. Every caller must defer it, including on the panic and signal
// paths: a terminal left in raw mode has no echo and no Ctrl-C, so the operator's next command is typed
// blind into a shell that will not interrupt.
func Enter() (restore func(), err error) {
	fd := int(os.Stdin.Fd())
	original, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return nil, err
	}
	raw := *original
	raw.Iflag &^= unix.IXON | unix.ICRNL | unix.BRKINT | unix.INPCK | unix.ISTRIP
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, &raw); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, ioctlSetTermios, original) }, nil
}

// ReadSecret reads one line from stdin with echo OFF, for a passcode.
//
// IT MASKS RATHER THAN SHOWING NOTHING, and that is not cosmetic. The first version turned echo off and
// printed nothing at all, so typing produced no feedback whatsoever — measured through a pty: eight
// keystrokes, zero bytes back. An operator reasonably reads that as a frozen program, and reported it as
// exactly that. `sudo` gets away with a silent prompt because everyone has met it; a new prompt that arrives
// after a `go run` compile pause does not. So each keystroke draws a mask character, backspace erases one,
// and the prompt says outright that the input is hidden.
//
// IT MUST CLEAR ICANON, NOT JUST ECHO. Clearing echo alone leaves the terminal in canonical mode, where the
// kernel buffers input until newline — so read() returns nothing until Enter and every mask appears at once,
// AFTER the operator has already decided the program is hung. That was the first attempt at this fix and it
// changed nothing an operator could see; it took re-running the pty reproduction to notice. ISIG stays ON so
// Ctrl-C remains a real signal, and VMIN=1/VTIME=0 make each keystroke a read.
//
// The secret is returned, never logged, and the caller is expected to use it and drop it.
func ReadSecret(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	original, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return "", err
	}
	quiet := *original
	quiet.Lflag &^= unix.ECHO | unix.ICANON
	quiet.Cc[unix.VMIN] = 1
	quiet.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, &quiet); err != nil {
		return "", err
	}
	defer func() { _ = unix.IoctlSetTermios(fd, ioctlSetTermios, original) }()

	if _, err := os.Stdout.WriteString(prompt); err != nil {
		return "", err
	}
	secret, err := readMasked(os.Stdin, os.Stdout)
	// The newline the operator typed was not echoed, so emit one or the next output lands on the prompt.
	_, _ = os.Stdout.WriteString("\n")
	return secret, err
}

// maskChar is what one hidden keystroke looks like.
const maskChar = "*"

// readMasked reads until newline, drawing a mask per character so the prompt is visibly alive.
//
// Split from ReadSecret and taking plain io so the editing rules — backspace, Ctrl-C, Ctrl-U — are testable
// without a terminal. It reads a byte at a time rather than through bufio, which would swallow input the
// caller may still want from the same stream afterwards (the TUI reads keys from stdin straight after this).
func readMasked(input io.Reader, echo io.Writer) (string, error) {
	var out []byte
	buf := make([]byte, 1)
	for {
		n, err := input.Read(buf)
		if n > 0 {
			switch buf[0] {
			case '\n', '\r':
				return string(out), nil
			case 3: // Ctrl-C: the operator abandoned the prompt
				return "", ErrAborted
			case 21: // Ctrl-U: clear the line, as a shell would
				for range out {
					_, _ = io.WriteString(echo, "\b \b")
				}
				out = out[:0]
			case 127, 8: // backspace
				if len(out) > 0 {
					out = out[:len(out)-1]
					_, _ = io.WriteString(echo, "\b \b")
				}
			default:
				// Control characters are not part of a passcode and must not draw a mask that suggests
				// they were accepted.
				if buf[0] < 32 {
					continue
				}
				out = append(out, buf[0])
				_, _ = io.WriteString(echo, maskChar)
			}
		}
		if err != nil {
			return string(out), err
		}
	}
}

// Size returns the terminal's width and height, falling back to 80x24 when it cannot be read — a usable
// frame on a pipe beats refusing to draw.
func Size() (width, height int) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 {
		return 80, 24
	}
	return int(ws.Col), int(ws.Row)
}

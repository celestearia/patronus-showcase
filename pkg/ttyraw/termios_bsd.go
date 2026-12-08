//go:build darwin || dragonfly || freebsd || netbsd || openbsd

// BUSINESS PURPOSE: the termios ioctl request numbers differ between the BSDs and Linux, and nothing in
// x/sys offers a portable name for them. Everything else obsctl touches (the Termios struct, the Iflag /
// Lflag bits, VMIN / VTIME, TIOCGWINSZ) is spelled identically on both, so this pair of constants is the
// whole of the portability gap — a build-tagged alias rather than a second copy of enterRawMode.
// CRITICALITY: LOW. Getting it wrong fails to compile; it cannot be wrong at runtime.
// DEPENDENCIES: golang.org/x/sys/unix.
package ttyraw

import "golang.org/x/sys/unix"

const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
)

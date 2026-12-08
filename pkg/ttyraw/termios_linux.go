//go:build linux

// BUSINESS PURPOSE: Linux's termios ioctls are TCGETS / TCSETS where the BSDs use TIOCGETA / TIOCSETA.
// See termios_bsd.go — this file exists so `GOOS=linux go build ./...` (what CI runs) covers these too.
// CRITICALITY: LOW. Getting it wrong fails to compile; it cannot be wrong at runtime.
// DEPENDENCIES: golang.org/x/sys/unix.
package ttyraw

import "golang.org/x/sys/unix"

const (
	ioctlGetTermios = unix.TCGETS
	ioctlSetTermios = unix.TCSETS
)

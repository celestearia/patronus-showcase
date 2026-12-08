//go:build !darwin && !linux

// Host physical memory, everywhere else: not known.
//
// Returning "unknown" rather than a plausible number is the point. A surface that renders an invented
// total would compute an invented pressure percentage from it, and an operator cannot tell the difference.
package api

func readHostTotalRAM() (bytes uint64, ok bool) { return 0, false }

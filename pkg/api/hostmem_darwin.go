//go:build darwin

// Host physical memory, macOS.
//
// BUSINESS PURPOSE: a denominator for model memory. "ornith holds 20 GB" means nothing without knowing
// whether the machine has 32 or 96.
//
// Total ONLY, deliberately: macOS has no single honest "available memory" number — free, inactive,
// purgeable and compressed pages all behave differently under pressure, and any one of them presented as
// "available" would be a guess wearing a number's clothing. The share of TOTAL that the models hold is
// measured on both sides, so that is what this surface reports.
package api

import "golang.org/x/sys/unix"

func readHostTotalRAM() (bytes uint64, ok bool) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil || total == 0 {
		return 0, false
	}
	return total, true
}

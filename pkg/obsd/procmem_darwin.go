//go:build darwin

// Resident set size, macOS.
//
// WHY A SUBPROCESS, stated plainly: macOS exposes RSS only through mach task_info, which needs cgo —
// golang.org/x/sys/unix has no pure-Go path to it, and kinfo_proc's size fields are not RSS. The choice
// was cgo in the gateway or `ps` in the daemon, and `ps` in the daemon wins: obsd is a sampler with no
// request path to block and no PTY of its own, the command is read-only and fixed (no user input reaches
// it), and the alternative would add a C toolchain dependency to a process whose whole job is to watch.
package obsd

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
)

func readProcessMemory(ctx context.Context) ([]ProcessMemory, error) {
	// Fixed argv, no shell, no interpolation: nothing a caller supplies reaches this command line.
	output, err := exec.CommandContext(ctx, "/bin/ps", "-Ao", "pid=,rss=,comm=").Output()
	if err != nil {
		return nil, err
	}
	samples := make([]ProcessMemory, 0, 32)
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		kilobytes, rssErr := strconv.ParseInt(fields[1], 10, 64)
		if pidErr != nil || rssErr != nil {
			continue // a header or a malformed row; skip rather than fail the whole sample
		}
		// comm is the REST of the line: a macOS command is a path and may contain spaces.
		command := strings.TrimSpace(strings.Join(fields[2:], " "))
		samples = append(samples, ProcessMemory{PID: pid, Command: command, RSSBytes: kilobytes * 1024})
	}
	return samples, nil
}

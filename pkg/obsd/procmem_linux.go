//go:build linux

// Resident set size, Linux: /proc, no subprocess.
package obsd

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func readProcessMemory(_ context.Context) ([]ProcessMemory, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	samples := make([]ProcessMemory, 0, 16)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 { // /proc holds non-numeric entries too
			continue
		}
		command, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		if err != nil {
			continue // the process exited between the listing and the read; not an error
		}
		rss, ok := readVmRSS(filepath.Join("/proc", entry.Name(), "status"))
		if !ok {
			continue
		}
		samples = append(samples, ProcessMemory{PID: pid, Command: strings.TrimSpace(string(command)), RSSBytes: rss})
	}
	return samples, nil
}

// readVmRSS pulls VmRSS (in kB) out of /proc/<pid>/status.
func readVmRSS(path string) (bytes int64, ok bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(content), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line) // "VmRSS:", "4210000", "kB"
		if len(fields) < 2 {
			return 0, false
		}
		kilobytes, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, false
		}
		return kilobytes * 1024, true
	}
	return 0, false // kernel threads have no VmRSS
}

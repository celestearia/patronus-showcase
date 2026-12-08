//go:build linux

// Host physical memory, Linux. See hostmem_darwin.go for why only the total is reported.
package api

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func readHostTotalRAM() (bytes uint64, ok bool) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line) // "MemTotal:", "16316948", "kB"
		if len(fields) < 2 {
			return 0, false
		}
		kilobytes, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || kilobytes == 0 {
			return 0, false
		}
		return kilobytes * 1024, true
	}
	return 0, false
}

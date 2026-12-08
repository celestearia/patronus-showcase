// Process memory sampling: the daemon measures what the gateway cannot.
//
// BUSINESS PURPOSE: the Admin model page reports what OLLAMA says a model costs, and Ollama's figure is
// its own allocation accounting — MEASURED on an Apple Silicon host, it claimed 5.78 GB for a loaded
// embedder whose llama-server process actually held 4.21 GB, stable across samples. A 27% overstatement
// presented as "RAM usage" is the kind of number an operator plans around and is wrong about.
//
// WHY THE DAEMON AND NOT THE GATEWAY: real RSS on macOS needs mach task_info, i.e. cgo — or a `ps` call.
// The gateway is the wrong place for either: it serves requests and hosts a PTY, so neither a C toolchain
// nor process spawning belongs on its read path. obsd already exists to watch things, has no request path
// to block, and owns the stream these samples belong in.
//
// EMIT ON CHANGE, NOT ON A METRONOME. The console ring holds 5000 events and is how answers are
// diagnosed; a sample every tick would push real events out of it to say "still 4.21 GB". A model
// appearing, growing, shrinking or vanishing is news. Steady state is not.
// CRITICALITY: MED - observability. Every failure path here is silent-and-carry-on by design: a sampler
// that takes the daemon down would trade a diagnostic for an outage.
package obsd

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"patronus/pkg/obs"
)

// ProcessMemory is one process's MEASURED resident set size, as the operating system reports it.
type ProcessMemory struct {
	PID      int
	Command  string
	RSSBytes int64
}

// Defaults for the sampler. The interval is slow on purpose: RSS is a background fact, and the point is
// to catch a model loading or being evicted, not to plot a curve.
const (
	DefaultSampleInterval = 20 * time.Second
	// changeFraction and changeFloor together define "news". A model load moves gigabytes and always
	// qualifies; allocator jitter of a few megabytes never does.
	changeFraction = 0.05
	changeFloor    = 32 << 20
)

// MemorySampler periodically measures matching processes and reports the changes.
type MemorySampler struct {
	sink     interface{ Ingest(obs.Event) }
	match    []string
	interval time.Duration
	// last is the RSS last REPORTED per pid, not last measured — so a slow drift that never crosses the
	// threshold in one step still reports once it has drifted far enough in total.
	last map[int]int64
	now  func() time.Time
	read func(context.Context) ([]ProcessMemory, error)
}

// NewMemorySampler builds a sampler reporting processes whose command contains any of match
// (case-insensitive). An empty match list reports nothing rather than everything: sampling every process
// on the host would be a surveillance tool, not a diagnostic.
func NewMemorySampler(sink interface{ Ingest(obs.Event) }, match []string, interval time.Duration) *MemorySampler {
	if interval <= 0 {
		interval = DefaultSampleInterval
	}
	lowered := make([]string, 0, len(match))
	for _, name := range match {
		if trimmed := strings.ToLower(strings.TrimSpace(name)); trimmed != "" {
			lowered = append(lowered, trimmed)
		}
	}
	return &MemorySampler{
		sink: sink, match: lowered, interval: interval,
		last: map[int]int64{}, now: time.Now, read: readProcessMemory,
	}
}

// Run samples until ctx is cancelled. It takes a first sample immediately, so a restart reports the
// current state rather than leaving the console blank until the first tick.
func (s *MemorySampler) Run(ctx context.Context) {
	if len(s.match) == 0 {
		return
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	s.SampleOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.SampleOnce(ctx)
		}
	}
}

// SampleOnce measures and reports whatever changed. Exported so a test drives it deterministically
// instead of waiting on a ticker.
func (s *MemorySampler) SampleOnce(ctx context.Context) {
	sampleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	samples, err := s.read(sampleCtx)
	if err != nil {
		// Deliberately silent: an unreadable sample is not worth an event every tick, and the absence of
		// process.memory events is itself the signal that sampling is not working.
		return
	}

	seen := map[int]bool{}
	for _, sample := range samples {
		if !s.matches(sample.Command) {
			continue
		}
		seen[sample.PID] = true
		previous, known := s.last[sample.PID]
		if known && !worthReporting(previous, sample.RSSBytes) {
			continue
		}
		s.last[sample.PID] = sample.RSSBytes
		s.emit(sample.PID, shortCommand(sample.Command), sample.RSSBytes, "resident")
	}
	// A process that vanished is the most interesting event of all: it is a model being evicted, and
	// without this the console's last word on it would be the size it held forever.
	for pid := range s.last {
		if seen[pid] {
			continue
		}
		delete(s.last, pid)
		s.emit(pid, "", 0, "gone")
	}
}

func (s *MemorySampler) matches(command string) bool {
	lowered := strings.ToLower(command)
	for _, name := range s.match {
		if strings.Contains(lowered, name) {
			return true
		}
	}
	return false
}

func (s *MemorySampler) emit(pid int, component string, rss int64, state string) {
	attrs := map[string]string{
		"state":     state,
		"pid":       strconv.Itoa(pid),
		"rss_bytes": strconv.FormatInt(rss, 10),
	}
	if component != "" {
		attrs["component"] = component
	}
	s.sink.Ingest(obs.Event{
		Time:  s.now().UTC(),
		Level: "INFO",
		Event: "process.memory",
		Attrs: attrs,
	})
}

// worthReporting decides whether a change is news. Both a fraction and a floor, because 5% of a 20 GB
// model is a gigabyte (too coarse on its own) while 5% of a 60 MB helper is three megabytes (too fine).
func worthReporting(previous, current int64) bool {
	delta := current - previous
	if delta < 0 {
		delta = -delta
	}
	if delta >= changeFloor {
		return true
	}
	if previous <= 0 {
		return current > 0
	}
	return float64(delta)/float64(previous) > changeFraction
}

// shortCommand reduces a command to its basename, so "/Applications/Ollama.app/.../llama-server" reports
// as "llama-server" — a token the console can group on rather than a path that differs per install.
func shortCommand(command string) string {
	base := filepath.Base(strings.TrimSpace(command))
	if base == "." || base == string(filepath.Separator) {
		return strings.TrimSpace(command)
	}
	return base
}

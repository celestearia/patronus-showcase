// The memory sampler: what it reports, what it stays quiet about, and what it refuses to watch.
//
// CRITICALITY LEVEL: MED. The tests that matter are the SILENCE ones — a sampler that chatters every tick
// pushes real events out of a 5000-entry ring, turning a diagnostic into the thing that destroys
// diagnostics.
package obsd

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"patronus/pkg/obs"
)

type recordingSink struct{ events []obs.Event }

func (r *recordingSink) Ingest(event obs.Event) { r.events = append(r.events, event) }

// samplerOver builds a sampler reading a scripted sequence of samples, one per SampleOnce call.
func samplerOver(sink *recordingSink, match []string, rounds [][]ProcessMemory) *MemorySampler {
	sampler := NewMemorySampler(sink, match, time.Second)
	call := 0
	sampler.read = func(context.Context) ([]ProcessMemory, error) {
		if call >= len(rounds) {
			return nil, nil
		}
		round := rounds[call]
		call++
		return round, nil
	}
	return sampler
}

func rss(gb float64) int64 { return int64(gb * 1e9) }

// TestMemorySampler_ReportsNewsAndStaysQuietOtherwise is the whole design in one test: a model appearing,
// growing and vanishing are each reported exactly once; the ticks in between produce nothing.
func TestMemorySampler_ReportsNewsAndStaysQuietOtherwise(t *testing.T) {
	sink := &recordingSink{}
	llama := func(gb float64) []ProcessMemory {
		return []ProcessMemory{{PID: 42, Command: "/Applications/Ollama.app/llama-server", RSSBytes: rss(gb)}}
	}
	sampler := samplerOver(sink, []string{"llama-server"}, [][]ProcessMemory{
		llama(4.52), // 1. first sight -> reported
		llama(4.52), // 2. unchanged   -> silent
		llama(4.53), // 3. jitter      -> silent
		llama(9.10), // 4. a second model loaded into the same process -> reported
		{},          // 5. evicted     -> reported as gone
		{},          // 6. still gone  -> silent
	})
	for i := 0; i < 6; i++ {
		sampler.SampleOnce(context.Background())
	}

	if len(sink.events) != 3 {
		for _, e := range sink.events {
			t.Logf("  emitted: %s %v", e.Event, e.Attrs)
		}
		t.Fatalf("got %d events, want exactly 3 (first sight, growth, eviction)", len(sink.events))
	}
	if got := sink.events[0].Attrs["rss_bytes"]; got != strconv.FormatInt(rss(4.52), 10) {
		t.Errorf("first event rss = %s, want the measured 4.52 GB", got)
	}
	if sink.events[0].Attrs["component"] != "llama-server" {
		t.Errorf("component = %q, want the basename \"llama-server\"", sink.events[0].Attrs["component"])
	}
	if sink.events[2].Attrs["state"] != "gone" {
		t.Errorf("the last event should be the eviction; got state=%q", sink.events[2].Attrs["state"])
	}
	if sink.events[2].Attrs["rss_bytes"] != "0" {
		t.Errorf("a gone process holds nothing; got rss_bytes=%q", sink.events[2].Attrs["rss_bytes"])
	}
}

// TestMemorySampler_ForgetsProcessesThatExited keeps the sampler from leaking a map entry per pid on a
// host that churns processes — and from reporting the same eviction twice.
func TestMemorySampler_ForgetsProcessesThatExited(t *testing.T) {
	sink := &recordingSink{}
	sampler := samplerOver(sink, []string{"llama-server"}, [][]ProcessMemory{
		{{PID: 1, Command: "llama-server", RSSBytes: rss(4)}},
		{},
		{},
	})
	for i := 0; i < 3; i++ {
		sampler.SampleOnce(context.Background())
	}
	if len(sampler.last) != 0 {
		t.Errorf("exited pids must be forgotten; %d entries remain", len(sampler.last))
	}
	gone := 0
	for _, event := range sink.events {
		if event.Attrs["state"] == "gone" {
			gone++
		}
	}
	if gone != 1 {
		t.Errorf("an eviction must be reported once, not every tick; got %d", gone)
	}
}

// TestMemorySampler_EmptyMatchWatchesNothing: sampling every process on the host would be a surveillance
// tool rather than a diagnostic, so an empty match list must mean nothing, never everything.
func TestMemorySampler_EmptyMatchWatchesNothing(t *testing.T) {
	for _, match := range [][]string{nil, {}, {""}, {"   "}} {
		sink := &recordingSink{}
		sampler := samplerOver(sink, match, [][]ProcessMemory{
			{{PID: 1, Command: "something-private", RSSBytes: rss(8)}},
		})
		sampler.SampleOnce(context.Background())
		if len(sink.events) != 0 {
			t.Errorf("match %v: reported %d processes; an empty match must watch nothing", match, len(sink.events))
		}
		// Run must also return immediately rather than ticking forever over nothing.
		done := make(chan struct{})
		go func() { sampler.Run(context.Background()); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Errorf("match %v: Run did not return for an empty match list", match)
		}
	}
}

func TestMemorySampler_MatchesCaseInsensitivelyAcrossThePath(t *testing.T) {
	sink := &recordingSink{}
	sampler := samplerOver(sink, []string{"ollama"}, [][]ProcessMemory{{
		{PID: 1, Command: "/Applications/Ollama.app/Contents/MacOS/Ollama", RSSBytes: rss(0.17)},
		{PID: 2, Command: "/usr/bin/unrelated", RSSBytes: rss(1)},
	}})
	sampler.SampleOnce(context.Background())
	if len(sink.events) != 1 {
		t.Fatalf("want only the matching process, got %d events", len(sink.events))
	}
	if sink.events[0].Attrs["component"] != "Ollama" {
		t.Errorf("component = %q, want the basename", sink.events[0].Attrs["component"])
	}
}

// TestMemorySampler_AFailedSampleIsNotAMassEviction is the sharp version of "a failing sample is silent".
//
// The first version of this test only asserted "no events", which a broken implementation passes
// trivially: with nothing read there is nothing to emit. The real hazard is the EVICTION SWEEP — if a
// transient `ps` failure fell through to it, every tracked process would be reported gone at once, and the
// console would show the whole model stack evaporating when in fact one subprocess call failed.
func TestMemorySampler_AFailedSampleIsNotAMassEviction(t *testing.T) {
	sink := &recordingSink{}
	sampler := NewMemorySampler(sink, []string{"llama-server"}, time.Second)

	// Round 1 succeeds, so the sampler is tracking two live processes.
	live := []ProcessMemory{
		{PID: 1, Command: "llama-server", RSSBytes: rss(4)},
		{PID: 2, Command: "llama-server", RSSBytes: rss(9)},
	}
	failing := false
	sampler.read = func(context.Context) ([]ProcessMemory, error) {
		if failing {
			return nil, errors.New("ps failed")
		}
		return live, nil
	}
	sampler.SampleOnce(context.Background())
	if len(sink.events) != 2 {
		t.Fatalf("setup: want 2 first-sight events, got %d", len(sink.events))
	}

	// Now the sampler cannot read. Nothing has died; the measurement failed.
	failing = true
	for i := 0; i < 3; i++ {
		sampler.SampleOnce(context.Background())
	}
	for _, event := range sink.events[2:] {
		t.Errorf("a failed sample emitted %s %v — a failed measurement is not an eviction",
			event.Event, event.Attrs)
	}
	if len(sampler.last) != 2 {
		t.Errorf("tracked processes must survive a failed sample; %d remain of 2", len(sampler.last))
	}

	// And when reading recovers, the still-unchanged processes stay quiet rather than re-announcing.
	failing = false
	sampler.SampleOnce(context.Background())
	if len(sink.events) != 2 {
		t.Errorf("recovery re-announced unchanged processes: %d events total, want 2", len(sink.events))
	}
}

// TestWorthReporting_BothSidesOfBothThresholds walks the fraction AND the floor, because either alone is
// wrong at one end of the scale: 5% of a 20 GB model is a gigabyte, 5% of a 60 MB helper is 3 MB.
func TestWorthReporting_BothSidesOfBothThresholds(t *testing.T) {
	cases := []struct {
		name              string
		previous, current int64
		want              bool
	}{
		{"identical", rss(4), rss(4), false},
		{"tiny jitter on a large process", rss(20), rss(20) + 1<<20, false},
		{"just under the floor", rss(4), rss(4) + changeFloor - 1, false},
		{"exactly the floor", rss(4), rss(4) + changeFloor, true},
		{"a model loading", 0, rss(4), true},
		{"a model unloading", rss(4), 0, true},
		{"shrink past the floor", rss(9), rss(9) - changeFloor, true},
		{"small process crossing the fraction", 100 << 20, 120 << 20, true},
		{"small process under both", 100 << 20, 101 << 20, false},
		{"zero to zero", 0, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := worthReporting(c.previous, c.current); got != c.want {
				t.Errorf("worthReporting(%d, %d) = %v, want %v", c.previous, c.current, got, c.want)
			}
		})
	}
}

func TestShortCommand(t *testing.T) {
	for input, want := range map[string]string{
		"/Applications/Ollama.app/Contents/Resources/llama-server": "llama-server",
		"llama-server":   "llama-server",
		"  /usr/bin/x  ": "x",
		"":               "",
	} {
		if got := shortCommand(input); got != want {
			t.Errorf("shortCommand(%q) = %q, want %q", input, got, want)
		}
	}
}

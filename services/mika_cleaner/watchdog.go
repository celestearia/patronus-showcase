// Streaming loop watchdog: stop a model that has started repeating, instead of paying for the whole
// budget and trimming the result.
//
// BUSINESS PURPOSE: capping num_predict bought a 10x speed-up, but it is blunt — the model still GENERATES
// a full budget of garbage before Detrim throws it away. Measured on 634 real replies, the raw output had
// a median of 5,436 chars against 333 chars of real content, so most tokens were waste. Watching the
// stream lets the call be abandoned a few repeats in rather than thousands of tokens later.
//
// ABORTING IS DESTRUCTIVE IN A WAY TRIMMING IS NOT. Detrim only removes a tail it can inspect in full and
// judge; the watchdog must decide from a prefix, with no way to see what would have come next. An OCR
// model emits tables COLUMN-MAJOR, so a register with a dozen identical timestamps looks exactly like a
// loop while it is being written. Every threshold here is therefore set FAR above the trimmer's: the
// trimmer cuts at 3-4 repeats, the watchdog waits for 12, because a false abort silently truncates real
// data while a late abort merely costs a few hundred tokens.
//
// CRITICALITY: MED — it can end a generation early. DEPENDENCIES: stdlib only; detectors from detrim.go.
package main

import "strings"

const (
	// A loop must repeat this many times before the stream is abandoned. Deliberately ~3x the trimmer's
	// thresholds: the trimmer sees the whole reply, the watchdog is guessing from a prefix.
	watchdogMinLineRepeats  = 12
	watchdogMinCycleRepeats = 10
	watchdogMaxCyclePeriod  = 8
	// Nothing is judged until this much text exists, so a short reply is never cut off mid-thought.
	watchdogMinChars = 600
	// Only the tail is examined; a loop is by definition what the model is doing NOW.
	watchdogWindow = 4000
)

// looksLooping reports whether the tail of a partial reply is a decoder that has stopped making progress.
// Conservative by construction — see the package note on why a false positive is worse than a late one.
func looksLooping(partial string) bool {
	if len(partial) < watchdogMinChars {
		return false
	}
	tail := partial
	if len(tail) > watchdogWindow {
		tail = tail[len(tail)-watchdogWindow:]
	}
	all := strings.Split(tail, "\n")
	// For LINE and BLOCK comparison the final element is dropped: mid-stream it is a partially-received
	// line and would not match its predecessors even inside a perfect loop.
	whole := all
	if len(whole) > 1 {
		whole = whole[:len(whole)-1]
	}
	// The TOKEN check keeps it. A loop that lives inside ONE line ("Yes No Yes No …", "POLAROID …")
	// has no newline to end it, so dropping the final element discards the only line that is looping —
	// which is exactly how this check first failed to fire on two measured shapes.
	return trailingLineRepeats(whole) >= watchdogMinLineRepeats ||
		trailingBlockRepeats(whole) >= watchdogMinCycleRepeats ||
		trailingTokenRepeats(all) >= watchdogMinCycleRepeats
}

// trailingLineRepeats counts how many times the final non-blank line repeats back-to-back.
func trailingLineRepeats(lines []string) int {
	end := lastNonBlank(lines)
	if end == 0 {
		return 0
	}
	last := normalizeLine(lines[end-1])
	if last == "" {
		return 0
	}
	n := 0
	for i := end; i > 0 && normalizeLine(lines[i-1]) == last; i-- {
		n++
	}
	return n
}

// trailingBlockRepeats counts back-to-back repeats of a multi-line block at the tail.
func trailingBlockRepeats(lines []string) int {
	end := lastNonBlank(lines)
	best := 0
	for size := 2; size <= maxBlockLen; size++ {
		if end < size*2 {
			break
		}
		block := normalizedSlice(lines[end-size : end])
		if !anyNonEmpty(block) {
			continue
		}
		n, j := 1, end-size
		for j-size >= 0 && equalStrings(normalizedSlice(lines[j-size:j]), block) {
			n++
			j -= size
		}
		if n > best {
			best = n
		}
	}
	return best
}

// trailingTokenRepeats counts a repeating token cycle inside the final line — the shape that fills one
// enormous line rather than many ("POLAROID POLAROID …", "Yes No Yes No …").
func trailingTokenRepeats(lines []string) int {
	end := lastNonBlank(lines)
	if end == 0 {
		return 0
	}
	toks := strings.Fields(lines[end-1])
	best := 0
	for period := 1; period <= watchdogMaxCyclePeriod; period++ {
		if len(toks) < period*2 {
			break
		}
		cycle := toks[len(toks)-period:]
		n, i := 1, len(toks)-period
		for i-period >= 0 && equalStrings(toks[i-period:i], cycle) {
			n++
			i -= period
		}
		if n > best {
			best = n
		}
	}
	return best
}

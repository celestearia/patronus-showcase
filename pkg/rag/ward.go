// Panic-button ward detection — 1:1 port of ward.py.
//
// BUSINESS PURPOSE: the security preamble tells the model to reply with EXACTLY the ward sentinel on a
// detected prompt-injection/jailbreak. This turns that sentinel into a "warded" signal, buffering the
// opening of a token stream so no prose leaks before the ward/answer decision is made.
// CRITICALITY: HIGH.
package rag

import "strings"

// WardSentinel is the exact string the model emits (preamble rule 5) to flag an injection attempt.
const WardSentinel = "[[PROTEGO]]"

// IsWarded is true when text LEADS with the sentinel (ignoring leading whitespace). Only a leading
// sentinel counts — a mid-sentence quote of it is a normal answer, so the model can't be tricked into
// warding by echoing the token.
func IsWarded(text string) bool {
	return strings.HasPrefix(strings.TrimLeft(text, " \t\r\n\v\f"), WardSentinel)
}

// StreamEvent is one classified piece of the output stream: Kind is "warded" or "delta".
type StreamEvent struct {
	Kind string
	Text string
}

// ClassifyStream classifies a stream of scrubbed output pieces as a ward or as answer deltas, buffering
// the opening until enough non-whitespace has arrived to decide (the sentinel may arrive split across
// tokens or after leading newlines). Exact port of ward.classify_stream.
func ClassifyStream(pieces []string) []StreamEvent {
	var out []StreamEvent
	buffer := ""
	decided := false
	sentinelLen := len([]rune(WardSentinel))
	for _, piece := range pieces {
		if piece == "" {
			continue
		}
		if !decided {
			buffer += piece
			// Wait until the non-whitespace prefix is at least the sentinel length; deciding earlier
			// (e.g. on a leading newline) would misclassify "\n[[PROTEGO]]" as a real answer.
			if len([]rune(strings.TrimLeft(buffer, " \t\r\n\v\f"))) < sentinelLen {
				continue
			}
			if IsWarded(buffer) {
				return []StreamEvent{{Kind: "warded"}}
			}
			decided = true
			out = append(out, StreamEvent{Kind: "delta", Text: buffer})
			continue
		}
		out = append(out, StreamEvent{Kind: "delta", Text: piece})
	}
	// Stream ended while still buffering: the whole answer was shorter than the sentinel.
	if !decided && buffer != "" {
		if IsWarded(buffer) {
			return []StreamEvent{{Kind: "warded"}}
		}
		out = append(out, StreamEvent{Kind: "delta", Text: buffer})
	}
	return out
}

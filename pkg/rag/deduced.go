// Deduction marker — labels a grounded answer that was INFERRED from the retrieved context rather than stated
// in it verbatim.
//
// BUSINESS PURPOSE: some answerable questions are not written down word-for-word — the facts are all in the
// retrieved context but the answer requires one logical step ("PAs must be imported into the registry to run,
// therefore a non-imported PA will not run"). The persona used to refuse these ("I do not have that
// information") even though the deduction is fully grounded. Now the model may give the deduction, but must
// begin its reply with DeducedSentinel so the pipeline can strip the token and mark the answer "deduced from
// the retrieved context (medium confidence)" — the engineer is told to verify, and grounding is NOT loosened
// (the stripped reply still passes VerifyGrounding, so an inference that strays from the context is refused).
// The sentinel is a NON-bracketed prefix by design: an earlier [[DEDUCED]] form sat beside the ward token
// ([[PROTEGO]]) and destabilised it (the model emitted the WARD on ordinary questions), so a distinct
// non-bracketed prefix is used — the security token must never be perturbed.
// CRITICALITY: MED (recall for one-step grounded deductions; honest confidence labelling). DEPENDS ON: the
// answer persona emitting the token (ollama.go), answerWith stripping + flagging it (rag.go).
package rag

import "strings"

// DeducedSentinel is the exact prefix the answer persona emits at the START of a reply that is a grounded
// deduction rather than a directly-stated fact. NON-bracketed on purpose: a double-bracketed form ([[DEDUCED]])
// sat next to the ward token ([[PROTEGO]]) and made the model spuriously emit the WARD on ordinary questions.
const DeducedSentinel = "DEDUCED:"

// deducedWhitespace is the cutset trimmed around the sentinel (matches ward.IsWarded's set).
const deducedWhitespace = " \t\r\n\v\f"

// IsDeduced reports whether text LEADS with the sentinel (ignoring leading whitespace). Only a leading token
// counts — a mid-sentence quote of it is a normal answer — exactly like IsWarded.
func IsDeduced(text string) bool {
	return strings.HasPrefix(strings.TrimLeft(text, deducedWhitespace), DeducedSentinel)
}

// StripDeduced removes a leading sentinel (and the whitespace around it) so the marker never reaches grounding,
// the citations, or the rendered answer. A no-op when the text does not lead with the sentinel.
func StripDeduced(text string) string {
	trimmed := strings.TrimLeft(text, deducedWhitespace)
	if !strings.HasPrefix(trimmed, DeducedSentinel) {
		return text
	}
	return strings.TrimLeft(trimmed[len(DeducedSentinel):], deducedWhitespace)
}

// leadingSentinelStripper returns an incremental (write, flush) pair that forwards a token stream to out while
// removing a leading sentinel — so the raw marker never flashes in the live answer view (the final envelope is
// authoritative, but a marked deduction streams for the whole generation, unlike the rare ward). It withholds
// output until the non-whitespace prefix is at least the sentinel's length (so the token can arrive split across
// chunks or after leading newlines — the same buffering rule as ClassifyStream), then decides once. flush must
// be called when the stream ends, to emit an answer shorter than the sentinel. out==nil yields no-op funcs.
func leadingSentinelStripper(sentinel string, out func(string)) (write func(string), flush func()) {
	if out == nil {
		return func(string) {}, func() {}
	}
	var buf strings.Builder
	decided := false
	emit := func() {
		s := buf.String()
		trimmed := strings.TrimLeft(s, deducedWhitespace)
		if strings.HasPrefix(trimmed, sentinel) {
			if rest := strings.TrimLeft(trimmed[len(sentinel):], deducedWhitespace); rest != "" {
				out(rest)
			}
			return
		}
		if s != "" {
			out(s)
		}
	}
	write = func(piece string) {
		if piece == "" {
			return
		}
		if decided {
			out(piece)
			return
		}
		buf.WriteString(piece)
		// Wait until the non-whitespace prefix is at least the sentinel length before deciding — a shorter prefix
		// can still turn into the sentinel (mirrors ClassifyStream, so "\n[[DEDUCED]]" is not misread early).
		if len(strings.TrimLeft(buf.String(), deducedWhitespace)) < len(sentinel) {
			return
		}
		decided = true
		emit()
	}
	flush = func() {
		if decided {
			return
		}
		decided = true
		emit()
	}
	return write, flush
}

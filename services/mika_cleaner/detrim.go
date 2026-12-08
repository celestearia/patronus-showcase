// Degenerate-tail trimming for OCR transcriptions.
//
// BUSINESS PURPOSE: a transcription model reads a page correctly and then cannot stop — it fills the rest
// of the token budget with a repeating line (``` / POLAROID / a looping nameplate block). That tail must
// not reach the corpus: it dilutes the chunk's embedding and floods the table container's row lookup with
// false matches (one measured reply repeated "19-2214" enough to contribute 2,772 digits).
//
// ONLY A TRAILING RUN IS CUT. Trimming repetition wherever it appears destroys real data: an OCR model
// emits tables COLUMN-MAJOR, so a column of timestamps legitimately produces eleven identical consecutive
// lines mid-document — cutting there cost one measured image 59 points of recall. A decoder loop never
// recovers; it runs to the end. So the signal is not "repeats" but "repeats all the way to the end", and
// anything followed by fresh content is data.
//
// Validated on 44 real replies (spike_31 §10): recall preserved EXACTLY (cell 0.836, numeric 0.816) while
// 52% of the text is removed.
//
// CRITICALITY: MED — this decides what text enters the corpus. DEPENDENCIES: stdlib only.
package main

import "strings"

const (
	// A loop must repeat more than any plausible real repetition. A table can legitimately show the same
	// short cell on 3 consecutive rows; a 4th identical consecutive line is a decoder stuck.
	maxConsecutiveLines = 3
	maxConsecutiveToks  = 4 // "0 0 0 0" is real in a data row; a 5th repeat is not
	maxBlockCycles      = 2
	// A nameplate photo looped a 7-line block; at 6 it went undetected, stayed repetitive, and the
	// substance gate then REJECTED 29 distinct tokens of real data. The bound must exceed the longest
	// real looped block.
	maxBlockLen = 24 // a 19-line block cycle was measured in the wild; the bound must exceed it
	// The reply is usually cut off mid-block when the budget runs out (a real nameplate ended
	// "AC 100-2"), so the final line may be a partial repeat matching nothing. Ignoring a few trailing
	// lines lets the cycle underneath be seen.
	maxTrailingPartial  = 3
	maxDetrimPasses     = 8 // bounded: every pass strictly shortens the input
	maxTokenCyclePeriod = 8 // longest repeating token sequence treated as a loop ("Yes No" is period 2)
	maxTokenCycles      = 4 // a cycle repeated more than this is a decoder stuck, not content
	// Only prose this long is eligible for digit-flattened loop detection (see normalizeLine).
	minCounterLoopChars = 60
	// A reply must carry this many distinct real tokens to be worth storing. Pure garbage collapses to
	// one or two ("```markdown", "POLAROID"), and a ONE-token reply has a unique-token ratio of 1.0 — so
	// a diversity check alone admits exactly what the gate exists to stop.
	minDistinctTokens = 8
	minUniqueRatio    = 0.25
)

// markdownArtefacts are decoder output, never page content.
var markdownArtefacts = map[string]bool{"```": true, "```markdown": true, "---": true, "|": true, "``": true}

// normalizeLine collapses the small variation a loop drifts through, so an INCREMENTING loop is still
// recognised as one. Measured: a model latched onto a single sentence and incremented its step number
// ("10.2.13. Adjust the gates…", "10.2.14. Adjust the gates…", … 10.2.53), which made every line textually
// distinct while carrying no new information — 13,654 chars of nothing. Digits are the axis loops drift
// along, so they are flattened for DETECTION only; the original lines are what get kept or cut.
// SCOPE IS DELIBERATELY NARROW. Digit-flattening a TABLE ROW is catastrophic: "| 04/19 | acme | 3062 |"
// and "| 04/19 | acme | 3061 |" normalise identically, so a real 12-row register collapses to 3 lines —
// measured, on the first attempt. A row of a table is therefore never normalised; nor is a short line,
// where digits carry most of the meaning. Only LONG, PIPE-FREE PROSE is eligible, which is the shape the
// counter loop actually takes.
func normalizeLine(s string) string {
	t := strings.TrimSpace(s)
	if strings.Contains(t, "|") || len([]rune(t)) < minCounterLoopChars {
		return strings.ToLower(t) // exact match (case-insensitive) — no digit flattening
	}
	var b strings.Builder
	prevDigit := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if r >= '0' && r <= '9' {
			if !prevDigit {
				b.WriteByte('#')
			}
			prevDigit = true
			continue
		}
		prevDigit = false
		b.WriteRune(r)
	}
	return b.String()
}

// trailingTokenCycle cuts a repeating token SEQUENCE at the end of a line, keeping one copy of the cycle.
// The identical-token case is period 1; a period of 2+ catches an alternating loop ("Yes No Yes No …"),
// which the identical-run check cannot see because no two adjacent tokens match.
func trailingTokenCycle(line string) string {
	toks := strings.Fields(line)
	for period := 1; period <= maxTokenCyclePeriod; period++ {
		if len(toks) < period*(maxTokenCycles+1) {
			continue
		}
		cycle := toks[len(toks)-period:]
		reps, i := 1, len(toks)-period
		for i-period >= 0 && equalStrings(toks[i-period:i], cycle) {
			reps++
			i -= period
		}
		if reps > maxTokenCycles {
			return strings.Join(toks[:i+period], " ") // keep ONE copy of the cycle
		}
	}
	return line
}

// Detrim removes a degenerate trailing run. Idempotent; returns "" only for empty or all-loop input.
func Detrim(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	for pass := 0; pass < maxDetrimPasses; pass++ {
		before := len(lines)
		if n := len(lines); n > 0 {
			lines[n-1] = trailingTokenCycle(trailingTokenRun(lines[n-1]))
		}
		lines = cutTrailingLineRun(lines)
		lines = cutTrailingBlockCycle(lines)
		if len(lines) == before {
			break
		}
	}
	if n := len(lines); n > 0 {
		lines[n-1] = trailingTokenCycle(trailingTokenRun(lines[n-1]))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// IsDegenerate reports whether what survives trimming is too repetitive or too thin to store. Such a
// reply must not enter the corpus: an empty description makes the figure vanish from retrieval entirely,
// and a stored loop floods the table container's row lookup.
func IsDegenerate(text string) bool {
	t := Detrim(text)
	if t == "" {
		return true
	}
	toks := strings.Fields(t)
	if len(toks) == 0 {
		return true
	}
	uniq := map[string]bool{}
	for _, tk := range toks {
		uniq[tk] = true
	}
	if float64(len(uniq))/float64(len(toks)) < minUniqueRatio {
		return true
	}
	return len(meaningfulTokens(t)) < minDistinctTokens
}

// meaningfulTokens are distinct tokens carrying information: alphanumeric, not a markdown artefact.
func meaningfulTokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, t := range strings.Fields(text) {
		if markdownArtefacts[t] || !hasAlnum(t) {
			continue
		}
		out[t] = true
	}
	return out
}

func hasAlnum(s string) bool {
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// trailingTokenRun cuts a run of one token that reaches the END of the line, keeping ONE copy — the token
// itself is usually a real value the loop happened to repeat, so dropping it would lose read data.
func trailingTokenRun(line string) string {
	toks := strings.Fields(line)
	if len(toks) <= maxConsecutiveToks {
		return line
	}
	last := toks[len(toks)-1]
	i := len(toks)
	for i > 0 && toks[i-1] == last {
		i--
	}
	if len(toks)-i > maxConsecutiveToks {
		return strings.Join(toks[:i+1], " ")
	}
	return line
}

// cutTrailingLineRun cuts a trailing run of identical lines, keeping one.
func cutTrailingLineRun(lines []string) []string {
	end := lastNonBlank(lines)
	if end == 0 {
		return lines
	}
	last := normalizeLine(lines[end-1])
	i := end
	for i > 0 && normalizeLine(lines[i-1]) == last {
		i--
	}
	if end-i > maxConsecutiveLines {
		return lines[:i+1]
	}
	return lines
}

// cutTrailingBlockCycle cuts a trailing cycle of a repeating block, keeping one copy. It retries with a
// few trailing lines ignored, because a budget-truncated final line matches nothing.
func cutTrailingBlockCycle(lines []string) []string {
	end := lastNonBlank(lines)
	for drop := 0; drop <= maxTrailingPartial; drop++ {
		if cut, ok := cycleEndingAt(lines, end-drop); ok {
			return cut
		}
	}
	return lines
}

// cycleEndingAt finds a repeating block ending exactly at idx. Size starts at 2: size 1 is the
// identical-line case, already handled by cutTrailingLineRun with its own (higher) threshold, and running
// it here too would cut at 3 repeats where that function deliberately allows 3.
func cycleEndingAt(lines []string, idx int) ([]string, bool) {
	if idx <= 0 {
		return nil, false
	}
	for size := 2; size <= maxBlockLen; size++ {
		if idx < size*(maxBlockCycles+1) {
			continue
		}
		block := normalizedSlice(lines[idx-size : idx])
		if !anyNonEmpty(block) {
			continue
		}
		cycles, j := 1, idx-size
		for j-size >= 0 && equalStrings(normalizedSlice(lines[j-size:j]), block) {
			cycles++
			j -= size
		}
		if cycles > maxBlockCycles {
			return lines[:j+size], true
		}
	}
	return nil, false
}

func lastNonBlank(lines []string) int {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return end
}

func normalizedSlice(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = normalizeLine(s)
	}
	return out
}

func anyNonEmpty(in []string) bool {
	for _, s := range in {
		if s != "" {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

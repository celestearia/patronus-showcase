// Sibling-chunk stitching for sequential procedures.
//
// BUSINESS PURPOSE: a numbered procedure (calibration, replacement, power-up) spans several CONTIGUOUS chunks,
// but selection is relevance-driven (MMR diversity / cross-encoder rerank) and has no notion of "these steps
// continue" — so it routinely lands the chunk holding steps 8.2.3–8.2.8 and drops the one continuing at 8.2.9,
// handing the engineer a procedure that stops mid-sequence. spike_29 §7.3 measured this directly: tightening the
// context budget made a CMOS replacement answer lose its login steps and a [Figure N] anchor, i.e. procedural
// answers are chunk-boundary limited. This restores continuity WITHOUT widening k for every query (context size
// is the TTFT cost, spike_29 §7.1): it appends only the immediate successor chunk, and only when that successor
// provably continues the same numbered section.
//
// CRITICALITY: MED (answer completeness on procedures; never gates safety). DEPENDENCIES: chunk ids are
// "<doc>#<ordinal>" (figures are "#figN" and are excluded), so ordering comes from the id, not a column.
package rag

import (
	"regexp"
	"strconv"
	"strings"
)

// maxStitchedSiblings bounds how many continuation chunks one query may add. Context tokens are the TTFT cost
// (~590 tok/s prompt-eval), so continuity is bought deliberately, not by widening the budget everywhere.
const maxStitchedSiblings = 2

// stepLineRe matches a leading step number on its own line: "8.", "8.2.9", "12) ". Anchored to line start so a
// mid-sentence "rev 2.0" or a measurement never reads as a step.
var stepLineRe = regexp.MustCompile(`(?m)^\s*(\d+(?:\.\d+)*)[.)]?\s`)

// chunkOrdinal splits a chunk id into its document prefix and ordinal ("doc:man-45#7" -> "doc:man-45", 7).
// ok is false for a figure ("#fig0") or any id without a numeric suffix — figures have no step continuity.
func chunkOrdinal(id string) (prefix string, ordinal int, ok bool) {
	i := strings.LastIndex(id, "#")
	if i < 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(id[i+1:])
	if err != nil {
		return "", 0, false
	}
	return id[:i], n, true
}

// stepNumbers returns the leading step numbers of each line, in order ("8.2.9", "8.2.10", …).
func stepNumbers(text string) []string {
	m := stepLineRe.FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(m))
	for _, g := range m {
		out = append(out, g[1])
	}
	return out
}

// continuesProcedure reports whether next carries on the same numbered section cur was in the middle of. The
// test is deliberately conservative — the SAME top-level section on both sides (8.2.3.2 -> 8.2.3.2.1, 8.2.8 ->
// 8.2.9, 8.2.13 -> 8.3 all qualify; section 8 -> an unrelated appendix 12 does not). Both sides must actually be
// numbered, so narrative prose is never stitched.
func continuesProcedure(cur, next string) bool {
	cs, ns := stepNumbers(cur), stepNumbers(next)
	if len(cs) == 0 || len(ns) == 0 {
		return false
	}
	last := cs[len(cs)-1]
	first := ns[0]
	return topSection(last) == topSection(first)
}

// topSection is the first component of a step number ("8.2.9" -> "8").
func topSection(step string) string {
	if i := strings.Index(step, "."); i >= 0 {
		return step[:i]
	}
	return step
}

// StitchProcedureSiblings appends the immediate successor chunk of each selected hit when that successor
// continues the same numbered procedure and is not already selected. Successors are inserted directly AFTER
// their parent so the procedure reads in order, and at most maxStitchedSiblings are added per query. Returns
// hits unchanged when nothing qualifies (the common case), so non-procedural traffic pays only one scan.
func StitchProcedureSiblings(store *Store, hits []Hit) []Hit {
	if store == nil || len(hits) == 0 {
		return hits
	}
	selected := make(map[string]bool, len(hits))
	for _, h := range hits {
		selected[h.ID] = true
	}
	// Collect the successor ids worth fetching (same doc, ordinal+1, not already selected), in hit order.
	wanted := make(map[string]string, len(hits)) // successor id -> parent id
	order := make([]string, 0, len(hits))
	for _, h := range hits {
		if h.Source == "document.figure" {
			continue
		}
		prefix, n, ok := chunkOrdinal(h.ID)
		if !ok {
			continue
		}
		succ := prefix + "#" + strconv.Itoa(n+1)
		if selected[succ] || wanted[succ] != "" {
			continue
		}
		wanted[succ] = h.ID
		order = append(order, succ)
	}
	if len(wanted) == 0 {
		return hits
	}
	// One pass over the corpus to fetch the candidates (no per-query map of every row).
	found := make(map[string]Hit, len(wanted))
	for i := range store.Rows {
		if _, want := wanted[store.Rows[i].ID]; want {
			found[store.Rows[i].ID] = store.Rows[i]
		}
	}
	// Keep only true continuations, capped.
	parentOf := make(map[string][]Hit, len(order))
	added := 0
	for _, succID := range order {
		if added >= maxStitchedSiblings {
			break
		}
		succ, ok := found[succID]
		if !ok {
			continue
		}
		parentID := wanted[succID]
		var parentText string
		for _, h := range hits {
			if h.ID == parentID {
				parentText = h.Text
				break
			}
		}
		if !continuesProcedure(parentText, succ.Text) {
			continue
		}
		parentOf[parentID] = append(parentOf[parentID], succ)
		added++
	}
	if added == 0 {
		return hits
	}
	out := make([]Hit, 0, len(hits)+added)
	for _, h := range hits {
		out = append(out, h)
		out = append(out, parentOf[h.ID]...)
	}
	return out
}

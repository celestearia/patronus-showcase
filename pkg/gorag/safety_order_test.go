package gorag

import (
	"strings"
	"testing"
)

// REGRESSION: the hazard line came LAST, after a sentence describing the state it forbids, so the note read
// as an option followed by a caveat. Both facts are in the manual and both are kept — only the order moves,
// so the constraint is read before the consequences.
func TestTheHazardLineLeadsTheNote(t *testing.T) {
	note := []string{
		"With the rig isolated, the controller re-reads its stored values on the next three power cycles.",
		"If the rig is energised, the swap will not disturb the stored calibration.",
		"Safety: The rig must be isolated from the mains supply before the cover is removed.",
		"Source: Bench Procedure Rev. 2",
	}

	lines := safetyFirst(note)
	got := strings.Join(lines, "\n")
	if !strings.HasPrefix(lines[0], "Safety:") {
		t.Errorf("the hazard line does not lead:\n%s", got)
	}
	if !strings.HasPrefix(lines[len(lines)-1], "Source:") {
		t.Errorf("the source line is no longer last:\n%s", got)
	}
	// NOTHING is dropped — this reorders a grounded note, it does not edit it.
	for _, keep := range []string{"re-reads its stored values", "will not disturb the stored calibration",
		"isolated from the mains supply", "Bench Procedure Rev. 2"} {
		if !strings.Contains(got, keep) {
			t.Errorf("the reorder lost %q:\n%s", keep, got)
		}
	}
	if len(lines) != 4 {
		t.Errorf("line count changed from 4 to %d:\n%s", len(lines), got)
	}
}

// Other hazard labels the persona may produce lead the same way.
func TestEveryHazardLabelLeads(t *testing.T) {
	for _, label := range []string{"Safety:", "Warning:", "CAUTION:", "danger:", "Safety —"} {
		got := strings.Join(safetyFirst([]string{"Body sentence first.", label + " isolate the rig."}), "\n")
		if !strings.HasPrefix(got, label) {
			t.Errorf("%q did not lead:\n%s", label, got)
		}
	}
}

// A note with no hazard line must come back byte-identical — this runs on every answer, so it has to be
// inert when it has nothing to do.
func TestANoteWithoutAHazardIsUntouched(t *testing.T) {
	for _, same := range [][]string{
		nil,
		{""},
		{"   "},
		{"Just one sentence."},
		{"First paragraph.", "", "Second paragraph.", "Source: Bench Procedure Rev. 2"},
		{"The safety interlock is described earlier."}, // the WORD safety, not a hazard label
	} {
		got := safetyFirst(same)
		if strings.Join(got, "\x00") != strings.Join(same, "\x00") {
			t.Errorf("a note with no hazard line was altered:\n  in   %q\n  out  %q", same, got)
		}
	}
}

// Two hazard lines keep their relative order, and the body keeps its own.
func TestMultipleHazardLinesKeepTheirOrder(t *testing.T) {
	note := []string{"Body one.", "Warning: first hazard.", "Body two.", "Safety: second hazard.", "Source: X"}
	got := strings.Join(safetyFirst(note), "\n")
	want := "Warning: first hazard.\nSafety: second hazard.\nBody one.\nBody two.\nSource: X"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// parseBlocks is DETERMINISTIC work only: it orders the note and rewrites the opener. Deciding which
// sentence contradicts the steps is contextual and belongs to the model, so nothing is dropped here.
func TestParseBlocksOrdersButNeverJudges(t *testing.T) {
	answer := "Swap the cell on the carrier board.\n" +
		"1. Isolate the rig from the mains supply.\n" +
		"2. Release the retaining clip and lift the cell clear.\n" +
		"Alternatively, if the rig is powered up, the swap will not disturb the stored calibration.\n" +
		"Safety: The rig must be isolated from the mains supply before the cover is removed."

	var note string
	for _, b := range parseBlocks(answer, true) {
		if b.Type == "note" {
			note = b.Text
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(note), "Safety:") {
		t.Errorf("the hazard line does not lead:\n%s", note)
	}
	if strings.Contains(note, "Alternatively, if the rig is powered up") {
		t.Errorf("the opener rewrite did not run:\n%s", note)
	}
	// Still present — the judgement happens later, with the model.
	if !strings.Contains(note, "If the rig is powered up") {
		t.Errorf("parseBlocks dropped a sentence it has no business judging:\n%s", note)
	}
}

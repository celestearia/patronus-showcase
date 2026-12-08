package gorag

import (
	"strings"
	"testing"
)

// REGRESSION, and a safety one. A procedure whose first step isolates the unit ended with a trailing note
// that opened "Alternatively," on the OPPOSITE state — offering work on a live machine as the other way to
// do the job, directly against that first step and against the note's own safety line.
//
// Fixtures are synthetic bench text on purpose: the reported case is verbatim Acme procedure prose, and
// the shape is what this tests, not the wording.
func TestAConditionNoLongerOpensAsAnAlternative(t *testing.T) {
	in := "Alternatively, if the rig is energised, the swap will not disturb the stored calibration."
	got := leadWithTheCondition(in)
	want := "If the rig is energised, the swap will not disturb the stored calibration."
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A GENUINE alternative names an ACTION the engineer performs, and must survive untouched — that is the
// distinction the persona draws, and collapsing it would lose the fact that a second method exists.
func TestAGenuineAlternativeIsLeftAlone(t *testing.T) {
	for _, keep := range []string{
		"Alternatively, enable the automatic sync option.",
		"Alternatively, if the uplink is present, enable the automatic sync option.",
		"Alternatively, when the bench supply is available, connect it to the service port.",
		"Alternatively, on the larger frame, fit the wide carrier before closing the cover.",
	} {
		if got := leadWithTheCondition(keep); got != keep {
			t.Errorf("a genuine alternative was rewritten:\n  got  %q\n  want %q", got, keep)
		}
	}
}

// The rewrite has to work mid-paragraph too, and must not touch anything else in the note.
func TestTheRewriteIsScopedToTheOpener(t *testing.T) {
	in := "The controller re-reads its stored values. Alternatively, if the unit is already live, the retained clock is kept. " +
		"Safety: isolate the rig before removing the cover."
	want := "The controller re-reads its stored values. If the unit is already live, the retained clock is kept. " +
		"Safety: isolate the rig before removing the cover."
	if got := leadWithTheCondition(in); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Degenerate and adversarial inputs must not panic or corrupt the note.
func TestTheGuardLeavesEverythingElseIntact(t *testing.T) {
	for _, same := range []string{
		"",
		"Alternatively",                     // no comma, not the pattern
		"Alternatively, the swap is quick.", // no condition clause
		"Use the alternative method described earlier.", // the WORD alternative, not the opener
		"If the rig is energised, the clock is kept.",   // already correct — must be untouched
	} {
		if got := leadWithTheCondition(same); got != same {
			t.Errorf("input was altered:\n  in   %q\n  out  %q", same, got)
		}
	}
	// A lowercase opener is the same defect and is normalised the same way.
	if got := leadWithTheCondition("alternatively, if it is warm, the fan runs."); got != "If it is warm, the fan runs." {
		t.Errorf("a lowercase opener was not normalised: %q", got)
	}
}

// The guard has to be WIRED, not merely written. The unit tests above call leadWithTheCondition directly,
// so removing the call from parseBlocks left them all green — this goes through the parser the answer path
// actually uses.
func TestTheNoteGuardIsWiredIntoParseBlocks(t *testing.T) {
	// Deliberately a procedure that does NOT remove power, so this exercises the opener rewrite ALONE.
	// When the steps do isolate the instrument, dropPrecludedState removes the sentence outright instead —
	// that path has its own test, and mixing the two here hid which guard was doing the work.
	answer := "Set the bench timer.\n" +
		"1. Open the service menu.\n" +
		"2. Select the schedule tab.\n" +
		"Alternatively, if the rig is energised, the stored calibration is retained.\n" +
		"Safety: Keep the cover closed while the schedule is applied."

	var note string
	for _, b := range parseBlocks(answer, true) {
		if b.Type == "note" {
			note = b.Text
		}
	}
	if note == "" {
		t.Fatal("no note block was produced")
	}
	if strings.Contains(note, "Alternatively, if the rig is energised") {
		t.Errorf("the note still offers working on a live machine as an alternative:\n  %s", note)
	}
	if !strings.Contains(note, "If the rig is energised") {
		t.Errorf("the condition was lost instead of being led with:\n  %s", note)
	}
	// The rest of the note is untouched — the guard rewrites an opener, it does not edit content.
	if !strings.Contains(note, "Keep the cover closed") {
		t.Errorf("the safety line did not survive:\n  %s", note)
	}
}

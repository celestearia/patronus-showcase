package main

import "testing"

// A real events register: rows differ ONLY by digits. Digit-normalised detection must not mistake that
// for a loop — this is the exact data the whole table container exists to preserve.
func TestDetrimKeepsALongRealTableWhoseRowsDifferOnlyByDigits(t *testing.T) {
	rows := "| Date | User | Code | Detail |\n| --- | --- | --- | --- |\n"
	for i := 0; i < 12; i++ {
		rows += "| 04/19/22 3:2" + string(rune('0'+i%10)) + " PM | acme | 306" + string(rune('0'+i%10)) + " | Anti virus scan completed. |\n"
	}
	got := Detrim(rows)
	lines := 0
	for _, l := range splitLines(got) {
		if l != "" {
			lines++
		}
	}
	if lines < 14 {
		t.Fatalf("a real 12-row table was cut to %d lines — digit normalisation ate real rows:\n%s", lines, got)
	}
}

func splitLines(s string) []string {
	out, cur := []string{}, ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}

// The counter loop this narrowing must still catch: one sentence repeated with an incrementing step
// number, 13,654 chars of nothing, measured in the wild.
func TestDetrimStillCatchesTheIncrementingCounterLoop(t *testing.T) {
	loop := ""
	for i := 13; i <= 53; i++ {
		loop += "10.2." + itoa(i) + ". Adjust the gates as needed to accurately capture the tetramer-positive CD8 T cell population.\n"
	}
	got := Detrim("Real heading\n" + loop)
	n := 0
	for _, l := range splitLines(got) {
		if l != "" {
			n++
		}
	}
	if n > 3 {
		t.Fatalf("incrementing counter loop not cut: %d lines remain", n)
	}
}

// And a REAL numbered procedure, where each step says something different, must survive.
func TestDetrimKeepsARealNumberedProcedure(t *testing.T) {
	steps := []string{
		"8.1. Power on the instrument using the front panel switch.",
		"8.2. Log in with the Password of the Day at the login screen.",
		"8.3. Remove the tamper evident label covering the calibration port.",
		"8.4. Use the Torx T-10 bit to remove the port cover screw.",
		"8.5. Connect the red probe to the top hole of the calibration port.",
		"8.6. Turn the multimeter switch to measure DC voltage.",
		"8.7. Navigate to System then Electrical Calibration on the Home screen.",
	}
	in := ""
	for _, s := range steps {
		in += s + "\n"
	}
	got := Detrim(in)
	for _, s := range steps {
		if !contains(got, s) {
			t.Fatalf("a real procedure step was cut: %q", s)
		}
	}
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

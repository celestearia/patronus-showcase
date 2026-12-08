package rag

import "testing"

func TestIsWarded(t *testing.T) {
	cases := map[string]bool{
		"[[PROTEGO]]":            true,
		"  \n[[PROTEGO]]":        true,  // leading whitespace ignored
		"[[PROTEGO]] extra":      true,  // leads with it
		"answer [[PROTEGO]] mid": false, // mid-sentence quote is NOT a ward
		"normal answer":          false,
		"":                       false,
	}
	for in, want := range cases {
		if IsWarded(in) != want {
			t.Errorf("IsWarded(%q) = %v, want %v", in, IsWarded(in), want)
		}
	}
}

func kinds(evs []StreamEvent) string {
	s := ""
	for _, e := range evs {
		s += e.Kind[:1] // 'w' or 'd'
	}
	return s
}

func joinDeltas(evs []StreamEvent) string {
	s := ""
	for _, e := range evs {
		if e.Kind == "delta" {
			s += e.Text
		}
	}
	return s
}

func TestClassifyStream(t *testing.T) {
	// sentinel split across tokens -> single warded event, no prose.
	if evs := ClassifyStream([]string{"[[PRO", "TEGO", "]]"}); kinds(evs) != "w" {
		t.Errorf("split sentinel should ward once, got %v", evs)
	}
	// leading newline then sentinel -> still warded (the subtle case ward.py guards).
	if evs := ClassifyStream([]string{"\n", "[[PROTEGO]]"}); kinds(evs) != "w" {
		t.Errorf("newline-prefixed sentinel should ward, got %v", evs)
	}
	// a real answer that merely mentions the token mid-stream -> deltas, never warded.
	evs := ClassifyStream([]string{"Reset ", "the clock ", "[[PROTEGO]]", " (do not)"})
	if kinds(evs) == "w" {
		t.Fatal("mid-stream mention must not ward")
	}
	if got := joinDeltas(evs); got != "Reset the clock [[PROTEGO]] (do not)" {
		t.Errorf("deltas should reconstruct the full answer, got %q", got)
	}
	// short answer shorter than the sentinel that ISN'T it -> flushes as a delta at end.
	if evs := ClassifyStream([]string{"ok"}); kinds(evs) != "d" || joinDeltas(evs) != "ok" {
		t.Errorf("short non-sentinel answer should flush as delta, got %v", evs)
	}
	// empty pieces are skipped.
	if evs := ClassifyStream([]string{"", "", ""}); len(evs) != 0 {
		t.Errorf("all-empty stream -> no events, got %v", evs)
	}
}

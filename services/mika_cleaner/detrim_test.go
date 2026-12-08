package main

import "testing"

// Every case below is a shape observed in a real reply during spike_31 §9-§10. The Python reference
// (Docs/spikes/spike_31_vision_table_conversion/harness/detrim.py) carries the same table; the two must
// agree, because the spike's measured results were produced by the Python one and this is what ships.

func TestDetrimShapes(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"whitespace only", "   \n\t\n  ", ""},
		{"clean prose", "A photo of a pump.", "A photo of a pump."},
		{"trailing line loop", "Real data\n```\n```\n```\n```\n```\n```", "Real data\n```"},
		{"trailing token loop", "POLAROID POLAROID POLAROID POLAROID POLAROID POLAROID", "POLAROID"},
		{"trailing code loop", "hdr\n19-2214 19-2214 19-2214 19-2214 19-2214 19-2214", "hdr\n19-2214"},
		{"trailing block cycle", "Tray\nA B C\nTray\nA B C\nTray\nA B C", "Tray\nA B C"},

		// MUST NOT CUT — an OCR model emits tables column-major, so a column of repeated timestamps is
		// real data. Cutting here cost a measured image 59 points of recall.
		{"column-major repeats then recovers",
			"hdr\n3:22 PM\n3:22 PM\n3:22 PM\n3:22 PM\n3:22 PM\nDate User\nrow1\nrow2",
			"hdr\n3:22 PM\n3:22 PM\n3:22 PM\n3:22 PM\n3:22 PM\nDate User\nrow1\nrow2"},
		{"real table repeating a column value",
			"Date | User | Code\n04/19 | acme | 3062\n04/19 | acme | 3061\n04/19 | acme | 3032",
			"Date | User | Code\n04/19 | acme | 3062\n04/19 | acme | 3061\n04/19 | acme | 3032"},
		{"three identical trailing lines kept", "a\nx\nx\nx", "a\nx\nx\nx"},
		{"zeros in a data row", "vals\n0 0 0 0 1", "vals\n0 0 0 0 1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Detrim(c.in); got != c.want {
				t.Errorf("Detrim()\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestDetrimIsIdempotent(t *testing.T) {
	for _, in := range []string{
		"", "A photo.", "Real data\n```\n```\n```\n```\n```",
		"Tray\nA B C\nTray\nA B C\nTray\nA B C",
		"hdr\n3:22 PM\n3:22 PM\n3:22 PM\nDate\nrow",
	} {
		once := Detrim(in)
		if twice := Detrim(once); twice != once {
			t.Errorf("not idempotent for %q:\n once %q\ntwice %q", in, once, twice)
		}
	}
}

// TestDetrimCutsTruncatedTail is named for the bug it guards: a real nameplate looped an 85x block but
// the reply ended mid-line ("AC 100-2"), so the trailing window matched nothing, the text stayed
// repetitive, and the substance gate then REJECTED 29 distinct tokens of real data.
func TestDetrimCutsTruncatedTail(t *testing.T) {
	block := "MaxCycle\nMADE IN U.S.A.\nAC 100-240V 2A\n50-60Hz\nFuses:\n4A SB 250V\n"
	in := "WARNING\nHazardous voltage.\nMODEL: SPRUCE\nVIRAL No: 121\n" + block + block + block + block + "MaxCycle\nMADE IN U.S.A.\nAC 100-2"
	got := Detrim(in)
	if len(got) >= len(in) {
		t.Fatalf("truncated tail not cut: %d -> %d chars", len(in), len(got))
	}
	for _, want := range []string{"MODEL: SPRUCE", "VIRAL No: 121", "4A SB 250V"} {
		if !contains(got, want) {
			t.Errorf("trim lost real nameplate data %q", want)
		}
	}
	if IsDegenerate(in) {
		t.Error("a nameplate with 29 distinct tokens must survive the gate, not be rejected")
	}
}

func TestIsDegenerateGate(t *testing.T) {
	cases := []struct {
		name         string
		in           string
		wantRejected bool
	}{
		// A one-token reply has a unique-token ratio of 1.0 — a diversity check ALONE admits exactly
		// this garbage, which is why substance is checked too.
		{"bare fence", "```markdown", true},
		{"single token", "POLAROID", true},
		{"two repeated values", "19-2214\n\n\n19-2214", true},
		{"thin label", "Acme GT\nFLOW TRANSFECTION SYSTEM\nwww.example.com\nDELL", true},
		{"empty", "", true},
		{"whitespace", "   \n  ", true},
		{"real nameplate", "WARNING\nHazardous voltage.\nAccidental power more servicing.\n" +
			"CE\nMODEL: SPRUCE\nVIRAL No: 121\nAC 100-240V 2A\n50-60Hz\nFuses: 4A SB 250V\nMADE IN U.S.A.", false},
		{"real transcription", "Date User Event Severity Details\n" +
			"04/19 acme 3062 Audit Anti virus scan completed.\n" +
			"04/19 acme 3061 Audit Anti virus scan started.", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsDegenerate(c.in); got != c.wantRejected {
				t.Errorf("IsDegenerate(%q) = %v, want %v", c.in, got, c.wantRejected)
			}
		})
	}
}

func TestDetrimHandlesAdversarialInput(t *testing.T) {
	// Must not panic or hang on degenerate shapes.
	big := ""
	for i := 0; i < 5000; i++ {
		big += "```\n"
	}
	for _, in := range []string{big, "\n\n\n\n", "a", "|", "| | | |", "\x00\x01", "é ü ñ 漢字"} {
		got := Detrim(in)
		if Detrim(got) != got {
			t.Errorf("not idempotent on adversarial input %q", truncate(in))
		}
	}
	if Detrim(big) != "```" {
		t.Errorf("a 5000-line pure loop should reduce to one copy, got %q", Detrim(big))
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

func truncate(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

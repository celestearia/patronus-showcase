package retrieval

import (
	"strings"
	"testing"

	"patronus/pkg/rag"
)

func TestClassifyQueryIntent(t *testing.T) {
	cases := map[string]string{
		"How do I change the clock on the instrument?":     "procedural",
		"What is the part number for the PA-400 assembly?": "spec_lookup",
		"reset and reboot the controller":                  "procedural",
		"material and dimension spec of the gasket":        "spec_lookup",
		"the weather today":                                "procedural", // no signal -> default
	}
	for q, want := range cases {
		if got := ClassifyQueryIntent(q); got != want {
			t.Errorf("ClassifyQueryIntent(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestCalculateFrictionSurfaceOrdering(t *testing.T) {
	// same text, different surface -> friction must increase spec < ui < windows < cli < hardware.
	txt := "Do the thing."
	order := []string{"spec_sheet", "instrument_ui", "windows_os", "cli", "hardware_physical"}
	prev := -1.0
	for _, s := range order {
		f := CalculateFriction(s, txt)
		if f <= prev {
			t.Errorf("friction not increasing: %s=%v not > %v", s, f, prev)
		}
		prev = f
	}
	// numbered steps raise friction above the no-steps default.
	stepped := "1. open\n2. click\n3. save\n4. reboot\n5. verify"
	if CalculateFriction("instrument_ui", stepped) <= CalculateFriction("instrument_ui", "no steps here") {
		t.Error("more enumerated steps should raise friction")
	}
}

// The path of least resistance: an instrument_ui path outranks a hardware path even at lower relevance.
func TestClusterAndRankPrefersLowFriction(t *testing.T) {
	hits := []rag.Hit{
		{ID: "hw", Title: "Hardware fix", Surface: "hardware_physical", RRFScore: 0.030, Text: "unplug"},
		{ID: "ui", Title: "UI fix", Surface: "instrument_ui", RRFScore: 0.028, Text: "tap settings"},
	}
	paths := ClusterAndRank(hits, 0.40)
	if len(paths) != 2 || paths[0].PathID != "ui" {
		t.Fatalf("least-friction (ui) should be primary, got %+v", paths)
	}
}

func TestClusterAndRankThresholdAndScope(t *testing.T) {
	hits := []rag.Hit{
		{ID: "a", Surface: "instrument_ui", RRFScore: 0.030, Text: "x"},
		{ID: "b", Surface: "cli", RRFScore: 0.005, Text: "y"}, // 0.005 < 0.030*0.40=0.012 -> dropped
	}
	paths := ClusterAndRank(hits, 0.40)
	if len(paths) != 1 || paths[0].PathID != "a" {
		t.Fatalf("weak path should be filtered by the relevance threshold, got %+v", paths)
	}
	if ClusterAndRank(nil, 0.4) != nil {
		t.Error("no hits -> nil")
	}
}

// The reconciliation requirement: the multi-path prompt MUST carry the security preamble + fencing.
func TestBuildMultiPathPromptHasSecurityPreamble(t *testing.T) {
	mp := Resolve("how do I reset it", []rag.Hit{
		{ID: "ui", Title: "Reset", Surface: "instrument_ui", RRFScore: 0.03, Text: "tap reset"},
	}, 0.40)
	prompt := BuildMultiPathPrompt("how do I reset it", mp)
	if !strings.Contains(prompt, "SECURITY AND GROUNDING RULES") {
		t.Error("multi-path prompt must include the security preamble (injection defense)")
	}
	if !strings.Contains(prompt, "<<<CONTEXT") || !strings.Contains(prompt, ">>>END_CONTEXT") {
		t.Error("path content must be fenced as untrusted")
	}
	if !strings.Contains(prompt, "[[PROTEGO]]") {
		t.Error("ward sentinel rule must be present (rides in the preamble)")
	}
}

func TestResolveEmpty(t *testing.T) {
	mp := Resolve("q", nil, 0.4)
	if mp.Primary != nil || len(mp.Alternatives) != 0 {
		t.Errorf("empty hits -> no paths, got %+v", mp)
	}
	if mp.Intent == "" {
		t.Error("intent should still be classified on empty hits")
	}
}

package rag

import (
	"strings"
	"testing"

	"patronus/pkg/taxonomy"
)

// Prompts enumerate instruments in PROSE, and prose cannot be generated from the taxonomy without also
// generating the meaning around it ("which share a Windows-based UI", "Maple qPCR"). So these are guarded
// instead: adding an instrument to pkg/taxonomy/data must FAIL here, forcing whoever added it to decide
// what the router should be told about it — rather than silently leaving a classifier that has never heard
// of the new model.
//
// The distinction that matters is enumeration vs. illustration. clarifyClassifierSystem states the FULL
// portfolio and is wrong the moment it is incomplete. condense.go's "(e.g. Ginkgo, Aspen, Spruce, Vine)" is an
// example list inside an instruction to preserve whatever model is present, and stays correct when a fifth
// model exists — so it is deliberately NOT guarded.
func TestPromptsThatEnumerateInstrumentsStayComplete(t *testing.T) {
	for _, p := range []struct{ name, text string }{
		{"clarifyClassifierSystem", clarifyClassifierSystem},
	} {
		for _, in := range taxonomy.Default.Instruments() {
			if !strings.Contains(p.text, in.Name) {
				t.Errorf("%s never mentions %q — the router has not been told this instrument exists",
					p.name, in.Name)
			}
		}
	}
}

// The one instrument matcher, asserted to BE the one: a second copy in this package is the drift that
// primer.go and decompose.go were both carrying.
func TestOneInstrumentMatcherForThePackage(t *testing.T) {
	want := `(?i)\b(aspen|ginkgo|spruce|vine)\b`
	if got := instrumentNameRe.String(); got != want {
		t.Errorf("instrumentNameRe = %q, want %q", got, want)
	}
	// Every consumer canonicalises through the taxonomy, so none of them can spell a name its own way.
	for alias, want := range map[string]string{
		"aspen": "Aspen", "ASPEN": "Aspen", "ginkgo": "Ginkgo", "spruce": "Spruce", "vine": "Vine",
		"maple": "Maple", "bioanalyzer": "Bioanalyzer", "dogwood": "Dogwood",
	} {
		if got := canonicalInstrument(alias); got != want {
			t.Errorf("canonicalInstrument(%q) = %q, want %q", alias, got, want)
		}
	}
	// The retired string surgery would have produced "MXx" here. An unknown alias yields "", never a guess.
	for _, alias := range []string{"", "mtx", "nope", "ex"} {
		if got := canonicalInstrument(alias); got != "" {
			t.Errorf("canonicalInstrument(%q) = %q, want \"\" (never invent a model)", alias, got)
		}
	}
}

// comparisonEntities and soleInstrument must agree with the taxonomy's own casing, since both feed strings
// straight into a retrieval query and a user-visible answer.
func TestInstrumentCasingIsConsistentAcrossConsumers(t *testing.T) {
	if got := comparisonEntities("what is the difference between the aspen and the VINE"); len(got) != 2 ||
		got[0] != "Aspen" || got[1] != "Vine" {
		t.Errorf("comparisonEntities = %v, want [Aspen Vine]", got)
	}
	if got := soleInstrument("and on a ginkgo?"); got != "Ginkgo" {
		t.Errorf("soleInstrument = %q, want Ginkgo", got)
	}
	if got := comparisonEntities("just the spruce"); got != nil {
		t.Errorf("a single instrument is not a comparison, got %v", got)
	}
}

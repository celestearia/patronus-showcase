package rag

import (
	"strings"
	"testing"

	"patronus/pkg/deployment"
)

// The CRITICAL property of the out-of-domain gate: it must NEVER refuse a genuine field-service question,
// including ones that carry the common technical words the audit flagged as false-positive risks ("power",
// "system", "cable") and ones that mention a programming language (an instrument API is in-domain). A false
// refusal of a real query is far worse than letting an odd one through to the retrieval floor.
func TestCheckDomainAllowsRealServiceQueries(t *testing.T) {
	for _, q := range []string{
		"how do I change the clock on a Ginkgo",
		"Aspen won't power on after a CMOS swap — where do I start",
		"what is the part number for the OC-400 processing assembly",
		"error code E-402 on the Vine, what does it mean",
		"the power cable to the system is loose, is that the fault", // power/system/cable — audit's FP words
		"how do I export run data from Maple",
		"draft an email about case 00003398",
		"write a report summarizing the calibration results",          // "write a report" is in-domain drafting
		"does the Arbor platform support a Python API for automation", // programming term, still in-domain
		"who is the contact on this case",                             // "who is" must not trip the trivia gate
		"solve the no-display fault after the board swap",             // "solve" (not "solve for x") stays in-domain
		"clean the exterior of the Aspen",
	} {
		if d := CheckDomain(q); !d.Allowed {
			t.Errorf("real service query was wrongly refused as out-of-domain: %q (reason %q)", q, d.Reason)
		}
	}
}

// The gate must refuse blatantly out-of-domain requests (creative writing, trivia, jokes, homework math).
func TestCheckDomainRefusesBlatantlyOutOfDomain(t *testing.T) {
	for _, q := range []string{
		"write me a poem about spring",
		"what is the capital of France",
		"tell me a joke",
		"recipe for chocolate chip cookies",
		"solve for x: 2x + 3 = 7",
		"write a short story about a robot",
		"what is the derivative of x squared",
		"how to cook a medium rare steak",
	} {
		if d := CheckDomain(q); d.Allowed {
			t.Errorf("out-of-domain query was not refused: %q", q)
		}
	}
}

// Entity grounding flags a fabricated code (a number present in neither the context nor the question).
func TestVerifyEntityGroundingFlagsFabricatedCode(t *testing.T) {
	hits := []Hit{{Text: "The Ginkgo reports fault E-402 on the display board.", Context: ""}}
	ok, bad := VerifyEntityGrounding("You are seeing error E-905, which means the SBC failed.", "why the black screen", hits)
	if ok {
		t.Fatalf("fabricated code E-905 should be flagged; got grounded")
	}
	found := false
	for _, c := range bad {
		if c == "E-905" {
			found = true
		}
	}
	if !found {
		t.Errorf("want E-905 in the ungrounded list, got %v", bad)
	}
}

// A code that IS in the retrieved context passes; hyphen variants and the digit-run fallback are lenient.
func TestVerifyEntityGroundingAllowsGroundedCode(t *testing.T) {
	hits := []Hit{{Text: "Fault E-402 indicates the display board; replace part PA-400.", Context: ""}}
	if ok, bad := VerifyEntityGrounding("Fault E-402 means replace the PA400 board.", "black screen", hits); !ok {
		t.Errorf("E-402 (verbatim) and PA400 (hyphen variant of PA-400) should be grounded, flagged %v", bad)
	}
}

// A code the ENGINEER supplied in the question is legitimately echoed back even if the docs don't repeat it.
func TestVerifyEntityGroundingAllowsCodeFromQuestion(t *testing.T) {
	hits := []Hit{{Text: "Restart the instrument after the board reseat.", Context: ""}}
	if ok, _ := VerifyEntityGrounding("Error 00003398 relates to that reseat.", "what does case 00003398 say", hits); !ok {
		t.Errorf("a case number from the question must not be treated as fabricated")
	}
}

// No high-confidence codes in the answer -> nothing to verify -> grounded.
func TestVerifyEntityGroundingNoCodesIsGrounded(t *testing.T) {
	hits := []Hit{{Text: "Wipe the exterior with a dry cloth.", Context: ""}}
	if ok, bad := VerifyEntityGrounding("Clean the outer case with a dry cloth.", "how to clean", hits); !ok {
		t.Errorf("an answer with no codes should be grounded, flagged %v", bad)
	}
}

// The commitment pattern names the ACTIVE organisation, so a promise in its name is caught whichever
// deployment this binary serves — the neutral placeholder in CI, the real one under -tags deployment_local.
func TestCommitmentAdvisoryCatchesThePromiseInTheActiveOrganisationsName(t *testing.T) {
	org := deployment.Default.Organisation.Name
	for _, text := range []string{
		org + " will schedule a repair.",
		strings.ToUpper(org) + " WILL send a replacement.",
		strings.ToLower(org) + "'ll cover it.",
	} {
		if got := CheckAnswerAdvisories(text, false); len(got) == 0 {
			t.Errorf("%q made no advisory — a promise in the organisation's name must be flagged", text)
		}
	}
	if got := CheckAnswerAdvisories(org+" documents describe onsite service.", false); len(got) != 0 {
		t.Errorf("reporting what the organisation's documents say is not a promise; got %q", got)
	}
}

// Regression guard for the interpolation: an organisation name is DATA. Unquoted, "A.B" would match "AxB
// will…" and "C++" would not compile at all.
func TestCommitmentPatternQuotesTheOrganisationName(t *testing.T) {
	re := buildCommitmentRe("A.B")
	if !re.MatchString("A.B will replace the unit.") {
		t.Error("the literal name must match")
	}
	if re.MatchString("AxB will replace the unit.") {
		t.Error("a '.' in the name became a wildcard — the name was not quoted")
	}
	if !buildCommitmentRe("C++").MatchString("c++ will ship it.") {
		t.Error("a name with regex metacharacters must compile and match literally, case-insensitively")
	}
}

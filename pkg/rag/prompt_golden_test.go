package rag

import (
	"os"
	"path/filepath"
	"testing"
)

// FROZEN GOLDEN for the rag prompts and refusals that are not personas: the jailbreak classifier, the
// condense rewrite, the out-of-domain refusal, and the commitment advisory. Same rule as the persona freeze
// (persona_golden_test.go): a fixture, never regenerated; testdata/prompt_golden is the tracked neutral
// placeholder, testdata/prompt_golden.local the real deployment's text, read under -tags deployment_local.
//
// BUSINESS PURPOSE: each of these named one organisation and its instruments as literals. Moving them onto
// the deployment vocabulary must change NOTHING the real deployment sends, and only a whole-string freeze
// can prove that. CRITICALITY: HIGH (the classifier is a security filter; the refusals are user-facing).
func TestTheNonPersonaPromptsAreByteIdenticalToTheFrozenGolden(t *testing.T) {
	system, user := buildCondensePrompt([]Turn{{Role: "user", Content: "PRIOR"}}, "FOLLOWUP")
	advisories := CheckAnswerAdvisories("We will replace the unit.", false)
	if len(advisories) != 1 {
		t.Fatalf("want exactly the commitment advisory for a bare promise, got %q", advisories)
	}
	dir := goldenDirFor("testdata/prompt_golden")
	for name, got := range map[string]string{
		"jailbreak_classifier": jailbreakClassifierSystem,
		"condense":             "=== system ===\n" + system + "\n=== user ===\n" + user,
		"out_of_domain":        msgOutOfDomain,
		"commitment_advisory":  advisories[0],
	} {
		t.Run(name, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(dir, name+".txt"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			if got != string(want) {
				t.Errorf("the %s text no longer matches the frozen golden.\n%s", name,
					firstDifference(string(want), got))
			}
		})
	}
}

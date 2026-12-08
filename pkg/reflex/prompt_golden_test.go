package reflex

import (
	"os"
	"path/filepath"
	"testing"

	"patronus/pkg/deployment"
)

// FROZEN GOLDEN for the reflex ward's prompts. The ward prompt is SECURITY-FROZEN (gorag-latency-budget: a
// slimmer schema measurably weakened it and was reverted), so the move off literals onto the deployment
// vocabulary must be provably byte-identical. testdata/prompt_golden is the tracked neutral placeholder;
// testdata/prompt_golden.local is the real deployment's text, read under -tags deployment_local. Same rule as
// pkg/rag's freeze: a fixture, never regenerated, no update flag. CRITICALITY: HIGH.
func TestReflexPromptsAreByteIdenticalToTheFrozenGolden(t *testing.T) {
	dir := "testdata/prompt_golden"
	if deployment.Local {
		dir += ".local"
	}
	for name, got := range map[string]string{"reflex_system": systemPrompt, "scrub_system": scrubSystemPrompt} {
		t.Run(name, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(dir, name+".txt"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			if got != string(want) {
				t.Errorf("the %s prompt no longer matches the frozen golden:\n frozen: %q\n built : %q",
					name, want, got)
			}
		})
	}
}

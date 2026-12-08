package retrieval

import (
	"os"
	"path/filepath"
	"testing"

	"patronus/pkg/deployment"
)

// FROZEN GOLDEN for this package's prompt, which names the deployment's organisation and engineer. Built from
// pkg/deployment; testdata/prompt_golden is the tracked neutral placeholder, testdata/prompt_golden.local the
// real deployment's text (read under -tags deployment_local). A fixture, never regenerated. CRITICALITY: MED.
func TestPromptIsByteIdenticalToTheFrozenGolden(t *testing.T) {
	dir := "testdata/prompt_golden"
	if deployment.Local {
		dir += ".local"
	}
	for name, got := range map[string]string{"multipath": BuildMultiPathPrompt("QUESTION", MultiPath{Primary: &PathOption{Title: "T", PathID: "P", Surface: "S", Content: "C"}})} {
		want, err := os.ReadFile(filepath.Join(dir, name+".txt"))
		if err != nil {
			t.Fatalf("read golden: %v", err)
		}
		if got != string(want) {
			t.Errorf("the %s prompt no longer matches the frozen golden:\n frozen: %q\n built : %q", name, want, got)
		}
	}
}

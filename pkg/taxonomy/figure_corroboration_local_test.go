//go:build deployment_local

package taxonomy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A figure in this registry is what an engineer opens at an instrument, so a wrong one is worse than none.
// Three shipped rows pointed at a figure whose own description never mentions the part — most visibly a
// punched knockout hole served as the CMOS battery. The classifier's confidence could not catch it (310 of
// 314 records came back "high"), so the check that matters is CORROBORATION: the figure's independently
// written description must support the part it is filed under.
//
// This test enforces that for the three corrected rows, which is what it can enforce hermetically. The
// descriptions live in the cleaned sidecars, which are corpus artifacts and not committed, so the test
// SKIPS when they are absent rather than passing vacuously — an absent corpus is not evidence of a clean
// registry. Run it where the corpus is: `make deployment-check`.
//
// DEPLOYMENT-LOCAL: the rows below name parts and figures of the LOCAL deployment's taxonomy, checked
// against that deployment's corpus, so the test is compiled only with `-tags deployment_local` (where
// Default is the overlay). Under the neutral placeholder taxonomy there is no corpus to corroborate.
func TestCorrectedFiguresAreCorroboratedByTheirDescription(t *testing.T) {
	const artifacts = "../../services/mika_cleaner/artifacts"
	descriptions := loadFigureDescriptions(t, artifacts)
	if len(descriptions) == 0 {
		t.Skipf("no cleaned sidecars under %s — corpus not present in this checkout", artifacts)
	}

	// The rows corrected after the wrong-schematic report, with the word their description must contain.
	for _, tc := range []struct{ partID, mustMention string }{
		{"cmos-battery", "cmos"},
		{"barcode-reader", "barcode"},
		{"relay", "relay"},
	} {
		t.Run(tc.partID, func(t *testing.T) {
			fig, ok := Default.FigureFor(tc.partID, "")
			if !ok {
				t.Fatalf("part %q has no generic figure", tc.partID)
			}
			desc, ok := descriptions[fig.Image]
			if !ok {
				t.Fatalf("figure %q has no description in the corpus — it cannot be corroborated", fig.Image)
			}
			if !strings.Contains(strings.ToLower(desc), tc.mustMention) {
				t.Errorf("figure %q is filed under %q but its own description never mentions %q:\n  %s",
					fig.Image, tc.partID, tc.mustMention, truncate(desc, 200))
			}
		})
	}
}

// ocrTier introduces the literal page transcription; only the text before it describes the image.
var ocrTier = regexp.MustCompile(`(?i)text in image:`)

func loadFigureDescriptions(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		blob, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var sidecar struct {
			Images []struct {
				Filename string `json:"filename"`
				Analysis string `json:"ollama_analysis"`
			} `json:"images"`
		}
		if json.Unmarshal(blob, &sidecar) != nil {
			continue
		}
		for _, img := range sidecar.Images {
			if img.Filename == "" || strings.TrimSpace(img.Analysis) == "" {
				continue
			}
			if loc := ocrTier.FindStringIndex(img.Analysis); loc != nil {
				out[img.Filename] = strings.TrimSpace(img.Analysis[:loc[0]])
			} else {
				out[img.Filename] = strings.TrimSpace(img.Analysis)
			}
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Friction scoring — "path of least resistance" ranking (spike 12, reconciled).
//
// F(surface, text) = SurfacePenalty + 0.5*Steps + 0.5*Complexity + Invasiveness. Lower = simpler = ranked
// first. RECONCILIATION NOTE: the corpus does not (yet) carry per-chunk Steps/Complexity — spike 12 used
// synthetic values. Steps are estimated heuristically from numbered lines in the chunk; Complexity has no
// corpus signal and uses the neutral default. So on real data friction is dominated by the SURFACE, which
// is the honest, useful signal; richer per-chunk metadata is a tracked follow-on.
package retrieval

import (
	"math"
	"regexp"
)

// SurfaceWeights are the friction + invasiveness penalties per operational surface (spike 12 values).
type SurfaceWeights struct {
	SurfacePenalty float64
	Invasiveness   float64
}

var surfaceFrictionWeights = map[string]SurfaceWeights{
	"spec_sheet":            {SurfacePenalty: 0.0, Invasiveness: 0.0},
	"instrument_ui":         {SurfacePenalty: 1.0, Invasiveness: 0.0}, // standard operator touchscreen
	"instrument_ui_service": {SurfacePenalty: 2.5, Invasiveness: 0.0}, // protected service/calibration menu
	"windows_os":            {SurfacePenalty: 3.0, Invasiveness: 1.0},
	"cli":                   {SurfacePenalty: 4.0, Invasiveness: 1.5},
	"hardware_physical":     {SurfacePenalty: 5.0, Invasiveness: 3.0},
}

var numberedStep = regexp.MustCompile(`(?m)^\s*\d+[.)]\s`)

// CalculateFriction scores a resolution path. Unknown surfaces fall back to instrument_ui's weights.
func CalculateFriction(surface, text string) float64 {
	w, ok := surfaceFrictionWeights[surface]
	if !ok {
		w = surfaceFrictionWeights["instrument_ui"]
	}
	steps := estimateSteps(text)
	const complexity = 1.0 // no per-chunk complexity signal in the corpus yet (see file header)
	f := w.SurfacePenalty + 0.5*steps + 0.5*complexity + w.Invasiveness
	return math.Round(f*100) / 100
}

// estimateSteps counts numbered list items ("1." / "2)" ...) as a proxy for procedure length; a path with
// no enumerated steps falls back to the neutral default (3), matching spike 12's zero-value handling.
func estimateSteps(text string) float64 {
	n := len(numberedStep.FindAllStringIndex(text, -1))
	if n == 0 { // no enumerated steps (incl. empty/whitespace text) -> neutral default
		return 3.0
	}
	return float64(n)
}

package gorag

import (
	"os"
	"regexp"
	"testing"

	"patronus/pkg/deployment"
	"patronus/pkg/llm"
	"patronus/pkg/retrieval"
	"patronus/pkg/taxonomy"
)

const (
	cmosImage   = "Arbor_Power_up_inspection_points_Rev._20250423-pdfimg-013-049.jpg"
	pumpImage   = "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-001-004.jpg"
	sensorImage = "Arbor_Current_Sensor_Replacement_Rev_A-pdfimg-002-025.jpg"
	clockScreen = "Attachment_60068_REV11_-_Arbor_Ginkgo_Flow_Electroporation_System_Operating_Manual-pdfimg-046-264.png"
)

// Representative physical-part figures resolve to their canonical parts; anything else (including the Ginkgo
// clock/Time SOFTWARE screen) does not.
//
// cmosImage has now been corrected TWICE, and that is the thing to take from this comment.
//
//  1. It first named Arbor_Barcode_Reader_Troubleshooting…-002-010.jpg — a photograph of an SBC board, in
//     a Barcode Reader document — as the "CMOS Battery" schematic.
//  2. Spike 32's derived registry replaced it with SW3.1_Upgrade_Instructions…-007-028.jpg, which is a
//     photograph of a punched knockout hole in a sheet-metal panel from a LAN-cable upgrade sheet. The
//     classifier returned part="cmos battery", confidence="high", why="photograph of a coin cell battery
//     on a circuit board". None of that is in the image. It shipped, and an engineer saw it.
//
// Both times this constant was updated to whatever the registry then said, and both times that value was
// wrong. Pinning the registry's current answer tests STABILITY, not correctness — it cannot fail on a
// figure that is confidently mislabelled, because the label is exactly what it pins.
//
// The test that can fail on it is pkg/taxonomy's corroboration test: it asks whether the figure's own
// independently-written description mentions the part. Keep this constant in step with the registry; rely
// on that one for whether the registry is right.
func TestSchematicForImage(t *testing.T) {
	cases := map[string]string{cmosImage: "CMOS Battery", pumpImage: "Pump Assembly", sensorImage: "Current Sensor"}
	for img, want := range cases {
		if s, ok := SchematicForImage(img); !ok || s.Part != want {
			t.Errorf("SchematicForImage(%q) = (%+v, %v), want part %q", img, s, ok, want)
		}
	}
	for _, img := range []string{clockScreen, "some-other.jpg", ""} {
		if _, ok := SchematicForImage(img); ok {
			t.Errorf("SchematicForImage(%q) should be ok=false", img)
		}
	}
}

// Subject-part detection matches a registered part's alias as a whole word/phrase in the query.
func TestSchematicForQuery(t *testing.T) {
	hits := map[string]string{
		"how do I change the CMOS battery": "CMOS Battery",
		"replace the cmos on the SBC":      "CMOS Battery",
		"how do I replace the pump":        "Pump Assembly",
		"steps to swap the pump assembly":  "Pump Assembly",
		"recalibrate the current sensor":   "Current Sensor",
	}
	for q, want := range hits {
		if s, ok := SchematicForQuery(q); !ok || s.Part != want {
			t.Errorf("SchematicForQuery(%q) = (%+v, %v), want %q", q, s, ok, want)
		}
	}
	misses := []string{
		"how to change the clock/time on an instrument",
		"how do I make a pumpkin pie", // "pump" must NOT fire inside "pumpkin"
		"what is the current draw",    // "current" alone is not "current sensor"
		"",
	}
	for _, q := range misses {
		if s, ok := SchematicForQuery(q); ok {
			t.Errorf("SchematicForQuery(%q) should be ok=false, got %q", q, s.Part)
		}
	}
}

// canvasForAnswer's hybrid rule: procedural + a query-named part, preferring the answer's own retrieved figure,
// else the curated fallback via lookup; nil otherwise.
func TestCanvasForAnswer(t *testing.T) {
	cmosRetrieved := llm.Figure{Label: "Figure 1", Image: cmosImage, Caption: "the CMOS battery"}
	plain := llm.Figure{Label: "Figure 1", Image: "other.jpg"}
	lookup := func(image string) (llm.Figure, bool) {
		if image == cmosImage {
			return llm.Figure{Image: cmosImage, Caption: "curated CMOS caption", Title: "Arbor Barcode Reader Troubleshooting"}, true
		}
		return llm.Figure{}, false
	}

	// Retrieved-figure path: the reticled figure rode along -> use that cited figure.
	if got := canvasForAnswer(retrieval.IntentProcedural, "change the CMOS battery", []llm.Figure{plain, cmosRetrieved}, lookup); got == nil ||
		got.Kind != "schematic" || got.Part != "CMOS Battery" || got.Figure.Image != cmosImage || got.Figure.Caption != "the CMOS battery" {
		t.Fatalf("retrieved path: want the cited CMOS figure, got %+v", got)
	}
	// Fallback path: part named but not retrieved -> curated figure via lookup (grounded caption).
	if got := canvasForAnswer(retrieval.IntentProcedural, "change the CMOS battery", []llm.Figure{plain}, lookup); got == nil ||
		got.Figure.Image != cmosImage || got.Figure.Caption != "curated CMOS caption" {
		t.Fatalf("fallback path: want the curated CMOS figure via lookup, got %+v", got)
	}
	// Query names no registered part -> nil.
	if got := canvasForAnswer(retrieval.IntentProcedural, "how to change the clock", []llm.Figure{plain}, lookup); got != nil {
		t.Errorf("no part named: want nil, got %+v", got)
	}
	// Non-procedural intent -> nil even when the query names a part and its figure is present.
	if got := canvasForAnswer(retrieval.IntentDocumentQA, "change the CMOS battery", []llm.Figure{cmosRetrieved}, lookup); got != nil {
		t.Errorf("non-procedural: want nil, got %+v", got)
	}
	// Part named but the corpus lacks the figure (lookup miss) -> nil (missing beats wrong).
	if got := canvasForAnswer(retrieval.IntentProcedural, "change the CMOS battery", nil, func(string) (llm.Figure, bool) { return llm.Figure{}, false }); got != nil {
		t.Errorf("lookup miss: want nil, got %+v", got)
	}
}

// Instrument scoping — the defect this resolution path was rebuilt to fix. "Backup Power Supply" is
// photographed in the Aspen, Spruce and Vine manuals; the old registry stored the Aspen photograph and served it to
// everyone. The generic (unscoped) answer is deliberately unchanged, so nothing that worked yesterday moves.
func TestSchematicForQueryScopesToTheNamedInstrument(t *testing.T) {
	generic, ok := SchematicForQuery("replace the backup power supply")
	if !ok {
		t.Fatal("the unscoped query resolved to nothing")
	}
	vine, ok := SchematicForQuery("replace the backup power supply on the Vine")
	if !ok {
		t.Fatal("the Vine query resolved to nothing")
	}
	if vine.Image == generic.Image {
		t.Errorf("the Vine is still being shown the generic (Aspen) photograph %q", generic.Image)
	}
	aspen, _ := SchematicForQuery("replace the backup power supply on the Aspen")
	if aspen.Image != generic.Image {
		t.Errorf("the Aspen figure IS the generic one here; got %q want %q", aspen.Image, generic.Image)
	}
	// An instrument with no figure of its own falls back to the generic one — never to another
	// instrument's photograph, and never to nothing.
	ginkgo, ok := SchematicForQuery("replace the backup power supply on the Ginkgo")
	if !ok || ginkgo.Image != generic.Image {
		t.Errorf("Ginkgo should fall back to the generic figure, got (%q, %v)", ginkgo.Image, ok)
	}
	// TWO instruments named is ambiguous, and guessing which one is the failure mode this whole schema
	// exists to prevent: fall back, do not pick.
	both, ok := SchematicForQuery("is the backup power supply the same on the Spruce and the Vine")
	if !ok || both.Image != generic.Image {
		t.Errorf("an ambiguous query must fall back to generic, got (%q, %v)", both.Image, ok)
	}
	// The part label never changes with scoping — the frontend reticle map is keyed on it.
	for _, s := range []Schematic{generic, vine, aspen, ginkgo, both} {
		if s.Part != "Backup Power Supply" {
			t.Errorf("part label drifted under scoping: %q", s.Part)
		}
	}
}

// The alias that used to be decided by alphabetical accident. "pump key" contains "pump", which is Pump
// Assembly's alias; the old registry returned whichever row came first.
func TestSchematicForQueryPrefersTheLongestAlias(t *testing.T) {
	cases := map[string]string{
		"replace the pump key":             "Pump Key",
		"the pump key microswitch sticks":  "Pump Key Microswitch",
		"how do I replace the pump":        "Pump Assembly",
		"swap the cl-2 processing chamber": "CL-2 Processing Chamber",
	}
	for q, want := range cases {
		if s, ok := SchematicForQuery(q); !ok || s.Part != want {
			t.Errorf("SchematicForQuery(%q) = (%q, %v), want %q", q, s.Part, ok, want)
		}
	}
}

// Every figure this package can surface must be a real taxonomy figure with a usable kind — the properties
// a broken resolution path would violate. The DATA's own invariants (alias collisions, missing figures,
// dangling ids) are enforced by pkg/taxonomy at load and tested there.
func TestEverySurfacedSchematicIsWellFormed(t *testing.T) {
	seen := 0
	for _, p := range taxonomy.Default.Parts() {
		for _, a := range p.Aliases {
			s, ok := SchematicForQuery("please replace the " + a)
			if !ok {
				t.Errorf("alias %q of %q surfaces no schematic", a, p.ID)
				continue
			}
			if s.Part == "" || s.Image == "" {
				t.Errorf("alias %q surfaced an empty schematic %+v", a, s)
			}
			if s.Kind != KindDrawing && s.Kind != KindPhoto {
				t.Errorf("alias %q surfaced invalid kind %q", a, s.Kind)
			}
			if _, ok := SchematicForImage(s.Image); !ok {
				t.Errorf("image %q resolves forward but not back", s.Image)
			}
			seen++
		}
	}
	if seen == 0 {
		t.Fatal("no aliases were exercised — the taxonomy is empty")
	}
}

// figureRegions.ts is the fifth place part knowledge lives, and it is keyed by IMAGE with hand-drawn boxes,
// so it cannot be generated from the taxonomy — a box is a human judgement about pixels. It CAN be checked,
// and this is the check that matters: if a region's label names a taxonomy part, the image it is drawn on
// must be one of that part's figures. Otherwise the browser draws "CMOS battery" over something the backend
// does not consider the CMOS battery — which is the exact defect spike 32 fixed on the server side.
//
// Labels that name no part ("Time", a software tile) are exempt by construction: they are not claims about
// hardware, and the clock screen deliberately carries reticles without being a schematic.
//
// The file checked is the one that matches the taxonomy this binary serves: the tracked placeholder regions,
// or — under -tags deployment_local — the git-ignored figureRegions.local.ts keyed by the real corpus.
func TestFigureReticleLabelsAgreeWithTheTaxonomy(t *testing.T) {
	file := "../../apps/web/src/figureRegions.ts"
	if deployment.Local {
		file = "../../apps/web/src/figureRegions.local.ts"
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	entry := regexp.MustCompile(`(?s)"([^"]+\.(?:png|jpe?g))"\s*:\s*\[(.*?)\n\s*\],`)
	label := regexp.MustCompile(`label:\s*"([^"]+)"`)
	entries := entry.FindAllStringSubmatch(string(data), -1)
	if len(entries) == 0 {
		t.Fatal("parsed no reticle entries from figureRegions.ts — the guard is not actually running")
	}
	checked := 0
	for _, e := range entries {
		image := e[1]
		for _, l := range label.FindAllStringSubmatch(e[2], -1) {
			part, ok := taxonomy.Default.PartByAlias(l[1])
			if !ok {
				continue // not a hardware claim (e.g. the "Time" software tile)
			}
			checked++
			found := false
			for _, f := range taxonomy.Default.Figures() {
				if f.PartID == part.ID && f.Image == image {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("figureRegions.ts draws a %q reticle on %q, but the taxonomy's %s figures are elsewhere "+
					"— the browser would label a component the backend does not agree is that part",
					l[1], image, part.Name)
			}
		}
	}
	if checked == 0 {
		t.Error("no reticle label resolved to a taxonomy part — the guard checked nothing")
	}
}

// The clock/Time screen keeps its own invariant: it carries reticles for the lightbox but is a UI shot,
// so it must never be offered as a physical-part schematic.
func TestClockScreenIsNotASchematic(t *testing.T) {
	data, err := os.ReadFile("../../apps/web/src/figureRegions.ts")
	if err != nil {
		t.Fatalf("read figureRegions.ts: %v", err)
	}
	re := regexp.MustCompile(`(?m)^\s*"([^"]+\.(?:png|jpe?g))"\s*:`)
	reticled := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(data), -1) {
		reticled[m[1]] = true
	}
	if len(reticled) == 0 {
		t.Fatal("parsed no reticle image keys from figureRegions.ts")
	}
	if !reticled[clockScreen] {
		t.Errorf("expected the clock/Time screen to still carry reticles in figureRegions.ts, key not found")
	}
	if _, ok := SchematicForImage(clockScreen); ok {
		t.Error("the clock/Time software screen must NOT be a schematic (it is a UI shot, not a physical part)")
	}
}

package rag

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// arborFlow is FROZEN here, not read from the taxonomy. A test that asserted against
// taxonomy.Default.FlowLineNames() would pass whatever that returned — it would assert that the code equals
// itself. This is the list the clarify gate shipped, and the options an engineer is actually offered.
var arborFlow = []string{"Aspen", "Spruce", "Ginkgo", "Vine"}

// instrumentsIn moved from an unbounded strings.Contains onto the taxonomy's whole-word matcher. Measured
// across all 422 distinct corpus titles that change loses nothing, and these pin both halves of why.
func TestInstrumentsInMatchesRealTitlesAndNotFragments(t *testing.T) {
	hits := map[string][]string{
		"how do I set the clock on the Ginkgo":                        {"Ginkgo"},
		"MAN_60043_ASPEN_2nd_Gen_Operation_Manual_Rev_1.0__CUSTOMER_": {"Aspen"},
		"Attachment_60069_REV11_-_Arbor_Spruce_Flow_Electro":          {"Spruce"},
		"Arbor_Cover_Aspen_-_Spruce_-_Ginkgo_Removal_Rev.1":           {"Ginkgo", "Spruce", "Aspen"},
		"the Vine and the Ginkgo":                                     {"Ginkgo", "Vine"},
		"Maple qPCR calibration":                                      {"Maple"},
	}
	for text, want := range hits {
		if got := instrumentsIn(text); !slices.Equal(got, want) {
			t.Errorf("instrumentsIn(%q) = %v, want %v", text, got, want)
		}
	}
	// A fragment inside a longer token is not a named instrument, and the old unbounded match said it was.
	for _, text := range []string{"", "aspenx", "prefixginkgo", "viney", "no instrument at all"} {
		if got := instrumentsIn(text); len(got) != 0 {
			t.Errorf("instrumentsIn(%q) = %v, want none", text, got)
		}
	}
	// Canonical ORDER, not mention order — these become the options shown to an engineer.
	if got := instrumentsIn("the Vine, then the Aspen, then the Ginkgo"); !slices.Equal(got, []string{"Ginkgo", "Vine", "Aspen"}) {
		t.Errorf("instrumentsIn returned %v, want canonical order [Ginkgo Vine Aspen]", got)
	}
}

func TestClassifyGeneralVsSpecific(t *testing.T) {
	gen := func(out string, err error) CondenseGen {
		return func(context.Context, string, string) (string, error) { return out, err }
	}
	cases := []struct {
		out           string
		wantG, wantOK bool
	}{
		{"GENERAL", true, true},
		{"specific", false, true},
		{"I think this is GENERAL.", true, true},
		{"SPECIFIC — needs the instrument model", false, true},
		{"banana", false, false}, // unparseable → defer
		{"", false, false},
	}
	for _, c := range cases {
		g, ok := ClassifyGeneralVsSpecific(context.Background(), gen(c.out, nil), "q")
		if g != c.wantG || ok != c.wantOK {
			t.Errorf("out=%q → (general=%v, ok=%v), want (%v, %v)", c.out, g, ok, c.wantG, c.wantOK)
		}
	}
	if _, ok := ClassifyGeneralVsSpecific(context.Background(), gen("", errors.New("down")), "q"); ok {
		t.Error("a model error must defer to the heuristic (ok=false)")
	}
	if _, ok := ClassifyGeneralVsSpecific(context.Background(), nil, "q"); ok {
		t.Error("a nil classifier must defer (ok=false)")
	}
}

func TestHardwareFraction(t *testing.T) {
	hits := []Hit{
		{Text: "remove the cover and replace the fuse with a screwdriver"}, // hardware_physical
		{Text: "on the settings menu tap the time field"},                  // instrument_ui
		{Text: "Figure from X, page 2"},                                    // stub → skipped
		{Text: "   "},                                                      // empty → skipped
	}
	if f := hardwareFraction(hits); f != 0.5 {
		t.Errorf("hardwareFraction = %v, want 0.5 (1 of 2 substantive hits)", f)
	}
	if f := hardwareFraction(nil); f != 0 {
		t.Errorf("hardwareFraction(nil) = %v, want 0", f)
	}
}

func TestInstrumentsIn(t *testing.T) {
	// Arbor is the platform prefix (excluded); Ginkgo + Spruce are the discriminating modules.
	got := instrumentsIn("the Arbor Ginkgo flow system and the Spruce module")
	if len(got) != 2 || got[0] != "Ginkgo" || got[1] != "Spruce" {
		t.Errorf("instrumentsIn = %v, want [Ginkgo Spruce]", got)
	}
	if len(instrumentsIn("just some generic prose")) != 0 {
		t.Error("no instruments should be found in generic prose")
	}
	if got := instrumentsIn("the ginkgo won't boot"); len(got) != 1 || got[0] != "Ginkgo" {
		t.Errorf("case-insensitive detection failed: %v", got)
	}
}

func TestNeedsClarification(t *testing.T) {
	ginkgo := Hit{Title: "Arbor Ginkgo Operating Manual"}
	spruce := Hit{Title: "Arbor Spruce Operating Manual"}

	// An Arbor-flow ambiguity offers the WHOLE canonical line (Aspen/Spruce/Ginkgo/Vine), not just the retrieved subset.
	if need, insts := NeedsClarification("why won't it boot", []Hit{ginkgo, spruce}); !need ||
		!slices.Equal(insts, []string{"Aspen", "Spruce", "Ginkgo", "Vine"}) {
		t.Errorf("should offer the full Arbor flow line, got need=%v insts=%v", need, insts)
	}
	// A partial/cross-product retrieval (Ginkgo + Maple) still resolves to the Arbor line — no Maple noise.
	maple := Hit{Title: "Maple qPCR System Manual"}
	if _, insts := NeedsClarification("how do I change the clock", []Hit{ginkgo, maple}); !slices.Equal(insts, arborFlow) {
		t.Errorf("Arbor + Maple should offer the Arbor line only, got %v", insts)
	}
	// A purely non-Arbor ambiguity keeps its own instruments (no forced Arbor line).
	bio := Hit{Title: "Bioanalyzer 2100 Manual"}
	if _, insts := NeedsClarification("data file formats", []Hit{maple, bio}); len(insts) != 2 {
		t.Errorf("non-Arbor ambiguity should keep its instruments, got %v", insts)
	}
	if need, _ := NeedsClarification("why won't the Ginkgo boot", []Hit{ginkgo, spruce}); need {
		t.Error("must NOT clarify when the user already named the instrument")
	}
	if need, _ := NeedsClarification("why won't it boot", []Hit{ginkgo, ginkgo}); need {
		t.Error("must NOT clarify when retrieval is unambiguous (one instrument)")
	}
	if need, _ := NeedsClarification("what is the policy", []Hit{{Title: "Quality Manual"}}); need {
		t.Error("must NOT clarify with no instrument signal at all")
	}
}

// The shared-platform gate (spike_19): suppress the clarify only when the substantive hits are all shared
// Windows/UI surfaces (no mechanical content). Both sides tested.
func TestSharedPlatformSuppression(t *testing.T) {
	// Shared UI procedure (clock via the settings menu) across two Arbor instruments, no instrument named →
	// the answer is uniform, so it must NOT clarify.
	uiGinkgo := Hit{Title: "Arbor Ginkgo Operating Manual", Text: "on the settings menu, tap the time field on the touchscreen"}
	uiSpruce := Hit{Title: "Arbor Spruce Operating Manual", Text: "open the settings menu and set the clock on the home screen"}
	if need, _ := NeedsClarification("how do I change the time", []Hit{uiGinkgo, uiSpruce}); need {
		t.Error("shared-UI procedure across instruments must NOT clarify")
	}

	// A windows_os procedure is shared too.
	winGinkgo := Hit{Title: "Arbor Ginkgo Operating Manual", Text: "open the control panel to set the date"}
	winSpruce := Hit{Title: "Arbor Spruce Operating Manual", Text: "in the control panel, adjust the clock"}
	if need, _ := NeedsClarification("set the date", []Hit{winGinkgo, winSpruce}); need {
		t.Error("shared windows_os procedure must NOT clarify")
	}

	// Mechanical procedure differs per instrument → MUST clarify (offering the Arbor line).
	hwGinkgo := Hit{Title: "Arbor Ginkgo Operating Manual", Text: "remove the cover and replace the fuse with a screwdriver"}
	hwSpruce := Hit{Title: "Arbor Spruce Operating Manual", Text: "disconnect the cable, then unplug the pump manifold"}
	if need, insts := NeedsClarification("replace the fuse", []Hit{hwGinkgo, hwSpruce}); !need || !slices.Equal(insts, arborFlow) {
		t.Errorf("mechanical procedure must clarify, got need=%v insts=%v", need, insts)
	}

	// ANY mechanical content in the set → clarify (conservative: never suppress a mixed set).
	if need, _ := NeedsClarification("how do I change the time", []Hit{uiGinkgo, hwSpruce}); !need {
		t.Error("a set containing mechanical content must clarify, not be suppressed")
	}

	// Figure-caption stubs are not procedure evidence → no substantive hits → clarify (unchanged behavior).
	figGinkgo := Hit{Title: "Arbor Ginkgo Operating Manual", Text: "Figure from Arbor Ginkgo Operating Manual page 3"}
	figSpruce := Hit{Title: "Arbor Spruce Operating Manual", Text: "Figure from Arbor Spruce Operating Manual page 5"}
	if need, _ := NeedsClarification("why won't it boot", []Hit{figGinkgo, figSpruce}); !need {
		t.Error("figure-stub-only hits carry no shared-platform evidence → must clarify")
	}

	// CROSS-PLATFORM (audit 1.1): a purely off-platform UI ambiguity — Maple (qPCR) + Bioanalyzer (Agilent)
	// share no Windows/UI layer — must NOT be suppressed, even though both are UI with zero hardware content.
	mxUI := Hit{Title: "Maple qPCR System Manual", Text: "open the settings menu on the touchscreen to set the clock"}
	bioUI := Hit{Title: "Bioanalyzer 2100 Manual", Text: "in the settings menu, change the region on the home screen"}
	if need, insts := NeedsClarification("set the clock", []Hit{mxUI, bioUI}); !need || len(insts) != 2 {
		t.Errorf("off-platform UI ambiguity (Maple+Bioanalyzer) must clarify, got need=%v insts=%v", need, insts)
	}

	// MAJORITY (audit 1.3): a UI PLURALITY that is not a strict majority (2 UI + 1 spec + 1 cli = 50% UI) is weak
	// evidence and must NOT be suppressed, even on the Arbor flow with zero hardware.
	uiA := Hit{Title: "Arbor Aspen Operating Manual", Text: "open the settings menu and tap the time field"}
	uiG := Hit{Title: "Arbor Ginkgo Operating Manual", Text: "on the home screen, tap settings then set the clock"}
	specS := Hit{Title: "Arbor Spruce Operating Manual", Text: "part number PA-400, catalog no OC-400, rating: 25A"}
	cliV := Hit{Title: "Arbor Vine Operating Manual", Text: "run the command w32tm /resync from the command prompt"}
	if need, _ := NeedsClarification("how do I sync the time", []Hit{uiA, uiG, specS, cliV}); !need {
		t.Error("a UI plurality at 50% (not a strict majority) must NOT be suppressed — must clarify")
	}

	// PROTOCOL/SCIENCE (audit 1.2): instrument-specific application science reads as instrument_ui (0 hardware,
	// no affirmative-UI markers — surface can't distinguish it), so a molecular-science mention must block the
	// suppression and clarify. Both hits are otherwise UI-shaped ("settings menu").
	sciG := Hit{Title: "Arbor Ginkgo Operating Manual", Text: "on the settings menu, recommended transfection parameters for primary T cells"}
	sciS := Hit{Title: "Arbor Spruce Operating Manual", Text: "settings menu: processing assembly selection and cell viability for CD34 cells"}
	if need, _ := NeedsClarification("what parameters should I use for T cells", []Hit{sciG, sciS}); !need {
		t.Error("application-science/protocol content is instrument-specific → must clarify, not suppress")
	}
}

func TestClarifyQuestions(t *testing.T) {
	proc := clarifyQuestions("procedural", "it won't boot after the upgrade", []string{"Ginkgo", "Spruce"})
	if len(proc) < 2 || !strings.Contains(proc[0], "Ginkgo") || !strings.Contains(proc[0], "Spruce") {
		t.Errorf("a procedural FAULT clarify should offer instruments + fault questions, got %v", proc)
	}
	if doc := clarifyQuestions("document_qa", "it won't boot", []string{"Ginkgo", "Spruce"}); len(doc) != 1 {
		t.Errorf("document_qa clarify should ask only the instrument question, got %v", doc)
	}
}

// REGRESSION: the fault prompts were added to EVERY procedural clarify, so the subject of the question was
// never consulted. A technique question was answered with "Which instrument is this?" and then asked about
// error codes, a blank display and a recent CMOS swap — none of it answerable about a protocol.
func TestANonFaultClarifyAsksOnlyTheInstrument(t *testing.T) {
	for _, query := range []string{
		"how can i avoid sample displacement when doing high energy protocols",
		"what parameters should I use for T cells",
		"which buffer should I use for a large volume run",
	} {
		got := clarifyQuestions("procedural", query, []string{"Ginkgo", "Spruce"})
		if len(got) != 1 {
			t.Errorf("%q got %d questions, want just the instrument one:\n  %v", query, len(got), got)
		}
	}
}

// ...and a fault question still gets them, because there the prompts are the useful part.
func TestAFaultClarifyStillGetsTheDiagnosticPrompts(t *testing.T) {
	for _, query := range []string{
		"why won't it boot?",
		"the screen is blank",
		"i'm getting an error code on startup",
		"there's an alarm and the relay is clicking",
	} {
		got := clarifyQuestions("procedural", query, []string{"Ginkgo", "Spruce"})
		if len(got) != 4 {
			t.Errorf("%q got %d questions, want the instrument + 3 fault prompts:\n  %v", query, len(got), got)
		}
	}
}

// End-to-end: a procedural, instrument-ambiguous query returns a Clarify result WITHOUT generating; the same
// query with the instrument named proceeds (no clarify).
func TestAnswer_ClarifyGate(t *testing.T) {
	vec := []float64{1, 0, 0}
	// Realistic boot-fault chunks carry hardware content (spike_19: "won't boot" retrieval is ~60%
	// hardware_physical), so the shared-platform gate does NOT suppress the clarify — a genuine fault still asks.
	store := &Store{Rows: []Hit{
		{ID: "g", Source: "document", Title: "Arbor Ginkgo Operating Manual", Text: "Ginkgo won't boot: power cycle the unit and check the fuse on the chassis", Vector: vec},
		{ID: "s", Source: "document", Title: "Arbor Spruce Operating Manual", Text: "Spruce won't boot: reseat the HV cable and inspect the fuse", Vector: vec},
	}}
	bm25 := NewBM25(store.Rows)
	emb := fakeEmb{v: vec}
	gen := fakeGen{out: "SHOULD NOT BE USED"}
	ctx := context.Background()

	res, err := Answer(ctx, store, bm25, emb, gen, "why won't it boot", 2, QueryMode{Clarifiable: true, PromptStyle: "procedural"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Clarify {
		t.Fatalf("expected a Clarify result, got %+v", res)
	}
	if len(res.ClarifyQuestions) == 0 {
		t.Error("clarify result must carry questions")
	}
	if res.Answer == "SHOULD NOT BE USED" {
		t.Error("generation must be SKIPPED when clarifying")
	}

	res2, err := Answer(ctx, store, bm25, emb, gen, "why won't the Ginkgo boot", 2, QueryMode{Clarifiable: true, PromptStyle: "procedural"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Clarify {
		t.Error("must NOT clarify when the instrument is named — proceed to answer")
	}
}

// The LLM clarify classifier (spike_21): a GENERAL classification on a low-hardware would-clarify question
// rescues it from the clarify; a SPECIFIC one keeps it; and high hardware blocks the override entirely (a
// mechanical fault is never un-clarified, even if the classifier says GENERAL).
func TestAnswer_ClarifyClassifierRescue(t *testing.T) {
	vec := []float64{1, 0, 0}
	emb := fakeEmb{v: vec}
	gen := fakeGen{out: "for transfection, cool the sample and lower the well volume"}
	ctx := context.Background()
	base := QueryMode{Clarifiable: true, PromptStyle: "procedural"}

	// low-hardware, multi-instrument, science content → the heuristic would clarify (science exclusion fires)
	lowHW := &Store{Rows: []Hit{
		{ID: "g", Source: "document", Title: "Arbor Ginkgo Operating Manual", Text: "transfection technique guidance for the sample", Vector: vec},
		{ID: "s", Source: "document", Title: "Arbor Spruce Operating Manual", Text: "transfection technique guidance for the sample", Vector: vec},
	}}
	bmLow := NewBM25(lowHW.Rows)

	// GENERAL → rescued (no clarify)
	mG := base
	mG.ClarifyClassifier = func(context.Context, string) (bool, bool) { return true, true }
	if res, err := Answer(ctx, lowHW, bmLow, emb, gen, "how do you avoid sample displacement", 2, mG); err != nil {
		t.Fatal(err)
	} else if res.Clarify {
		t.Error("a GENERAL classification on a low-hardware question must rescue it, not clarify")
	}

	// SPECIFIC → clarify stands
	mS := base
	mS.ClarifyClassifier = func(context.Context, string) (bool, bool) { return false, true }
	if res, _ := Answer(ctx, lowHW, bmLow, emb, gen, "how do you avoid sample displacement", 2, mS); !res.Clarify {
		t.Error("a SPECIFIC classification must keep the clarify")
	}

	// high-hardware fault: the override is BLOCKED even though the classifier says GENERAL (fault safety)
	hw := &Store{Rows: []Hit{
		{ID: "g", Source: "document", Title: "Arbor Ginkgo Operating Manual", Text: "remove the cover and replace the fuse with a screwdriver", Vector: vec},
		{ID: "s", Source: "document", Title: "Arbor Spruce Operating Manual", Text: "disconnect the cable and unplug the pump manifold", Vector: vec},
	}}
	mH := base
	mH.ClarifyClassifier = func(context.Context, string) (bool, bool) { return true, true }
	if res, _ := Answer(ctx, hw, NewBM25(hw.Rows), emb, gen, "how do I fix it", 2, mH); !res.Clarify {
		t.Error("high hardware must clarify regardless of the classifier (never un-clarify a mechanical fault)")
	}
}

func TestPortfolioClarifySuppression(t *testing.T) {
	ginkgo := Hit{Title: "Arbor Ginkgo Flow Electroporation System Operating Manual", Text: "Ginkgo instrument details"}
	spruce := Hit{Title: "Arbor Spruce Flow Electroporation System Operating Manual", Text: "Spruce instrument details"}
	hits := []Hit{ginkgo, spruce}

	portfolioQueries := []string{
		"What four instruments comprise Acme's Arbor flow electroporation line?",
		"What is cell electroporation and how does Acme physical transfection work?",
		"What is the technical difference between static and flow electroporation in Acme instruments?",
		"What types of Processing Assemblies and consumables does Acme offer?",
		"Can an OC-400 processing assembly be connected to the fluidics pump for continuous flow electroporation?",
		"Does Acme make clinical-grade electroporation instruments?",
	}

	for _, q := range portfolioQueries {
		need, insts, suppressed := clarifyDecision(q, hits)
		if need {
			t.Errorf("clarifyDecision(%q) need=true, want false (suppressed)", q)
		}
		if !suppressed {
			t.Errorf("clarifyDecision(%q) suppressed=false, want true", q)
		}
		if !slices.Equal(insts, arborFlow) {
			t.Errorf("clarifyDecision(%q) insts=%v, want arborFlow", q, insts)
		}
	}
}

func TestHardwareFaultClarificationPreserved(t *testing.T) {
	ginkgo := Hit{Title: "Arbor Ginkgo Flow Electroporation System Operating Manual", Text: "Ginkgo instrument details"}
	spruce := Hit{Title: "Arbor Spruce Flow Electroporation System Operating Manual", Text: "Spruce instrument details"}
	hits := []Hit{ginkgo, spruce}

	faultQueries := []string{
		"We are seeing an E-402 arc warning during a run. What should we check?",
		"The instrument won't boot and the screen is blank.",
		"There is a fluid leak near the pump module.",
		"The high voltage alarm keeps beeping.",
	}

	for _, q := range faultQueries {
		need, insts, suppressed := clarifyDecision(q, hits)
		if !need {
			t.Errorf("clarifyDecision(%q) need=false, want true (must clarify hardware faults)", q)
		}
		if suppressed {
			t.Errorf("clarifyDecision(%q) suppressed=true, want false", q)
		}
		if !slices.Equal(insts, arborFlow) {
			t.Errorf("clarifyDecision(%q) insts=%v, want arborFlow", q, insts)
		}
	}
}

// faultSymptom decides whether the diagnostic follow-ups are worth asking. It must catch a malfunction
// described by NEGATION — "won't power on" carries none of the fault NOUNS hasHardwareFaultMarker looks for,
// and lost its prompts when the gate keyed off that predicate alone.
func TestFaultSymptomCatchesNegatedMalfunctions(t *testing.T) {
	for _, fault := range []string{
		"the instrument won't power on",
		"it wont boot",
		"the screen doesn't come on",
		"it does not respond after the upgrade",
		"no display after a cold boot",
		"the unit is dead",
		"the software freezes on the home screen",
		"it's stuck at the login screen",
		"i'm getting an error code",
		"there's an alarm and the relay is clicking",
	} {
		if !faultSymptom(fault) {
			t.Errorf("not recognised as a malfunction: %q", fault)
		}
	}
}

// ...and must NOT fire on a technique or parameter question, which is the defect being fixed.
func TestFaultSymptomIgnoresTechniqueQuestions(t *testing.T) {
	for _, technique := range []string{
		"how can i avoid sample displacement when doing high energy protocols",
		"what parameters should I use for T cells",
		"which buffer should I use for a large volume run",
		"how do I load a processing assembly",
		"what is the maximum sample volume",
		// The gap between the negation and the verb is BOUNDED. Unbounded, these match "no … start" and
		// "not … run" across a whole clause and a documentation question is treated as a malfunction.
		"there is no mention of a torque value in the manual, how do I start the calibration",
		"the note does not say which buffer to use, so how should I run a large volume protocol",
	} {
		if faultSymptom(technique) {
			t.Errorf("a technique question was treated as a malfunction: %q", technique)
		}
	}
}

// REGRESSION: an email draft went out with NO images at all. The attach path asked hits[0] for the topic
// document's figures, and on an email request hits[0] is almost always a Salesforce CASE — an email
// restates the customer's problem, which is what a case record is. Cases own no figure chunks, so the
// lookup found none and every draft shipped imageless.
//
// The procedural path already carried and fixed this ("images disappeared"); the email path did not.
func TestEmailAttachFiguresSkipsPastCasesToTheManual(t *testing.T) {
	// The case is the CLOSEST hit and the manual is second — the production shape, since an email request
	// restates the customer's problem and that is what a case record holds.
	vec := []float64{1, 0, 0}
	near := []float64{0.90, 0.436, 0}
	store := &Store{Rows: []Hit{
		{ID: "sfcase:00071234#0", DocID: "sfcase:00071234", Source: "salesforce", Title: "Case 00071234",
			Text: "Customer reports the bench rig will not start after a cell swap.", Vector: vec},
		{ID: "doc:bench#0", DocID: "doc:bench", Source: "document", Title: "Bench Procedure",
			Text: "Replacing the cell on the carrier board: release the clip and lift the cell clear.", Vector: near},
		{ID: "doc:bench#fig0", DocID: "doc:bench", Source: "document.figure", Title: "Bench Procedure",
			Image: "clip.jpg", Text: "the retaining clip released, cell lifted clear", Vector: near},
	}}
	mode := QueryMode{Scope: "", BypassGrounding: true, AttachFigures: true}
	emb := &scriptedEmbedder{vecs: map[string][]float64{"draft an email about the cell swap": vec}}
	_, hits, _, err := RetrieveContext(context.Background(), store, NewBM25(store.Rows), emb,
		"draft an email about the cell swap", 5, mode)
	if err != nil {
		t.Fatal(err)
	}
	// The premise has to hold or the test proves nothing: if the manual ever ranks first, the un-fixed code
	// passes too and this silently stops guarding anything.
	if len(hits) == 0 || !strings.HasPrefix(hits[0].DocID, "sfcase:") {
		t.Fatalf("premise broken — hits[0] is not a case, so the skip is not being exercised: %+v", hits)
	}
	figs := 0
	for _, h := range hits {
		if h.Source == "document.figure" {
			figs++
		}
	}
	if figs == 0 {
		t.Errorf("no figure was attached: the case ranked first and was asked for figures it cannot own.\n  hits: %d", len(hits))
	}
}

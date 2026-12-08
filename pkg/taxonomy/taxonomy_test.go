package taxonomy

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

// ---------------------------------------------------------------------------
// Parity — the committed literals this package replaces. These are the EXACT
// values that shipped in pkg/rag/clarify.go and pkg/gorag/schematics.go before
// the migration. They are frozen here on purpose: the whole risk of reading the
// taxonomy from data instead of Go source is that a list silently changes shape,
// and a golden copy is the only thing that catches it.
// ---------------------------------------------------------------------------

var legacyDiscriminating = []string{"Ginkgo", "Spruce", "Vine", "Aspen", "Dogwood", "Maple", "Bioanalyzer"}
var legacyArborFlow = []string{"Aspen", "Spruce", "Ginkgo", "Vine"}

const legacyInstrumentRe = `(?i)\b(aspen|ginkgo|spruce|vine)\b`

func TestParityWithRetiredLiterals(t *testing.T) {
	if got := Default.InstrumentNames(); !equal(got, legacyDiscriminating) {
		t.Errorf("InstrumentNames() = %v, want the retired discriminatingInstruments %v", got, legacyDiscriminating)
	}
	if got := Default.FlowLineNames(); !equal(got, legacyArborFlow) {
		t.Errorf("FlowLineNames() = %v, want the retired arborFlow %v", got, legacyArborFlow)
	}
	built := `(?i)\b(` + strings.Join(Default.FlowLineAliases(), "|") + `)\b`
	if built != legacyInstrumentRe {
		t.Errorf("regex built from the taxonomy = %q, want the retired %q", built, legacyInstrumentRe)
	}
}

// The generic figure, kind, label and aliases of every part must still be exactly what the retired
// registry shipped. A question that names no instrument must show the same picture it showed yesterday —
// the migration's promise is that it ADDS instrument-scoped figures, never that it changes the default.
func TestGenericFiguresMatchTheFrozenRegistry(t *testing.T) {
	if len(legacyRegistry) != len(Default.Parts()) {
		t.Errorf("taxonomy has %d parts, the frozen registry had %d", len(Default.Parts()), len(legacyRegistry))
	}
	for _, row := range legacyRegistry {
		p, ok := byName(Default, row.part)
		if !ok {
			t.Errorf("part %q is absent from the taxonomy", row.part)
			continue
		}
		if !equal(p.Aliases, row.aliases) {
			t.Errorf("part %q aliases = %v, frozen registry had %v", row.part, p.Aliases, row.aliases)
		}
		f, ok := Default.FigureFor(p.ID, "")
		if !ok {
			t.Errorf("part %q has no generic figure", p.ID)
			continue
		}
		if f.Image != row.image || f.Kind != row.kind {
			t.Errorf("part %q generic figure = (%q,%q), frozen registry had (%q,%q)",
				p.ID, f.Image, f.Kind, row.image, row.kind)
		}
	}
	// Every alias the old registry answered, the new one must still answer with the same part.
	for _, row := range legacyRegistry {
		for _, a := range row.aliases {
			got, ok := Default.PartByAlias("how do I replace the " + a)
			if !ok {
				t.Errorf("alias %q (%q) now matches nothing", a, row.part)
				continue
			}
			// Longest-match is a deliberate CHANGE: "pump key" used to select Pump Assembly via the
			// shorter "pump". The new answer must still be a part whose alias actually appears.
			if got.Name != row.part && !containsAlias(got.Aliases, a) {
				t.Errorf("alias %q was %q, now resolves to %q", a, row.part, got.Name)
			}
		}
	}
}

func byName(r *Registry, name string) (Part, bool) {
	for _, p := range r.Parts() {
		if p.Name == name {
			return p, true
		}
	}
	return Part{}, false
}

// ---------------------------------------------------------------------------
// The invariants a broken taxonomy would violate. These run against the EMBEDDED
// data, so a bad edit to a JSON file fails the suite rather than the gateway.
// ---------------------------------------------------------------------------

func TestEmbeddedDataIsValid(t *testing.T) {
	r := Default
	if len(r.Instruments()) == 0 || len(r.Parts()) == 0 || len(r.Figures()) == 0 {
		t.Fatal("embedded taxonomy is empty")
	}
	for _, p := range r.Parts() {
		f, ok := r.FigureFor(p.ID, "")
		if !ok || f.Image == "" {
			t.Errorf("part %q resolves to no generic figure", p.ID)
		}
		// Every part must be reachable by at least one of its own aliases, or nothing can ever select it.
		for _, a := range p.Aliases {
			got, ok := r.PartByAlias("please replace the " + a + " now")
			if !ok {
				t.Errorf("part %q alias %q matches nothing", p.ID, a)
			} else if got.ID != p.ID {
				// A longer alias of ANOTHER part legitimately wins only if it contains this one.
				if !strings.Contains(a, got.Aliases[0]) && !containsAlias(got.Aliases, a) {
					t.Errorf("alias %q of %q resolved to %q", a, p.ID, got.ID)
				}
			}
		}
	}
	// Every instrument-scoped figure names an instrument that exists, and no part claims two figures for
	// the same instrument (which one would win would be file order, i.e. an accident).
	seen := map[string]bool{}
	for _, f := range r.Figures() {
		key := f.PartID + "\x00" + f.InstrumentID
		if seen[key] {
			t.Errorf("part %q has two figures for instrument %q", f.PartID, f.InstrumentID)
		}
		seen[key] = true
	}
}

func containsAlias(as []string, want string) bool {
	for _, a := range as {
		if strings.Contains(a, want) {
			return true
		}
	}
	return false
}

// The defect that motivated part_figures: a scoped question must never be answered with another
// instrument's photograph, and must never be answered with nothing.
func TestFigureForNeverCrossesInstruments(t *testing.T) {
	r := Default
	for _, p := range r.Parts() {
		generic, _ := r.FigureFor(p.ID, "")
		for _, in := range r.Instruments() {
			f, ok := r.FigureFor(p.ID, in.ID)
			if !ok {
				t.Errorf("part %q on %q resolved to nothing", p.ID, in.ID)
				continue
			}
			if f.InstrumentID != "" && f.InstrumentID != in.ID {
				t.Errorf("part %q on %q returned %q's figure %q", p.ID, in.ID, f.InstrumentID, f.Image)
			}
			if f.InstrumentID == "" && f.Image != generic.Image {
				t.Errorf("part %q on %q fell back to a non-generic figure %q", p.ID, in.ID, f.Image)
			}
		}
	}
	// The measured case, pinned: the Vine must not be shown the Aspen manual's power supply.
	aspen, _ := r.FigureFor("backup-power-supply", "aspen")
	vine, _ := r.FigureFor("backup-power-supply", "vine")
	if aspen.Image == vine.Image {
		t.Error("the Aspen and Vine backup power supply resolve to the same photograph — the bug is back")
	}
	// An instrument with no scoped figure gets the generic one, NOT the Aspen one by accident of order.
	ginkgo, _ := r.FigureFor("backup-power-supply", "ginkgo")
	if ginkgo.InstrumentID != "" {
		t.Errorf("ginkgo has no backup-power-supply figure of its own; got %q", ginkgo.InstrumentID)
	}
}

// ---------------------------------------------------------------------------
// Alias matching. The registry used to return the FIRST alias match in
// alphabetical order, so "pump key" selected Pump Assembly.
// ---------------------------------------------------------------------------

func TestPartByAliasPrefersTheLongestMatch(t *testing.T) {
	cases := map[string]string{
		"how do I replace the pump key":           "Pump Key",
		"the pump key microswitch keeps sticking": "Pump Key Microswitch",
		"how do I replace the pump":               "Pump Assembly",
		"steps to swap the pump assembly":         "Pump Assembly",
		"change the CMOS battery":                 "CMOS Battery",
		"replace the cmos on the SBC":             "CMOS Battery",
		"recalibrate the current sensor":          "Current Sensor",
		"the cl-2 processing assembly is stuck":   "CL-2 Processing Assembly",
	}
	for q, want := range cases {
		got, ok := Default.PartByAlias(q)
		if !ok || got.Name != want {
			t.Errorf("PartByAlias(%q) = (%q, %v), want %q", q, got.Name, ok, want)
		}
	}
	for _, q := range []string{"", "how do I make a pumpkin pie", "what is the current draw", "   ", "\n\t"} {
		if got, ok := Default.PartByAlias(q); ok {
			t.Errorf("PartByAlias(%q) should miss, got %q", q, got.Name)
		}
	}
}

func TestInstrumentsNamedIn(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"how do I set the clock on the Ginkgo", []string{"ginkgo"}},
		{"the Spruce and the Vine both fail", []string{"spruce", "vine"}},
		{"", nil},
		{"no instrument here at all", nil},
		{"aspenx is not an instrument", nil},               // whole-word boundary
		{"see MAN_60043_ASPEN_2nd_Gen", []string{"aspen"}}, // '_' is a separator: filename-shaped titles still match
		{"GINKGO Ginkgo ginkgo", []string{"ginkgo"}},       // case-insensitive, distinct
	}
	for _, c := range cases {
		got := Default.InstrumentsNamedIn(c.text)
		if len(got) != len(c.want) {
			t.Errorf("InstrumentsNamedIn(%q) = %v, want %v", c.text, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("InstrumentsNamedIn(%q) = %v, want %v", c.text, got, c.want)
				break
			}
		}
	}
	// Canonical ORDER, not mention order: the clarify gate offers these to an engineer.
	if got := Default.InstrumentsNamedIn("first the Vine, then the Ginkgo"); len(got) != 2 || got[0] != "ginkgo" || got[1] != "vine" {
		t.Errorf("want canonical order [ginkgo vine], got %v", got)
	}
}

func TestSoleInstrumentIn(t *testing.T) {
	if in, ok := Default.SoleInstrumentIn("clock on the ginkgo"); !ok || in.Name != "Ginkgo" {
		t.Errorf("want Ginkgo, got %+v %v", in, ok)
	}
	for _, text := range []string{"", "the spruce and the vine", "nothing named"} {
		if in, ok := Default.SoleInstrumentIn(text); ok {
			t.Errorf("SoleInstrumentIn(%q) should be false, got %q", text, in.Name)
		}
	}
}

// ---------------------------------------------------------------------------
// Validation. New() must REFUSE malformed data — a registry that loads a broken
// taxonomy is worse than one that fails to load, because the failure is silent.
// ---------------------------------------------------------------------------

const okInstruments = `{"families":[{"id":"f","name":"F","members":["a"]}],
  "instruments":[{"id":"a","name":"A","family":"f","flow_line":true,"aliases":["a"]}]}`
const okParts = `[{"id":"p","name":"P","aliases":["p"]}]`
const okFigures = `[{"part_id":"p","instrument_id":"","image":"i.jpg","kind":"photo","evidence":"curated"}]`

func TestNewRejectsBrokenTaxonomies(t *testing.T) {
	cases := []struct{ name, inst, parts, figs string }{
		{"dangling family member", `{"families":[{"id":"f","name":"F","members":["ghost"]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":["a"]}]}`, okParts, okFigures},
		{"instrument not listed by its family", `{"families":[{"id":"f","name":"F","members":[]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":["a"]}]}`, okParts, okFigures},
		{"instrument in a missing family", `{"families":[{"id":"f","name":"F","members":["a"]}],"instruments":[{"id":"a","name":"A","family":"nope","aliases":["a"]}]}`, okParts, okFigures},
		{"family claims another family's instrument", `{"families":[{"id":"f","name":"F","members":["a"]},{"id":"g","name":"G","members":["a"]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":["a"]}]}`, okParts, okFigures},
		{"duplicate instrument id", `{"families":[{"id":"f","name":"F","members":["a"]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":["a"]},{"id":"a","name":"B","family":"f","aliases":["b"]}]}`, okParts, okFigures},
		{"instrument alias collision", `{"families":[{"id":"f","name":"F","members":["a","b"]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":["x"]},{"id":"b","name":"B","family":"f","aliases":["x"]}]}`, okParts, okFigures},
		{"instrument with no aliases", `{"families":[{"id":"f","name":"F","members":["a"]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":[]}]}`, okParts, okFigures},
		{"uppercase instrument alias", `{"families":[{"id":"f","name":"F","members":["a"]}],"instruments":[{"id":"a","name":"A","family":"f","aliases":["A"]}]}`, okParts, okFigures},
		{"duplicate part id", okInstruments, `[{"id":"p","name":"P","aliases":["p"]},{"id":"p","name":"Q","aliases":["q"]}]`, okFigures},
		{"part alias collision", okInstruments, `[{"id":"p","name":"P","aliases":["x"]},{"id":"q","name":"Q","aliases":["x"]}]`, `[{"part_id":"p","image":"a.jpg","kind":"photo","evidence":"curated"},{"part_id":"q","image":"b.jpg","kind":"photo","evidence":"curated"}]`},
		{"part with no aliases", okInstruments, `[{"id":"p","name":"P","aliases":[]}]`, okFigures},
		{"empty part id", okInstruments, `[{"id":"","name":"P","aliases":["p"]}]`, okFigures},
		{"figure for a missing part", okInstruments, okParts, `[{"part_id":"ghost","image":"i.jpg","kind":"photo","evidence":"curated"}]`},
		{"figure for a missing instrument", okInstruments, okParts, `[{"part_id":"p","instrument_id":"ghost","image":"i.jpg","kind":"photo","evidence":"curated"}]`},
		{"figure with no image", okInstruments, okParts, `[{"part_id":"p","image":"  ","kind":"photo","evidence":"curated"}]`},
		{"figure with a bad kind", okInstruments, okParts, `[{"part_id":"p","image":"i.jpg","kind":"sketch","evidence":"curated"}]`},
		{"figure with a bad evidence", okInstruments, okParts, `[{"part_id":"p","image":"i.jpg","kind":"photo","evidence":"vibes"}]`},
		{"two parts claiming one image", okInstruments, `[{"id":"p","name":"P","aliases":["p"]},{"id":"q","name":"Q","aliases":["q"]}]`, `[{"part_id":"p","image":"same.jpg","kind":"photo","evidence":"curated"},{"part_id":"q","image":"same.jpg","kind":"photo","evidence":"curated"}]`},
		{"part with no figure", okInstruments, `[{"id":"p","name":"P","aliases":["p"]},{"id":"q","name":"Q","aliases":["q"]}]`, okFigures},
		{"part with only a scoped figure", okInstruments, okParts, `[{"part_id":"p","instrument_id":"a","image":"i.jpg","kind":"photo","evidence":"document_provenance"}]`},
		{"malformed instruments json", `{`, okParts, okFigures},
		{"malformed parts json", okInstruments, `[[[`, okFigures},
		{"malformed figures json", okInstruments, okParts, `nope`},
		{"empty everything", `{}`, `[]`, `[]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := New([]byte(c.inst), []byte(c.parts), []byte(c.figs)); err == nil {
				t.Error("New accepted a broken taxonomy")
			}
		})
	}
	// ...and the control: a minimal VALID taxonomy must load, or the cases above prove nothing.
	if _, err := New([]byte(okInstruments), []byte(okParts), []byte(okFigures)); err != nil {
		t.Fatalf("the minimal valid taxonomy was rejected: %v", err)
	}
}

// Accessors must hand out copies: a caller that sorts or truncates the returned slice must not corrupt the
// shared registry every other request reads.
func TestAccessorsDoNotAliasInternalState(t *testing.T) {
	a := Default.Instruments()
	a[0] = Instrument{ID: "clobbered"}
	if Default.Instruments()[0].ID == "clobbered" {
		t.Error("Instruments() handed out the internal slice")
	}
	p := Default.Parts()
	p[0] = Part{ID: "clobbered"}
	if Default.Parts()[0].ID == "clobbered" {
		t.Error("Parts() handed out the internal slice")
	}
	f := Default.Figures()
	f[0] = Figure{Image: "clobbered"}
	if Default.Figures()[0].Image == "clobbered" {
		t.Error("Figures() handed out the internal slice")
	}
	n := Default.InstrumentNames()
	n[0] = "clobbered"
	if Default.InstrumentNames()[0] == "clobbered" {
		t.Error("InstrumentNames() handed out a shared slice")
	}
}

// The registry is read by every request. It is never written after New, but "never written" is a claim,
// and the race detector is how it is proven.
func TestRegistryIsSafeForConcurrentReaders(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			q := fmt.Sprintf("replace the pump key on the vine (%d)", i)
			for j := 0; j < 50; j++ {
				p, _ := Default.PartByAlias(q)
				_, _ = Default.FigureFor(p.ID, "vine")
				_ = Default.InstrumentsNamedIn(q)
				_ = Default.FlowLineNames()
				_ = Default.PartsOfInstrument("vine")
				_, _ = Default.PartByImage("Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-001-004.jpg")
			}
		}(i)
	}
	wg.Wait()
}

func TestFigureForDegenerateInputs(t *testing.T) {
	for _, c := range []struct{ part, inst string }{
		{"", ""}, {"", "vine"}, {"ghost-part", "vine"}, {"cmos-battery", "ghost"},
	} {
		f, ok := Default.FigureFor(c.part, c.inst)
		if c.part == "cmos-battery" {
			if !ok || f.InstrumentID != "" {
				t.Errorf("a real part with an unknown instrument must fall back to generic, got %+v %v", f, ok)
			}
			continue
		}
		if ok {
			t.Errorf("FigureFor(%q,%q) should miss, got %+v", c.part, c.inst, f)
		}
	}
}

// The JSON files are DATA, and data files rot differently from code: a hand edit that adds a trailing comma
// or duplicates a key is not caught by the compiler.
func TestDataFilesAreWellFormedAndOrdered(t *testing.T) {
	var parts []Part
	raw, err := os.ReadFile("data/parts.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		t.Fatalf("parts.json: %v", err)
	}
	for i := 1; i < len(parts); i++ {
		if parts[i-1].ID >= parts[i].ID {
			t.Errorf("parts.json is not sorted by id: %q then %q", parts[i-1].ID, parts[i].ID)
		}
	}
	for _, p := range parts {
		for i := 1; i < len(p.Aliases); i++ {
			if len(p.Aliases[i-1]) < len(p.Aliases[i]) {
				t.Errorf("part %q aliases are not longest-first: %v", p.ID, p.Aliases)
				break
			}
		}
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

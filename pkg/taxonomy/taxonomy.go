// The instrument/part taxonomy: what Acme hardware exists, and which figure depicts each part.
//
// BUSINESS PURPOSE: this knowledge used to live in five unrelated places — two overlapping slices in
// clarify.go, casing surgery in condense.go, 73 generated rows in gorag/schematics.go, and part labels
// again in the frontend's reticle map — with no ids and nothing keeping them consistent. Adding an
// instrument meant finding all five. It is now authored once, here, as JSON in the repository.
//
// WHY JSON IN GIT AND NOT A DATABASE: we AUTHOR this; nothing derives it. Authored data belongs in version
// control, where a change is a reviewable diff. It is embedded into the binary, so there is no file to ship,
// no migration to run, no seeder to forget, and no rebuild that can delete it. The corpus snapshot gets a
// MIRROR of these rows for offline joins against `chunks` and `doc_tables` (cmd/tables --sync-taxonomy);
// that mirror is derived and disposable, and nothing at runtime reads it.
//
// WHY A FIGURE IS KEYED BY (PART, INSTRUMENT): measured, 8 of the 73 parts are photographed in more than
// one instrument's manual. Storing one image per part meant a Vine backup-power-supply question was answered
// with the Aspen manual's photograph. A figure with no instrument is the GENERIC one — the fallback, and all
// that the 43 parts photographed in model-agnostic repair sheets have.
//
// CRITICALITY: MED — feeds the clarify gate (which instruments a question may be about) and the Canvas
// (which figure an engineer is shown). A wrong row surfaces a wrong schematic mid-repair.
// DEPENDENCIES: none. Leaf package, like pkg/mdtable — pkg/rag and pkg/gorag both import it, so it must
// import neither.
package taxonomy

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The TRACKED taxonomy: a placeholder product line (the Arbor family) that names no real organisation's
// instruments. Which taxonomy a binary serves — this one, or a local overlay — is decided at BUILD time by
// the deployment_local tag (active_neutral.go / active_local.go), never at runtime.

//go:embed data/instruments.json
var neutralInstrumentsJSON []byte

//go:embed data/parts.json
var neutralPartsJSON []byte

//go:embed data/part_figures.json
var neutralPartFiguresJSON []byte

// Kind distinguishes what a figure IS, because it changes what the panel owes the reader: a drawing labels
// its own connectors and pins, a photograph needs a reticle to point at the part.
const (
	KindDrawing = "drawing"
	KindPhoto   = "photo"
)

// Evidence records HOW a row is known. A part photographed in a Vine manual is evidence it is fitted to the
// Vine — not a statement that it is fitted nowhere else. Without the distinction a derived link reads as an
// asserted fact, which is how a photo of an SBC board once survived behind "CMOS battery".
const (
	EvidenceDocument = "document_provenance"
	EvidenceCurated  = "curated"
)

// Family is a product line: Arbor, or the standalone systems.
type Family struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members"` // instrument ids, in the order they are offered to an engineer
}

// Instrument is one model. FlowLine marks the Arbor Flow Electroporation line (Aspen/Spruce/Ginkgo/Vine), which
// shares one Windows UI — Dogwood is an Arbor instrument but runs Dogwood Designer, so it is NOT on that line.
type Instrument struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Family   string   `json:"family"`
	FlowLine bool     `json:"flow_line"`
	Aliases  []string `json:"aliases"` // lowercase
}

// Part is one serviceable component. Aliases are the lowercase terms an engineer actually types.
type Part struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

// Figure is one image depicting a part. InstrumentID == "" means the figure depicts the part generally and
// is the fallback when nothing instrument-specific exists.
type Figure struct {
	PartID       string `json:"part_id"`
	InstrumentID string `json:"instrument_id"`
	Image        string `json:"image"`
	Kind         string `json:"kind"`
	Evidence     string `json:"evidence"`
}

// Registry is the parsed taxonomy. Every field is read-only after New; nothing mutates it, so it is safe to
// share across goroutines without a lock.
type Registry struct {
	families    []Family
	instruments []Instrument
	parts       []Part
	figures     []Figure
	portfolio   string

	byInstrument  map[string]Instrument
	byPart        map[string]Part
	figuresByPart map[string][]Figure
	figureByImage map[string]Figure
	// aliasParts is every part alias, longest first, so "pump key" selects Pump Key rather than Pump
	// Assembly's shorter "pump" alias. Registry order used to decide it, which made the answer depend on
	// alphabetical accident.
	aliasParts []aliasEntry
}

type aliasEntry struct {
	alias  string
	partID string
}

type instrumentFile struct {
	Families    []Family     `json:"families"`
	Instruments []Instrument `json:"instruments"`
	// Portfolio is one AUTHORED sentence describing the product line for routing prompts — which
	// instruments share a UI and which stand alone. It is prose, not structure: what makes two instruments
	// interchangeable for a question is not derivable from the fields above. "{organisation}" stands for the
	// deployment's organisation name (pkg/deployment), so this file never names the organisation.
	Portfolio string `json:"portfolio"`
}

// Default is the embedded taxonomy, parsed once at init. A malformed data file is a build-time mistake that
// must not reach a running gateway, so it panics rather than degrading to an empty registry — an empty one
// would silently disable the clarify gate and the Canvas.
var Default = mustLoad()

func mustLoad() *Registry {
	r, err := New(activeInstrumentsJSON, activePartsJSON, activePartFiguresJSON)
	if err != nil {
		panic("taxonomy: embedded data is invalid: " + err.Error())
	}
	return r
}

// New parses and VALIDATES a taxonomy. Validation is not optional: a dangling family member or a duplicate
// alias is a silent wrong answer, not a cosmetic flaw, so New refuses to build a registry that holds one.
func New(instrumentsData, partsData, figuresData []byte) (*Registry, error) {
	var inst instrumentFile
	if err := json.Unmarshal(instrumentsData, &inst); err != nil {
		return nil, fmt.Errorf("instruments: %w", err)
	}
	r := &Registry{families: inst.Families, instruments: inst.Instruments, portfolio: inst.Portfolio}
	if err := json.Unmarshal(partsData, &r.parts); err != nil {
		return nil, fmt.Errorf("parts: %w", err)
	}
	if err := json.Unmarshal(figuresData, &r.figures); err != nil {
		return nil, fmt.Errorf("part_figures: %w", err)
	}
	if err := r.index(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Registry) index() error {
	// An EMPTY taxonomy is the most dangerous shape of all: it parses, it loads, and it silently disables
	// the clarify gate and the Canvas instead of failing. Refuse it like any other malformed file.
	if len(r.families) == 0 || len(r.instruments) == 0 || len(r.parts) == 0 || len(r.figures) == 0 {
		return fmt.Errorf("taxonomy is empty: %d families, %d instruments, %d parts, %d figures",
			len(r.families), len(r.instruments), len(r.parts), len(r.figures))
	}
	r.byInstrument = make(map[string]Instrument, len(r.instruments))
	families := make(map[string]bool, len(r.families))
	for _, f := range r.families {
		if f.ID == "" || f.Name == "" {
			return fmt.Errorf("family %+v has an empty id or name", f)
		}
		if families[f.ID] {
			return fmt.Errorf("duplicate family id %q", f.ID)
		}
		families[f.ID] = true
	}

	instAlias := map[string]string{}
	for _, in := range r.instruments {
		if in.ID == "" || in.Name == "" {
			return fmt.Errorf("instrument %+v has an empty id or name", in)
		}
		if _, dup := r.byInstrument[in.ID]; dup {
			return fmt.Errorf("duplicate instrument id %q", in.ID)
		}
		if !families[in.Family] {
			return fmt.Errorf("instrument %q names family %q, which does not exist", in.ID, in.Family)
		}
		if len(in.Aliases) == 0 {
			return fmt.Errorf("instrument %q has no aliases, so no query can ever name it", in.ID)
		}
		for _, a := range in.Aliases {
			if a != strings.ToLower(a) || strings.TrimSpace(a) == "" {
				return fmt.Errorf("instrument %q has a non-lowercase or empty alias %q", in.ID, a)
			}
			if prev, dup := instAlias[a]; dup {
				return fmt.Errorf("alias %q is claimed by both %q and %q", a, prev, in.ID)
			}
			instAlias[a] = in.ID
		}
		r.byInstrument[in.ID] = in
	}

	// Every family member must resolve, and every instrument must be listed by its own family: the two
	// directions are written separately in the file, and a taxonomy that disagrees with itself is exactly
	// the drift this package replaces.
	listed := map[string]string{}
	for _, f := range r.families {
		for _, m := range f.Members {
			in, ok := r.byInstrument[m]
			if !ok {
				return fmt.Errorf("family %q lists member %q, which is not an instrument", f.ID, m)
			}
			if in.Family != f.ID {
				return fmt.Errorf("family %q lists %q, but %q belongs to %q", f.ID, m, m, in.Family)
			}
			if prev, dup := listed[m]; dup {
				return fmt.Errorf("instrument %q is listed by both %q and %q", m, prev, f.ID)
			}
			listed[m] = f.ID
		}
	}
	for _, in := range r.instruments {
		if listed[in.ID] == "" {
			return fmt.Errorf("instrument %q is in family %q but that family does not list it", in.ID, in.Family)
		}
	}

	r.byPart = make(map[string]Part, len(r.parts))
	partAlias := map[string]string{}
	for _, p := range r.parts {
		if p.ID == "" || p.Name == "" {
			return fmt.Errorf("part %+v has an empty id or name", p)
		}
		if _, dup := r.byPart[p.ID]; dup {
			return fmt.Errorf("duplicate part id %q", p.ID)
		}
		if len(p.Aliases) == 0 {
			return fmt.Errorf("part %q has no aliases, so no query can ever select it", p.ID)
		}
		for _, a := range p.Aliases {
			if a != strings.ToLower(a) || strings.TrimSpace(a) == "" {
				return fmt.Errorf("part %q has a non-lowercase or empty alias %q", p.ID, a)
			}
			if prev, dup := partAlias[a]; dup {
				return fmt.Errorf("alias %q is claimed by both %q and %q", a, prev, p.ID)
			}
			partAlias[a] = p.ID
			r.aliasParts = append(r.aliasParts, aliasEntry{alias: a, partID: p.ID})
		}
		r.byPart[p.ID] = p
	}
	// Longest alias first; ties broken alphabetically so the order is total and the result deterministic.
	sort.Slice(r.aliasParts, func(i, j int) bool {
		a, b := r.aliasParts[i], r.aliasParts[j]
		if len(a.alias) != len(b.alias) {
			return len(a.alias) > len(b.alias)
		}
		return a.alias < b.alias
	})

	r.figuresByPart = make(map[string][]Figure, len(r.parts))
	r.figureByImage = make(map[string]Figure, len(r.figures))
	images := map[string]string{}
	for _, f := range r.figures {
		if _, ok := r.byPart[f.PartID]; !ok {
			return fmt.Errorf("figure %q names part %q, which does not exist", f.Image, f.PartID)
		}
		if f.InstrumentID != "" {
			if _, ok := r.byInstrument[f.InstrumentID]; !ok {
				return fmt.Errorf("figure %q names instrument %q, which does not exist", f.Image, f.InstrumentID)
			}
		}
		if strings.TrimSpace(f.Image) == "" {
			return fmt.Errorf("part %q has a figure with no image", f.PartID)
		}
		if f.Kind != KindDrawing && f.Kind != KindPhoto {
			return fmt.Errorf("figure %q has invalid kind %q", f.Image, f.Kind)
		}
		if f.Evidence != EvidenceDocument && f.Evidence != EvidenceCurated {
			return fmt.Errorf("figure %q has invalid evidence %q", f.Image, f.Evidence)
		}
		// One image showing two different parts means at least one of them is the wrong picture.
		if prev, dup := images[f.Image]; dup && prev != f.PartID {
			return fmt.Errorf("image %q is claimed by both %q and %q", f.Image, prev, f.PartID)
		}
		images[f.Image] = f.PartID
		r.figureByImage[f.Image] = f
		r.figuresByPart[f.PartID] = append(r.figuresByPart[f.PartID], f)
	}
	for _, p := range r.parts {
		if len(r.figuresByPart[p.ID]) == 0 {
			return fmt.Errorf("part %q has no figure at all", p.ID)
		}
		if !hasGeneric(r.figuresByPart[p.ID]) {
			return fmt.Errorf("part %q has no generic figure, so an unscoped question shows nothing", p.ID)
		}
	}
	return nil
}

func hasGeneric(fs []Figure) bool {
	for _, f := range fs {
		if f.InstrumentID == "" {
			return true
		}
	}
	return false
}

// Families returns every family, in canonical order.
func (r *Registry) Families() []Family { return append([]Family(nil), r.families...) }

// Instruments returns every instrument, in the canonical order: the order they are tested against a query
// and offered to an engineer.
func (r *Registry) Instruments() []Instrument { return append([]Instrument(nil), r.instruments...) }

// InstrumentNames returns the canonical display names, in canonical order.
func (r *Registry) InstrumentNames() []string {
	out := make([]string, 0, len(r.instruments))
	for _, in := range r.instruments {
		out = append(out, in.Name)
	}
	return out
}

// FlowLineNames returns the Arbor Flow Electroporation line — Aspen/Spruce/Ginkgo/Vine — in the family's own order.
// A procedural question touching ANY of them is offered the WHOLE line, because the shared Windows UI means
// the procedure applies to all four; a partial set would mislead the engineer.
// Portfolio returns the authored product-line sentence, with "{organisation}" still to be substituted. It
// may be empty for a registry built in a test; the shipped data must carry one (pkg/rag refuses to start
// without it, because the clarify router's first sentence is this one).
func (r *Registry) Portfolio() string { return r.portfolio }

func (r *Registry) FlowLineNames() []string {
	var out []string
	for _, f := range r.families {
		for _, m := range f.Members {
			if in := r.byInstrument[m]; in.FlowLine {
				out = append(out, in.Name)
			}
		}
	}
	return out
}

// FlowLineAliases returns the flow line's aliases, sorted — the input to condense.go's instrument regex.
func (r *Registry) FlowLineAliases() []string {
	var out []string
	for _, in := range r.instruments {
		if in.FlowLine {
			out = append(out, in.Aliases...)
		}
	}
	sort.Strings(out)
	return out
}

// Instrument resolves an id.
func (r *Registry) Instrument(id string) (Instrument, bool) {
	in, ok := r.byInstrument[id]
	return in, ok
}

// InstrumentByAlias resolves a lowercase alias to its instrument.
func (r *Registry) InstrumentByAlias(alias string) (Instrument, bool) {
	for _, in := range r.instruments {
		for _, a := range in.Aliases {
			if a == alias {
				return in, true
			}
		}
	}
	return Instrument{}, false
}

// Parts returns every part, in id order.
func (r *Registry) Parts() []Part { return append([]Part(nil), r.parts...) }

// Part resolves an id.
func (r *Registry) Part(id string) (Part, bool) {
	p, ok := r.byPart[id]
	return p, ok
}

// Figures returns every figure row, in file order.
func (r *Registry) Figures() []Figure { return append([]Figure(nil), r.figures...) }

// PartByAlias returns the part whose alias the text names, preferring the LONGEST match so "pump key"
// selects Pump Key and not Pump Assembly's shorter "pump". Aliases match as whole words/phrases, so "pump"
// matches "the pump" but not "pumpkin". text is matched case-insensitively.
func (r *Registry) PartByAlias(text string) (Part, bool) {
	low := strings.ToLower(text)
	for _, e := range r.aliasParts {
		if mentionsWord(low, e.alias) {
			return r.byPart[e.partID], true
		}
	}
	return Part{}, false
}

// FigureByImage returns a figure and the part it depicts, by image filename.
func (r *Registry) FigureByImage(image string) (Figure, Part, bool) {
	f, ok := r.figureByImage[image]
	if !ok {
		return Figure{}, Part{}, false
	}
	return f, r.byPart[f.PartID], true
}

// PartByImage returns the part a figure image depicts.
func (r *Registry) PartByImage(image string) (Part, bool) {
	_, p, ok := r.FigureByImage(image)
	return p, ok
}

// FigureFor resolves the figure to show for a part on an instrument: the instrument's own figure when there
// is one, otherwise the generic figure. It never falls back to a DIFFERENT instrument's photograph, and it
// never returns nothing for a part that exists — the two failure modes this table was built to remove.
// instrumentID may be "" (nothing scoped), which resolves straight to the generic figure.
func (r *Registry) FigureFor(partID, instrumentID string) (Figure, bool) {
	fs := r.figuresByPart[partID]
	if instrumentID != "" {
		for _, f := range fs {
			if f.InstrumentID == instrumentID {
				return f, true
			}
		}
	}
	for _, f := range fs {
		if f.InstrumentID == "" {
			return f, true
		}
	}
	return Figure{}, false
}

// InstrumentsNamedIn returns the distinct instruments named in text, in canonical order — the query-scoping
// signal. Aliases match as whole words, so "aspen" does not fire inside "aspenx" or a filename fragment.
func (r *Registry) InstrumentsNamedIn(text string) []string {
	low := strings.ToLower(text)
	var found []string
	for _, in := range r.instruments {
		for _, a := range in.Aliases {
			if mentionsWord(low, a) {
				found = append(found, in.ID)
				break
			}
		}
	}
	return found
}

// InstrumentNamesIn returns the canonical display NAMES of the instruments named in text, in canonical
// order — what the clarify gate offers an engineer when a question is ambiguous.
//
// WHY ONE MATCHER AND NOT TWO: clarify.go used to do its own unbounded strings.Contains here. Measured
// across all 422 distinct corpus titles, word-bounding (with '_' counted as a separator — see isWordByte)
// loses NOTHING, while the unbounded form fires inside a longer token like "aspenx". Two implementations of
// "does this text name an instrument" is the drift this package exists to remove, so there is one.
func (r *Registry) InstrumentNamesIn(text string) []string {
	low := strings.ToLower(text)
	var found []string
	for _, in := range r.instruments {
		for _, a := range in.Aliases {
			if mentionsWord(low, a) {
				found = append(found, in.Name)
				break
			}
		}
	}
	return found
}

// SoleInstrumentIn returns the one instrument named in text, or "" when there are none or MORE than one —
// we must never guess which model an ambiguous context meant.
func (r *Registry) SoleInstrumentIn(text string) (Instrument, bool) {
	found := r.InstrumentsNamedIn(text)
	if len(found) != 1 {
		return Instrument{}, false
	}
	return r.byInstrument[found[0]], true
}

// PartsOfInstrument returns the ids of the parts with a figure attributed to this instrument. It is
// deliberately SPARSE: 43 of the 73 parts are photographed in repair sheets that name no model, and
// inventing those links is the failure this schema exists to prevent.
func (r *Registry) PartsOfInstrument(instrumentID string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range r.figures {
		if f.InstrumentID == instrumentID && !seen[f.PartID] {
			seen[f.PartID] = true
			out = append(out, f.PartID)
		}
	}
	sort.Strings(out)
	return out
}

// mentionsWord reports whether phrase appears in text bounded by non-word bytes (ASCII letters/digits/
// underscore), so a short alias like "pump" matches "the pump" / "pump," but not "pumpkin". Both lowercase.
func mentionsWord(text, phrase string) bool {
	if phrase == "" {
		return false
	}
	for from := 0; from+len(phrase) <= len(text); {
		i := strings.Index(text[from:], phrase)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(phrase)
		if (start == 0 || !isWordByte(text[start-1])) && (end == len(text) || !isWordByte(text[end])) {
			return true
		}
		from = start + 1
	}
	return false
}

// isWordByte deliberately treats '_' as a SEPARATOR, not a word byte. Document titles are derived from
// filenames and 101 of the corpus's 422 distinct titles carry underscores; a title like
// "MAN_60043_ASPEN_2nd_Gen_Operation_Manual" must still be recognised as naming the Aspen, or the clarify gate
// stops seeing that the retrieved hits span instruments. The unbounded strings.Contains this replaced
// matched there, and losing it would be a silent regression in the gate rather than a stricter match.
func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

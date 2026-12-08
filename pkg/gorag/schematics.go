// Business Purpose: decides whether a procedural answer warrants auto-opening the Canvas, and on WHICH
//
//	figure. The decision is made in the gateway (grounded, testable) rather than inferred in the browser,
//	and the part/figure knowledge behind it now lives in pkg/taxonomy rather than in generated Go source
//	here — see that package for why it is authored JSON in Git.
//
// Criticality Level: [MED] — gates an auto-opening UI panel; a wrong entry surfaces a wrong schematic, a
//
//	missing one just shows no canvas (missing beats wrong).
//
// Interconnections & Dependencies: pkg/taxonomy (parts, aliases, figures); figure filenames must exist in
//
//	the ingested corpus, and reticle regions, where curated, live in apps/web/src/figureRegions.ts.
//	Consumed by runtime.go (canvasForAnswer). Software UI screens are deliberately EXCLUDED — a schematic
//	is a physical part, not an interactive settings screen (the Ginkgo clock/Time tile has reticles for the
//	click-to-zoom lightbox but is NOT a schematic, so a "change the clock" answer opens no canvas).
package gorag

import (
	"patronus/pkg/taxonomy"
)

// Kind aliases the taxonomy's, so callers in this package need not import it for a string comparison.
const (
	KindDrawing = taxonomy.KindDrawing
	KindPhoto   = taxonomy.KindPhoto
)

// Schematic is the resolved answer to "which figure do we open, and what is it called": the canonical part
// label, the figure chosen for the instrument in play, and what kind of figure it is.
type Schematic struct {
	Part  string // canonical label, e.g. "CMOS Battery"
	Image string // the figure filename; exists in the ingested corpus
	Kind  string // KindDrawing or KindPhoto
}

// SchematicForImage returns the schematic whose figure is `image` — the retrieved-figure match path (the
// answer already cited the reticled figure). Not every corpus image is a schematic; most are not.
func SchematicForImage(image string) (Schematic, bool) {
	f, p, ok := taxonomy.Default.FigureByImage(image)
	if !ok {
		return Schematic{}, false
	}
	return Schematic{Part: p.Name, Image: f.Image, Kind: f.Kind}, true
}

// SchematicForQuery returns the schematic for the part the query names, SCOPED to the instrument the query
// names when it names exactly one.
//
// The scoping is the point. 8 of the 73 parts are photographed in more than one instrument's manual, and a
// single figure per part meant "replace the backup power supply on the Vine" was answered with the Aspen
// manual's photograph. When the query names no instrument — or names two, which we must never resolve by
// guessing — it falls back to the part's generic figure, which is exactly what shipped before.
func SchematicForQuery(query string) (Schematic, bool) {
	p, ok := taxonomy.Default.PartByAlias(query)
	if !ok {
		return Schematic{}, false
	}
	instrument := ""
	if in, ok := taxonomy.Default.SoleInstrumentIn(query); ok {
		instrument = in.ID
	}
	f, ok := taxonomy.Default.FigureFor(p.ID, instrument)
	if !ok {
		return Schematic{}, false
	}
	return Schematic{Part: p.Name, Image: f.Image, Kind: f.Kind}, true
}

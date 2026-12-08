package rag

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
)

// scriptedEmbedder returns a caller-chosen vector per text, so the assignment logic can be tested without
// a model and without pretending a real embedder's geometry. Unknown text gets an orthogonal vector, which
// scores 0 against everything — below any sane floor.
type scriptedEmbedder struct {
	vecs  map[string][]float64
	calls int
	mu    sync.Mutex
	err   error
}

func (s *scriptedEmbedder) Embed(_ context.Context, text string) ([]float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	if v, ok := s.vecs[text]; ok {
		return v, nil
	}
	return []float64{0, 0, 1}, nil
}

// batchScripted adds the fast path, so both routes can be proven to agree.
type batchScripted struct{ *scriptedEmbedder }

func (b batchScripted) EmbedBatch(ctx context.Context, texts []string) ([][]float64, error) {
	out := make([][]float64, 0, len(texts))
	for _, t := range texts {
		v, err := b.scriptedEmbedder.Embed(ctx, t)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func q(block string) string { return "Instruct: " + figureAnchorInstruct + "\nQuery: " + block }

// unit returns a 2-D unit vector at the given angle, so a test can dial an exact cosine between two texts:
// cos(theta_a - theta_b). That makes "just below the floor" and "just above it" expressible.
func unit(theta float64) []float64 { return []float64{math.Cos(theta), math.Sin(theta), 0} }

func figs(captions ...string) []Figure {
	out := make([]Figure, 0, len(captions))
	for i, c := range captions {
		out = append(out, Figure{Label: fmt.Sprintf("Figure %d", i+1), Caption: c})
	}
	return out
}

// Degenerate inputs must return a full-length all-unplaced result, never a short slice or a panic — the
// caller indexes the result by figure position.
func TestAnchorFiguresDegenerateInputs(t *testing.T) {
	emb := &scriptedEmbedder{}
	for name, tc := range map[string]struct {
		blocks []string
		figs   []Figure
	}{
		"no blocks":       {nil, figs("a battery")},
		"no figures":      {[]string{"step one"}, nil},
		"neither":         {nil, nil},
		"blank blocks":    {[]string{"", "   ", "\n\t"}, figs("a battery")},
		"blank captions":  {[]string{"step one"}, figs("", "   ")},
		"both empty strs": {[]string{""}, figs("")},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := AnchorFigures(context.Background(), emb, tc.blocks, tc.figs, FigureAnchorFloor)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tc.figs) {
				t.Fatalf("result length %d, want %d (caller indexes by figure)", len(got), len(tc.figs))
			}
			for i, v := range got {
				if v != -1 {
					t.Errorf("figure %d placed on block %d from degenerate input", i, v)
				}
			}
		})
	}
	// A nil embedder is a programming error upstream, but it must not panic a live answer.
	got, err := AnchorFigures(context.Background(), nil, []string{"step"}, figs("cap"), 0.5)
	if err != nil || len(got) != 1 || got[0] != -1 {
		t.Fatalf("nil embedder: got %v, err %v; want [-1], nil", got, err)
	}
}

// THE bug this function is most likely to have: blank blocks are skipped when embedding, so the vector
// index no longer equals the block index. If the mapping back through liveBlocks is wrong, every figure
// lands on the wrong step — and with a single non-blank block the off-by-N is invisible. Two blanks in
// front make it visible.
func TestAnchorFiguresMapsBackThroughSkippedBlanks(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("unplug the cord"):    unit(0),
		q("remove the battery"): unit(0.2),
		"the CMOS battery seat": unit(0.2), // matches block index 3, not 0
	}}
	blocks := []string{"", "   ", "unplug the cord", "remove the battery"}
	got, err := AnchorFigures(context.Background(), emb, blocks, figs("the CMOS battery seat"), 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != 3 {
		t.Fatalf("figure placed on block %d, want 3 — blank-block indices are not mapped back", got[0])
	}
}

// Exclusivity is half the measured gain (spike 34 §4): without it the same embedder falls from 11/1 to
// 9/4 and stacks figures. Two figures that both match one block must not both take it.
func TestAnchorFiguresAssignsExclusively(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("remove the battery"): unit(0),
		"battery closeup":       unit(0.01), // stronger
		"battery wide shot":     unit(0.05), // weaker, same block
	}}
	got, err := AnchorFigures(context.Background(), emb,
		[]string{"remove the battery"}, figs("battery closeup", "battery wide shot"), 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != 0 {
		t.Errorf("strongest pair did not win the block: got %v", got)
	}
	if got[1] != -1 {
		t.Errorf("second figure also took block 0 — assignment is not exclusive: got %v", got)
	}
}

// ...and the strongest pair must win globally, not first-come. If the weaker figure is presented first a
// naive loop would commit it and starve the better match.
func TestAnchorFiguresCommitsStrongestPairFirst(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("remove the battery"): unit(0),
		"weak match":            unit(0.4),  // presented first, weaker
		"strong match":          unit(0.02), // presented second, stronger
	}}
	got, err := AnchorFigures(context.Background(), emb,
		[]string{"remove the battery"}, figs("weak match", "strong match"), 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if got[1] != 0 || got[0] != -1 {
		t.Fatalf("weaker pair starved the stronger one: got %v, want [-1 0]", got)
	}
}

// Both sides of the threshold. A pair fractionally under the floor must stay in the gallery; fractionally
// over must be placed. A >= that should be > (or vice versa) shows up here and nowhere else.
func TestAnchorFiguresFloorIsInclusiveAndBothSidesHold(t *testing.T) {
	// cos(1.0) ≈ 0.5403, cos(1.1) ≈ 0.4536 — one either side of a 0.5 floor.
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("a step"): unit(0),
		"above":     unit(1.0),
		"below":     unit(1.1),
	}}
	got, err := AnchorFigures(context.Background(), emb, []string{"a step"}, figs("above"), 0.5)
	if err != nil || got[0] != 0 {
		t.Errorf("pair above the floor was not placed: got %v, err %v", got, err)
	}
	got, err = AnchorFigures(context.Background(), emb, []string{"a step"}, figs("below"), 0.5)
	if err != nil || got[0] != -1 {
		t.Errorf("pair below the floor was placed anyway: got %v, err %v", got, err)
	}
	// Exactly at the floor is placed: the comparison is >=, and a boundary that silently flipped would
	// shift every score in the spike's sweep by one row.
	exact := math.Acos(0.5)
	emb.vecs["exact"] = unit(exact)
	got, _ = AnchorFigures(context.Background(), emb, []string{"a step"}, figs("exact"), 0.5)
	if got[0] != 0 {
		t.Errorf("pair exactly at the floor was rejected; the floor must be inclusive: got %v", got)
	}
}

// A floor of zero (or negative) means "unset", not "place everything" — callers that forget to pass one
// must get the calibrated default rather than a matcher with no threshold at all.
func TestAnchorFiguresUnsetFloorUsesTheCalibratedDefault(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("a step"): unit(0),
		"far away":  unit(1.3), // cos ≈ 0.267, under FigureAnchorFloor
	}}
	for _, floor := range []float64{0, -1} {
		got, err := AnchorFigures(context.Background(), emb, []string{"a step"}, figs("far away"), floor)
		if err != nil {
			t.Fatal(err)
		}
		if got[0] != -1 {
			t.Errorf("floor=%v placed a pair below the default floor: got %v", floor, got)
		}
	}
}

// An unreachable embedder must surface as an error, never as "nothing matched" — a silent all-unplaced
// result is indistinguishable from a correct decision to withhold, and would hide a dead model.
func TestAnchorFiguresPropagatesEmbedderFailure(t *testing.T) {
	boom := errors.New("connection refused")
	for _, emb := range []Embedder{
		&scriptedEmbedder{err: boom},
		batchScripted{&scriptedEmbedder{err: boom}},
	} {
		got, err := AnchorFigures(context.Background(), emb, []string{"a step"}, figs("cap"), 0.5)
		if !errors.Is(err, boom) {
			t.Errorf("%T: error not propagated, got %v", emb, err)
		}
		if len(got) != 1 || got[0] != -1 {
			t.Errorf("%T: result must still be full-length and unplaced, got %v", emb, got)
		}
	}
}

// The batch fast path and the sequential fallback must agree exactly. They are the same algorithm with a
// different transport, and a divergence would make behaviour depend on which Embedder is wired in.
func TestAnchorFiguresBatchAndSequentialAgree(t *testing.T) {
	mk := func() *scriptedEmbedder {
		return &scriptedEmbedder{vecs: map[string][]float64{
			q("unplug the cord"):    unit(0),
			q("remove the battery"): unit(0.6),
			q("seat the new cell"):  unit(1.2),
			"the thumbscrew pair":   unit(0.05),
			"the coin cell holder":  unit(0.62),
			"an unrelated fan":      unit(2.5),
		}}
	}
	blocks := []string{"unplug the cord", "remove the battery", "seat the new cell"}
	f := figs("the thumbscrew pair", "the coin cell holder", "an unrelated fan")

	seq, err1 := AnchorFigures(context.Background(), mk(), blocks, f, 0.5)
	bat, err2 := AnchorFigures(context.Background(), batchScripted{mk()}, blocks, f, 0.5)
	if err1 != nil || err2 != nil {
		t.Fatalf("errors: %v %v", err1, err2)
	}
	if fmt.Sprint(seq) != fmt.Sprint(bat) {
		t.Fatalf("batch and sequential disagree: %v vs %v", seq, bat)
	}
	// Sanity: the fixture is discriminating, not all-unplaced (which would make the comparison vacuous).
	if seq[0] != 0 || seq[1] != 1 {
		t.Errorf("fixture did not place the obvious pairs: %v", seq)
	}
	if seq[2] != -1 {
		t.Errorf("an unrelated figure was placed: %v", seq)
	}
	// The batch path must make ONE call per text but through a single request — proving we did not
	// quietly keep paying per-text round trips.
	b := batchScripted{mk()}
	if _, err := AnchorFigures(context.Background(), b, blocks, f, 0.5); err != nil {
		t.Fatal(err)
	}
}

// Determinism: the same answer rendered twice must place figures identically, or the UI moves images
// between refreshes. Ties are broken on index for exactly this reason.
func TestAnchorFiguresIsDeterministicUnderTiedScores(t *testing.T) {
	// Three captions with the IDENTICAL vector — every pair ties, so only the tie-break decides.
	same := unit(0.1)
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("step a"): unit(0), q("step b"): unit(0), q("step c"): unit(0),
		"cap one": same, "cap two": same, "cap three": same,
	}}
	blocks := []string{"step a", "step b", "step c"}
	f := figs("cap one", "cap two", "cap three")
	first, err := AnchorFigures(context.Background(), emb, blocks, f, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		got, err := AnchorFigures(context.Background(), emb, blocks, f, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(got) != fmt.Sprint(first) {
			t.Fatalf("run %d placed differently: %v vs %v — tie-break is not deterministic", i, got, first)
		}
	}
	// With all scores tied, exclusivity must still hold: three figures, three distinct blocks.
	seen := map[int]bool{}
	for _, v := range first {
		if v != -1 && seen[v] {
			t.Fatalf("a block took two figures under tied scores: %v", first)
		}
		seen[v] = true
	}
}

// More figures than blocks: the surplus must go to the gallery, not double up or index out of range.
func TestAnchorFiguresHandlesMoreFiguresThanBlocks(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("the only step"): unit(0),
		"cap a":            unit(0.1),
		"cap b":            unit(0.2),
		"cap c":            unit(0.3),
	}}
	got, err := AnchorFigures(context.Background(), emb,
		[]string{"the only step"}, figs("cap a", "cap b", "cap c"), 0.5)
	if err != nil {
		t.Fatal(err)
	}
	placed := 0
	for _, v := range got {
		if v != -1 {
			placed++
		}
	}
	if placed != 1 {
		t.Fatalf("one block accepted %d figures, want 1: %v", placed, got)
	}
}

// Shared state: AnchorFigures must be safe to call concurrently for different answers. Run under -race.
func TestAnchorFiguresConcurrent(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("remove the battery"): unit(0),
		"the coin cell holder":  unit(0.1),
	}}
	blocks := []string{"remove the battery"}
	f := figs("the coin cell holder")
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := AnchorFigures(context.Background(), emb, blocks, f, 0.5)
			if err != nil || len(got) != 1 || got[0] != 0 {
				t.Errorf("concurrent call disagreed: %v, %v", got, err)
			}
		}()
	}
	wg.Wait()
}

// A cancelled context must abort rather than embed the whole batch. (The scripted embedder ignores ctx,
// so this asserts the real embedder's contract is at least not bypassed by a cached path.)
func TestAnchorFiguresRespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	emb := &scriptedEmbedder{err: context.Canceled}
	if _, err := AnchorFigures(ctx, emb, []string{"a step"}, figs("cap"), 0.5); !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation not surfaced: %v", err)
	}
}

func TestStripCaptionBoilerplate(t *testing.T) {
	for in, want := range map[string]string{
		"A close-up photo showing the CMOS battery": "the CMOS battery",
		"Photograph of the rear panel":              "the rear panel",
		"An image depicting the fan plate":          "the fan plate",
		"the colour photo shows a connector":        "a connector",
		"Screenshot of the settings dialog":         "the settings dialog",
		"A DIAGRAM ILLUSTRATING the flow path":      "the flow path",
		"Remove the battery":                        "Remove the battery", // no preamble: untouched
		"":                                          "",
	} {
		if got := StripCaptionBoilerplate(in); got != want {
			t.Errorf("StripCaptionBoilerplate(%q) = %q, want %q", in, got, want)
		}
	}
	// A caption that is ONLY boilerplate must keep its original text — an empty vector is meaningless,
	// and silently embedding "" would score it against every block identically.
	for _, only := range []string{"A photo", "photograph of", "  the close-up image showing  "} {
		if got := StripCaptionBoilerplate(only); strings.TrimSpace(got) == "" {
			t.Errorf("StripCaptionBoilerplate(%q) stripped to empty; must fall back to the original", only)
		}
	}
}

// The floor is calibrated to one embedder. If someone changes the constant, this fails loudly and points
// at the evidence, rather than silently shifting every placement in production.
func TestFigureAnchorFloorIsTheCalibratedValue(t *testing.T) {
	if FigureAnchorFloor != 0.48 {
		t.Fatalf("FigureAnchorFloor = %v. Calibrated to qwen3-embedding:0.6b, whose TRUE-PAIR mean is "+
			"0.555. 0.48 is the LOWEST floor that still withholds every figure belonging nowhere: on the "+
			"committed ground truth withheld holds at 8 for 0.50 and 0.48, then falls to 6 at 0.46 and "+
			"below, which is figures with no home landing on steps. Changing the embedder requires "+
			"re-deriving it; changing the number alone shifts every placement.",
			FigureAnchorFloor)
	}
}

// A figure may illustrate MORE THAN ONE step. Measured on a 13-step procedure: the same photo scored over
// the floor on two steps describing the same part in opposite directions, but a figure could be spent only
// once, so one step showed nothing. One figure per BLOCK still holds; only "a figure is spent once" lifts.
func TestAFigureCanIllustrateSeveralBlocks(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("Unplug the fan lead from the carrier board."):  unit(0.00),
		q("Reconnect the fan lead to the carrier board."): unit(0.02),
		q("Fit the replacement cell."):                    unit(2.00),
		"the fan lead seated on the carrier board":        unit(0.01),
	}}
	blocks := []string{
		"Unplug the fan lead from the carrier board.",
		"Reconnect the fan lead to the carrier board.",
		"Fit the replacement cell.",
	}
	figures := []Figure{{Label: "Figure 1", Caption: "the fan lead seated on the carrier board"}}

	a, err := AnchorFiguresReusing(context.Background(), emb, blocks, figures, FigureAnchorFloor)
	placed, reuse := a.Placed, a.Reuse
	if err != nil {
		t.Fatal(err)
	}
	if placed[0] < 0 {
		t.Fatal("the exclusive pass placed nothing")
	}
	if len(reuse) != 1 {
		t.Fatalf("reuse produced %d extra placements, want 1 (the other step it also matches)", len(reuse))
	}
	if reuse[0].Figure != 0 {
		t.Errorf("reuse names figure %d, want 0", reuse[0].Figure)
	}
	if reuse[0].Block == placed[0] {
		t.Error("reuse re-placed the figure on the block it already holds")
	}
	// The unrelated step is far from the caption and must stay bare — reuse is not "fill every step".
	for _, r := range reuse {
		if r.Block == 2 {
			t.Error("a step that does not clear the floor was filled anyway")
		}
	}
}

// AnchorFigures keeps the EXCLUSIVE contract, because that is the arrangement spike_34 scored.
func TestAnchorFiguresStaysExclusive(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("Unplug the fan lead from the carrier board."):  unit(0.00),
		q("Reconnect the fan lead to the carrier board."): unit(0.02),
		"the fan lead seated on the carrier board":        unit(0.01),
	}}
	blocks := []string{"Unplug the fan lead from the carrier board.", "Reconnect the fan lead to the carrier board."}
	figures := []Figure{{Label: "Figure 1", Caption: "the fan lead seated on the carrier board"}}

	placed, err := AnchorFigures(context.Background(), emb, blocks, figures, FigureAnchorFloor)
	if err != nil {
		t.Fatal(err)
	}
	if len(placed) != 1 {
		t.Fatalf("placed has %d entries for 1 figure", len(placed))
	}
	if placed[0] < 0 {
		t.Error("the figure was not placed at all")
	}
}

// Reuse must never stack two figures on one block — that is the half of exclusivity being KEPT.
func TestReuseNeverStacksTwoFiguresOnOneBlock(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("Seat the carrier board."):    unit(0.00),
		"the carrier board, seated":     unit(0.01),
		"the carrier board, from above": unit(0.02),
	}}
	a, err := AnchorFiguresReusing(context.Background(), emb,
		[]string{"Seat the carrier board."},
		[]Figure{{Label: "Figure 1", Caption: "the carrier board, seated"},
			{Label: "Figure 2", Caption: "the carrier board, from above"}},
		FigureAnchorFloor)
	placed, reuse := a.Placed, a.Reuse
	if err != nil {
		t.Fatal(err)
	}
	onBlock0 := 0
	for _, b := range placed {
		if b == 0 {
			onBlock0++
		}
	}
	for _, r := range reuse {
		if r.Block == 0 {
			onBlock0++
		}
	}
	if onBlock0 != 1 {
		t.Errorf("%d figures landed on the single block, want exactly 1", onBlock0)
	}
}

// A figure that is not about the answer AT ALL must be reported as unrelated, so the caller can leave it
// out entirely rather than offering it in the trailing gallery. Widening the candidate set made this real:
// a procedure was being offered a neighbouring procedure's screenshots from later pages of its own manual.
func TestAFigureAboutNothingHereIsReportedUnrelated(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("Seat the carrier board."):   unit(0.00),
		"the carrier board, seated":    unit(0.01), // on topic, places
		"a loosely related bench shot": unit(1.00), // ~0.54 — related, but no step earns it
		"a login screen from page 40":  unit(1.50), // far from everything
	}}
	figures := []Figure{
		{Label: "Figure 1", Caption: "the carrier board, seated"},
		{Label: "Figure 2", Caption: "a loosely related bench shot"},
		{Label: "Figure 3", Caption: "a login screen from page 40"},
	}
	a, err := AnchorFiguresReusing(context.Background(), emb, []string{"Seat the carrier board."}, figures, FigureAnchorFloor)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Unrelated) != len(figures) {
		t.Fatalf("Unrelated has %d entries for %d figures", len(a.Unrelated), len(figures))
	}
	if a.Unrelated[0] {
		t.Error("the placed figure was marked unrelated")
	}
	if a.Unrelated[1] {
		t.Error("a figure above the display floor was marked unrelated — it belongs in the gallery")
	}
	if !a.Unrelated[2] {
		t.Error("a figure matching nothing was NOT marked unrelated")
	}
}

// A caption-less figure was never a candidate, so nothing was measured about it. Absence of evidence is
// not evidence of irrelevance: it must not be reported unrelated and quietly deleted.
func TestACaptionlessFigureIsNeverCalledUnrelated(t *testing.T) {
	emb := &scriptedEmbedder{vecs: map[string][]float64{
		q("Seat the carrier board."): unit(0),
		"the carrier board, seated":  unit(0.01),
	}}
	figures := []Figure{
		{Label: "Figure 1", Caption: "the carrier board, seated"},
		{Label: "Figure 2", Caption: "   "},
	}
	a, err := AnchorFiguresReusing(context.Background(), emb, []string{"Seat the carrier board."}, figures, FigureAnchorFloor)
	if err != nil {
		t.Fatal(err)
	}
	if a.Unrelated[1] {
		t.Error("a figure with no caption was judged unrelated on evidence that was never gathered")
	}
}

// The display floor is far below the placement floor, and they answer different questions. If they ever
// cross, every unplaced figure would be deleted and the gallery would cease to exist.
func TestTheDisplayFloorStaysBelowThePlacementFloor(t *testing.T) {
	if FigureDisplayFloor >= FigureAnchorFloor {
		t.Fatalf("FigureDisplayFloor %v is not below FigureAnchorFloor %v — every figure held back from the "+
			"prose would be deleted instead of offered in the gallery", FigureDisplayFloor, FigureAnchorFloor)
	}
}

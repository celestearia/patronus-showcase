package gorag

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/retrieval"
)

// fakeEmb maps an exact text to a vector. Unmapped text gets a fallback that is orthogonal to the scripted
// plane — but IDENTICAL to every other unmapped text, so two unscripted strings score 1.0 against each
// other. A fixture that wants a pair to fall below the floor must script BOTH sides explicitly.
type fakeEmb struct {
	vecs map[string][]float64
	err  error
}

func (f fakeEmb) Embed(_ context.Context, text string) ([]float64, error) {
	if f.err != nil {
		return nil, f.err
	}
	if v, ok := f.vecs[text]; ok {
		return v, nil
	}
	return []float64{0, 0, 1}, nil
}

func unitVec(theta float64) []float64 { return []float64{math.Cos(theta), math.Sin(theta), 0} }

// query rebuilds the instruction-prefixed block text the anchorer embeds, so a fixture can target it.
func query(block string) string {
	return "Instruct: Given a step from an equipment repair procedure, retrieve the photograph " +
		"that shows that exact action being performed, on that exact part, in that direction (removing " +
		"versus installing).\nQuery: " + block
}

func blocksOf(texts ...string) []llm.AnswerBlock {
	out := make([]llm.AnswerBlock, 0, len(texts))
	for _, t := range texts {
		out = append(out, llm.AnswerBlock{Type: "step", Text: t})
	}
	return out
}

func blockOf(f llm.Figure) int {
	if f.Block == nil {
		return -1
	}
	return *f.Block
}

// The happy path, and the shape the client depends on: a figure whose caption matches a step carries that
// step's index; one that matches nothing carries nil and falls to the gallery.
func TestAnchorFigureBlocksStampsTheMatchingBlock(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("Loosen the two captive thumbscrews."):    unitVec(0),
		query("Swap the coin cell on the logic board."): unitVec(0.6),
		"the rear thumbscrew pair":                      unitVec(0.05),
		"the coin cell holder on the logic board":       unitVec(0.62),
		"an unrelated crate label":                      unitVec(2.5),
	}}
	blocks := blocksOf("Loosen the two captive thumbscrews.", "Swap the coin cell on the logic board.")
	figures := []llm.Figure{
		{Label: "Figure 1", Caption: "the rear thumbscrew pair"},
		{Label: "Figure 2", Caption: "the coin cell holder on the logic board"},
		{Label: "Figure 3", Caption: "an unrelated crate label"},
	}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures)

	if got := blockOf(figures[0]); got != 0 {
		t.Errorf("Figure 1 anchored to block %d, want 0", got)
	}
	if got := blockOf(figures[1]); got != 1 {
		t.Errorf("Figure 2 anchored to block %d, want 1", got)
	}
	if figures[2].Block != nil {
		t.Errorf("Figure 3 matched nothing but was anchored to %d", *figures[2].Block)
	}
}

// A gateway-authored note ("Drafted — not from your documents.") is not something a photograph
// illustrates. It must never win a figure — and excluding it must not shift the indices of real blocks.
func TestAnchorFigureBlocksNeverAnchorsToANoteBlock(t *testing.T) {
	note := "Drafted — not from your documents."
	emb := fakeEmb{vecs: map[string][]float64{
		query(note): unitVec(0),
		query("Swap the coin cell on the logic board."): unitVec(1.4), // deliberately far from the caption
		"the coin cell holder":                          unitVec(0.01),
	}}
	blocks := []llm.AnswerBlock{
		{Type: "note", Text: note},
		{Type: "step", Text: "Swap the coin cell on the logic board."},
	}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "the coin cell holder"}}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures)

	if figures[0].Block != nil && *figures[0].Block == 0 {
		t.Fatal("a figure was anchored to the gateway's note block")
	}
	// The caption is far from the only real block too, so the right outcome here is "unplaced" — what must
	// not happen is it landing on the note.
	if b := blockOf(figures[0]); b != -1 {
		t.Errorf("figure anchored to block %d; the fixture has no block within the floor", b)
	}
}

// Note-block exclusion must preserve the ORIGINAL block indices. If the note were merely dropped from the
// slice, every later index would shift by one and every figure would render one block too high.
func TestAnchorFigureBlocksKeepsOriginalIndicesWhenANoteIsSkipped(t *testing.T) {
	note := "Drafted — not from your documents."
	emb := fakeEmb{vecs: map[string][]float64{
		query("Swap the coin cell on the logic board."): unitVec(0),
		"the coin cell holder":                          unitVec(0.01),
	}}
	// The note comes FIRST, so a shift would put the figure on block 0 instead of block 1.
	blocks := []llm.AnswerBlock{
		{Type: "note", Text: note},
		{Type: "step", Text: "Swap the coin cell on the logic board."},
	}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "the coin cell holder"}}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures)
	if got := blockOf(figures[0]); got != 1 {
		t.Fatalf("figure anchored to block %d, want 1 — skipping the note shifted the indices", got)
	}
}

// The email path renders one summary block through its own card, which places figures at the model's
// markers. Anchoring would pile every figure onto block 0.
func TestAnchorFigureBlocksSkipsTheEmailDraftPath(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("Dear customer, ..."): unitVec(0),
		"the coin cell holder":      unitVec(0.01),
	}}
	blocks := blocksOf("Dear customer, ...", "second block so the length guard does not fire")
	figures := []llm.Figure{{Label: "Figure 1", Caption: "the coin cell holder"}}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentEmailDraft, blocks, figures)
	if figures[0].Block != nil {
		t.Errorf("email draft was anchored to block %d; that path owns its own placement", *figures[0].Block)
	}
}

// A one-block answer has nothing to choose between — anchoring would assert a placement it cannot justify.
func TestAnchorFigureBlocksSkipsSingleBlockAnswers(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("The cell is a CR2032."): unitVec(0),
		"the coin cell holder":         unitVec(0.01),
	}}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "the coin cell holder"}}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural,
		blocksOf("The cell is a CR2032."), figures)
	if figures[0].Block != nil {
		t.Errorf("single-block answer anchored a figure to %d", *figures[0].Block)
	}
}

// FAIL-OPEN is the whole contract: a dead embedder must leave the figures untouched so the client falls
// back to lexical anchoring, and must never panic or drop the answer.
func TestAnchorFigureBlocksFailsOpenOnEmbedderError(t *testing.T) {
	emb := fakeEmb{err: errors.New("connection refused")}
	figures := []llm.Figure{
		{Label: "Figure 1", Caption: "the coin cell holder"},
		{Label: "Figure 2", Caption: "the thumbscrew pair"},
	}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural,
		blocksOf("Loosen the thumbscrews.", "Swap the coin cell."), figures)
	for i, f := range figures {
		if f.Block != nil {
			t.Errorf("figure %d was anchored to %d despite a dead embedder", i, *f.Block)
		}
	}
	// ...and the figures themselves must survive intact for the gallery.
	if figures[0].Caption != "the coin cell holder" || len(figures) != 2 {
		t.Error("figures were mutated or dropped by a failed anchor pass")
	}
}

// Degenerate inputs must not panic — this runs inside the live answer path.
func TestAnchorFigureBlocksDegenerateInputs(t *testing.T) {
	emb := fakeEmb{}
	for name, tc := range map[string]struct {
		blocks  []llm.AnswerBlock
		figures []llm.Figure
	}{
		"no figures":   {blocksOf("a", "b"), nil},
		"no blocks":    {nil, []llm.Figure{{Label: "Figure 1", Caption: "x"}}},
		"neither":      {nil, nil},
		"blank blocks": {blocksOf("", "  "), []llm.Figure{{Label: "Figure 1", Caption: "x"}}},
		"blank caps":   {blocksOf("a", "b"), []llm.Figure{{Label: "Figure 1", Caption: ""}}},
	} {
		t.Run(name, func(t *testing.T) {
			anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, tc.blocks, tc.figures)
			for i, f := range tc.figures {
				if f.Block != nil {
					t.Errorf("figure %d anchored to %d from degenerate input", i, *f.Block)
				}
			}
		})
	}
	// A nil embedder must be survivable too — it is reachable if construction ever changes.
	figures := []llm.Figure{{Label: "Figure 1", Caption: "x"}}
	anchorFigureBlocks(context.Background(), nil, retrieval.IntentProcedural, blocksOf("a", "b"), figures)
	if figures[0].Block != nil {
		t.Error("nil embedder produced an anchor")
	}
}

// Each figure must get its OWN pointer. Sharing one would make every figure render at the last index —
// the classic Go loop-variable aliasing bug, invisible until two figures are placed.
func TestAnchorFigureBlocksGivesEachFigureItsOwnPointer(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("Loosen the two captive thumbscrews."):    unitVec(0),
		query("Swap the coin cell on the logic board."): unitVec(0.6),
		"the rear thumbscrew pair":                      unitVec(0.05),
		"the coin cell holder on the logic board":       unitVec(0.62),
	}}
	figures := []llm.Figure{
		{Label: "Figure 1", Caption: "the rear thumbscrew pair"},
		{Label: "Figure 2", Caption: "the coin cell holder on the logic board"},
	}
	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural,
		blocksOf("Loosen the two captive thumbscrews.", "Swap the coin cell on the logic board."), figures)
	if figures[0].Block == nil || figures[1].Block == nil {
		t.Fatalf("fixture failed to place both figures: %v %v", figures[0].Block, figures[1].Block)
	}
	if figures[0].Block == figures[1].Block {
		t.Fatal("both figures share one *int — aliased loop variable")
	}
	if *figures[0].Block == *figures[1].Block {
		t.Fatalf("both figures anchored to block %d; assignment is not exclusive", *figures[0].Block)
	}
}

// The envelope contract the client codes against: an unplaced figure omits "block" entirely rather than
// serialising 0, which would silently pin it to the first block.
func TestFigureBlockOmittedWhenUnplaced(t *testing.T) {
	var zero = 0
	for _, tc := range []struct {
		name      string
		fig       llm.Figure
		wantBlock bool
	}{
		{"unplaced", llm.Figure{Label: "Figure 1", Image: "a.jpg"}, false},
		{"block zero", llm.Figure{Label: "Figure 1", Image: "a.jpg", Block: &zero}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := marshalFigure(tc.fig)
			if err != nil {
				t.Fatal(err)
			}
			if has := strings.Contains(b, `"block"`); has != tc.wantBlock {
				t.Errorf("json %s: block present=%v, want %v", b, has, tc.wantBlock)
			}
		})
	}
}

func marshalFigure(f llm.Figure) (string, error) {
	b, err := json.Marshal(f)
	return string(b), err
}

// The RETURN VALUE is the contract with the client: it distinguishes "ran and withheld" from "failed",
// which the figures alone cannot — both leave every Block nil while needing opposite client behaviour.
func TestAnchorFigureBlocksReportsWhetherItRan(t *testing.T) {
	placing := fakeEmb{vecs: map[string][]float64{
		query("Loosen the two captive thumbscrews."): unitVec(0),
		"the rear thumbscrew pair":                   unitVec(0.05),
	}}
	blocks := blocksOf("Loosen the two captive thumbscrews.", "Swap the coin cell on the logic board.")

	// Ran and placed.
	_, got := anchorFigureBlocks(context.Background(), placing, retrieval.IntentProcedural, blocks,
		[]llm.Figure{{Label: "Figure 1", Caption: "the rear thumbscrew pair"}})
	if !got {
		t.Error("a successful placing pass reported false")
	}

	// THE CASE THE INFERENCE GOT WRONG: the matcher ran fine and deliberately placed nothing, because no
	// block earned the figure. Every Block is nil — identical to a failure — but this must report TRUE so
	// the client honours the withhold instead of lexically re-placing it.
	// NOTE: the embedder must be explicitly scripted FAR from the blocks. An empty fakeEmb returns its
	// fallback vector for every unknown text, which makes block and caption IDENTICAL (cosine 1.0) and
	// places the figure — the fixture, not the code, was wrong the first time this was written.
	withholding := fakeEmb{vecs: map[string][]float64{
		query("Loosen the two captive thumbscrews."):    unitVec(0),
		query("Swap the coin cell on the logic board."): unitVec(0),
		"an entirely unrelated crate label":             unitVec(1.4), // cos ≈ 0.17, well under the floor
	}}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "an entirely unrelated crate label"}}
	_, got = anchorFigureBlocks(context.Background(), withholding, retrieval.IntentProcedural, blocks, figures)
	if !got {
		t.Error("a successful pass that withheld every figure reported false — the client would override it")
	}
	if figures[0].Block != nil {
		t.Fatal("fixture placed a figure it should not have; the assertion above is vacuous")
	}

	// Failed: the client must fall back.
	if _, ok := anchorFigureBlocks(context.Background(), fakeEmb{err: errors.New("refused")},
		retrieval.IntentProcedural, blocks, figures); ok {
		t.Error("a failed pass reported true — the client would trust an empty placement")
	}

	// Did not run at all: also false, for the same reason.
	for name, tc := range map[string]struct {
		intent  retrieval.PromptIntent
		blocks  []llm.AnswerBlock
		figures []llm.Figure
	}{
		"email draft":  {retrieval.IntentEmailDraft, blocks, figures},
		"single block": {retrieval.IntentProcedural, blocksOf("one"), figures},
		"no figures":   {retrieval.IntentProcedural, blocks, nil},
	} {
		if _, ok := anchorFigureBlocks(context.Background(), placing, tc.intent, tc.blocks, tc.figures); ok {
			t.Errorf("%s: reported true without running", name)
		}
	}
}

// REGRESSION: the summary block used to compete for figures. Spike 34 scored this matcher over STEP blocks
// only, so the summary was never measured as a candidate — and because assignment is exclusive it does not
// merely mis-place a figure, it CONSUMES one a step needed. Measured on the live clock answer, whose figure
// captions read "Step 1/2/3": figure 1 landed on the summary, which pushed 2 onto step 1 and 3 onto step 5,
// placing 0 of 3 correctly where the old marker-based placement got 2.
func TestASummaryBlockDoesNotStealAFigureFromASte(t *testing.T) {
	// The summary is deliberately the STRONGEST match for the caption, which is exactly the real failure:
	// a restatement of the whole procedure is broadly similar to every caption in it.
	emb := fakeEmb{vecs: map[string][]float64{
		query("Overview: open the tray timer, unlock the schedule pane, then commit the new value."): unitVec(0.10),
		query("Open the tray timer from the status strip."):                                          unitVec(0.20),
		query("Unlock the schedule pane."):                                                           unitVec(1.20),
		"opening the tray timer from the status strip":                                               unitVec(0.15),
	}}
	blocks := []llm.AnswerBlock{
		{Type: "summary", Text: "Overview: open the tray timer, unlock the schedule pane, then commit the new value."},
		{Type: "step", Text: "Open the tray timer from the status strip."},
		{Type: "step", Text: "Unlock the schedule pane."},
	}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "opening the tray timer from the status strip"}}

	if _, ok := anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures); !ok {
		t.Fatal("the anchorer did not run")
	}
	if got := blockOf(figures[0]); got != 1 {
		t.Errorf("figure anchored to block %d (%s), want block 1, the step it illustrates",
			got, blockTypeAt(blocks, got))
	}
}

// The restriction must NOT apply when there is no step list: a prose answer's paragraphs are the only
// blocks a figure could illustrate, so narrowing candidacy there would stop anchoring rather than improve
// it — a silent loss of every inline figure on conceptual answers.
func TestAProseAnswerStillAnchorsToItsParagraphs(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("The cartridge body registers against its seat."):  unitVec(0),
		query("Buffer transits the gap under an applied field."): unitVec(2.0),
		"a cartridge body registered against its seat":           unitVec(0.03),
	}}
	blocks := []llm.AnswerBlock{
		{Type: "summary", Text: "The cartridge body registers against its seat."},
		{Type: "summary", Text: "Buffer transits the gap under an applied field."},
	}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "a cartridge body registered against its seat"}}

	if _, ok := anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures); !ok {
		t.Fatal("the anchorer did not run on a prose answer")
	}
	if got := blockOf(figures[0]); got != 0 {
		t.Errorf("figure on a prose answer anchored to %d, want 0 — prose blocks must stay eligible", got)
	}
}

// A single step alongside prose is not a step LIST, and restricting to it would leave one candidate for
// every figure — so the threshold is two, matching the harness that required >= 2 steps to score an answer.
func TestOneLoneStepDoesNotNarrowCandidacy(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("Background: the tray timer drifts once the cell is flat."): unitVec(0),
		query("Fit a fresh cell."):      unitVec(2.0),
		"a drifting tray timer readout": unitVec(0.03),
	}}
	blocks := []llm.AnswerBlock{
		{Type: "summary", Text: "Background: the tray timer drifts once the cell is flat."},
		{Type: "step", Text: "Fit a fresh cell."},
	}
	figures := []llm.Figure{{Label: "Figure 1", Caption: "a drifting tray timer readout"}}

	anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures)
	if got := blockOf(figures[0]); got != 0 {
		t.Errorf("with one step, candidacy narrowed anyway: figure went to %d, want 0", got)
	}
}

func blockTypeAt(blocks []llm.AnswerBlock, i int) string {
	if i < 0 || i >= len(blocks) {
		return "GALLERY"
	}
	return blocks[i].Type
}

// The gateway must DROP what the anchor judged unrelated — but only when it is also unplaced, because a
// placed figure has already earned its spot in the prose.
func TestUnrelatedFiguresAreDroppedNotGalleried(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("Seat the carrier board."): unitVec(0.00),
		query("Fit the cover."):          unitVec(0.02),
		"the carrier board, seated":      unitVec(0.01),
		"a login screen from page 40":    unitVec(1.50),
	}}
	blocks := []llm.AnswerBlock{
		{Type: "step", Text: "Seat the carrier board."},
		{Type: "step", Text: "Fit the cover."},
	}
	figures := []llm.Figure{
		{Label: "Figure 1", Image: "a.jpg", Caption: "the carrier board, seated"},
		{Label: "Figure 2", Image: "b.jpg", Caption: "a login screen from page 40"},
	}
	got, ok := anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures)
	if !ok {
		t.Fatal("the anchorer did not run")
	}
	for _, f := range got {
		if f.Image == "b.jpg" {
			t.Errorf("a figure about nothing in this answer was still offered: %+v", f)
		}
	}
	found := false
	for _, f := range got {
		if f.Image == "a.jpg" {
			found = true
		}
	}
	if !found {
		t.Error("the relevant figure was dropped too")
	}
}

// A figure the anchor PLACED is never dropped, whatever its score bookkeeping says — it is already in the
// prose, and removing it would leave a step pointing at nothing.
func TestAPlacedFigureIsNeverDropped(t *testing.T) {
	emb := fakeEmb{vecs: map[string][]float64{
		query("Seat the carrier board."): unitVec(0.00),
		query("Fit the cover."):          unitVec(0.02),
		"the carrier board, seated":      unitVec(0.01),
	}}
	blocks := []llm.AnswerBlock{
		{Type: "step", Text: "Seat the carrier board."},
		{Type: "step", Text: "Fit the cover."},
	}
	figures := []llm.Figure{{Label: "Figure 1", Image: "a.jpg", Caption: "the carrier board, seated"}}
	got, _ := anchorFigureBlocks(context.Background(), emb, retrieval.IntentProcedural, blocks, figures)
	if len(got) == 0 || got[0].Block == nil {
		t.Fatalf("the placed figure did not survive: %+v", got)
	}
}

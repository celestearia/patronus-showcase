// Figure anchoring — deciding WHICH step of an answer each retrieved photograph illustrates.
//
// BUSINESS PURPOSE: an FSE following a procedure needs the photo of "remove the CMOS battery" sitting on
// that step, not three steps away and not stacked beside an unrelated one. Before this, placement was
// decided two ways, both bad: the model's own [Figure N] markers, and a lexical token-overlap fallback in
// the browser. Spike 34 measured both against hand-adjudicated ground truth — markers scored 4 correct /
// 3 wrong out of 22 figures, the shipped marker-first hybrid 7/4 — and this embedding matcher scored
// 11/1 per answer, beating eight rival models including a 27B.
//
// COST IS LINEAR IN (blocks + captions), not fixed. Measured against the live embedder: ollama embeds a
// batched request's inputs SERIALLY at ~59 ms each regardless of batch size, so EmbedBatch saves HTTP
// overhead and nothing else. The spike's 0.28 s figure is a SHORT answer (~5 texts); a real 17-step
// procedure embeds 21 texts and costs ~1.2-1.6 s, which is what the gateway records as figure_anchor_ms.
//
// CRITICALITY: MEDIUM. A wrong placement actively misleads an engineer mid-procedure, which is why the
// floor is tuned for precision over recall: an unplaced figure falls to the trailing gallery (merely
// unhelpful) while a misplaced one reads as instruction. Failure is non-fatal — the caller keeps the
// answer and the client falls back to its lexical anchoring.
//
// See Docs/spikes/spike_34_figure_step_matching/README.md for the full bakeoff and the negative results.
package rag

import (
	"context"
	"regexp"
	"sort"
	"strings"
)

// FigureAnchorFloor is the cosine-SIMILARITY floor a (block, caption) pair must clear to be placed.
//
// 0.48, lowered from the 0.50 spike_34 shipped. The spike picked 0.50 for the best correct-minus-wrong on
// its 22 figures, when an answer was offered FOUR candidates and each could be spent once. Production now
// widens the candidate set and lets a figure serve several steps, and under those conditions 0.50 is
// needlessly strict: it is only 0.055 below this embedder's TRUE-PAIR MEAN of 0.555, so it was cutting
// into genuine matches, not just rejecting junk.
//
// WHY 0.48 AND NOT LOWER — "withheld" is the guard rail. On the committed ground truth:
//
//	floor   correct  wrong  withheld
//	0.50      11       1       8
//	0.48      12       2       8      <- last floor that still withholds every figure belonging nowhere
//	0.46      12       4       6
//	0.44      12       4       6
//
// Below 0.48 the withheld count falls, which means figures whose correct behaviour is to be placed NOWHERE
// start landing on steps. That is the expensive failure, so the floor stops at the last value that does
// not cause it.
//
// MEASURED LIVE at 0.48, steps illustrated: the Aspen CMOS battery procedure 4 -> 7 (every added placement
// checked against its caption — the SBC with the CPU fan connector, the fan plate, the coin cell), barcode
// reader 9 -> 10, power-up inspection 8 -> 9, clock unchanged. The odd placements that remain in those
// answers (a barcode LABEL on a cable step, the clock's first figure repeated) are present at 0.50 too:
// they come from reuse and from weak candidates, not from this number.
//
// This number is NOT portable to another embedder. It is calibrated to qwen3-embedding:0.6b, whose
// true-pair similarity averages 0.555; mxbai-embed-large averages 0.680 on the same data, where even 0.50
// would accept nearly every pair. Changing GoRAGEmbedModel requires re-deriving this constant.
const FigureAnchorFloor = 0.48

// FigureDisplayFloor is the cosine-SIMILARITY a figure must reach against SOME block to be shown at all.
//
// Separate from FigureAnchorFloor and much lower, because it answers a different question. The anchor floor
// asks "is this figure about THIS STEP?"; this asks "is it about this ANSWER AT ALL?". A figure that fails
// the first is held back from the prose but still offered in the trailing gallery. A figure that fails this
// one is not about the answer and is not shown anywhere.
//
// It exists because widening the candidate set filled that gallery with a neighbouring procedure's figures:
// the Aspen CMOS battery answer was offering four Windows clock screenshots from later pages of the same
// document.
//
// MEASURED over four live procedures, best score against any step:
//
//	answer      lowest RELEVANT figure   highest IRRELEVANT figure
//	CMOS        0.403 internal wiring    0.347 Windows desktop
//	barcode     0.487 barcode label      0.379 USB update instructions
//	power-up    0.375 internal wiring    0.285 schematic diagram
//	clock       0.658 step screenshot    0.364 login screen
//
// 0.38 sits in that gap for three of the four and removes nine irrelevant figures across them. It costs one
// marginal keep — the power-up answer's internal-wiring photo at 0.375 — which is the trade taken: a
// gallery of a neighbouring procedure's screenshots is worse than one missing wiring shot.
const FigureDisplayFloor = 0.38

// figureAnchorInstruct is the task description Qwen3-Embedding is instruction-tuned to take on the QUERY
// side ("Instruct: <task>\nQuery: <text>"). Asymmetric on purpose: blocks are queries, captions are
// documents, and the caption side stays raw. Adding it moved the spike's score from 10 correct / 5 wrong
// to 12/4 before the floor sweep; it is the single largest contributor to this matcher beating lexical
// overlap. The wording names the discriminations that actually confused it — the same part in the wrong
// direction (removing vs installing) was the most common error class.
const figureAnchorInstruct = "Given a step from an equipment repair procedure, retrieve the photograph " +
	"that shows that exact action being performed, on that exact part, in that direction (removing " +
	"versus installing)."

// captionBoilerplate strips the lead-in nearly every vision-written caption shares ("A close-up photo
// showing ...") so the vector keys on what is in the frame rather than on the fact that it is a photo.
// Every caption carrying the same 6-token preamble pulls all of them toward each other and flattens the
// very distinctions the match depends on.
//
// Alternatives are ordered LONGEST-FIRST on purpose: alternation is leftmost-first, so "photo|photograph"
// silently matched "photo" inside "Photograph" and left captions beginning "graph of ...". The spike's
// Python harness carried the same defect until this port's tests caught it.
var captionBoilerplate = regexp.MustCompile(
	`(?i)^\s*(?:a|an|the)?\s*(?:close-?up\s+)?(?:colou?r\s+)?` +
		`(?:photograph|photo|picture|image|screenshot|diagram|figure|view)\s*` +
		`(?:showing|shows|show|of|depicting|depicts|illustrating)?\s*`)

// BatchEmbedder is the optional fast path: one request for many texts. OllamaEmbedder implements it.
// AnchorFigures falls back to sequential Embed calls for any Embedder that does not (HashEmbedder in
// tests), so the seam stays model-agnostic like the rest of the retrieval path.
type BatchEmbedder interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float64, error)
}

// StripCaptionBoilerplate removes the shared "a photo showing" preamble, returning the original if that
// would leave nothing (a caption that is ONLY boilerplate still has to embed as something).
func StripCaptionBoilerplate(caption string) string {
	stripped := strings.TrimSpace(captionBoilerplate.ReplaceAllString(strings.TrimSpace(caption), ""))
	if stripped == "" {
		return caption
	}
	return stripped
}

// AnchorFigures decides which answer block each figure illustrates.
//
// Returns one entry per figure: the index into `blocks`, or -1 for "leave it in the gallery". The result
// is always len(figures) long, so the caller can index it directly.
//
// The assignment is EXCLUSIVE — at most one figure per block, at most one block per figure, strongest
// pair committed first. That constraint is not a detail: re-scored without it, letting each figure
// independently take its best block (which is what the browser used to do), the same embedder at the same
// floor falls from 11 correct / 1 wrong to 9 / 4 and stacks two or three figures onto one step. Roughly
// half the measured gain is the exclusion, not the embedder.
//
// An error means the embedder was unreachable or misbehaved; the caller should keep the answer and let
// the client fall back. It never means "no figures matched" — that is a nil-error result of all -1.
// Placement is one (figure, block) assignment from the reuse pass: the figure at Figure also illustrates
// the block at Block. Both indexes are into the caller's own slices.
type Placement struct {
	Figure int
	Block  int
}

// Anchoring is everything one pass over an answer decides about its figures.
type Anchoring struct {
	// Placed is per figure: the block it illustrates, or -1. The exclusive assignment.
	Placed []int
	// Reuse holds the extra placements for blocks the exclusive pass left bare.
	Reuse []Placement
	// Unrelated is per figure: true when it reached FigureDisplayFloor against NO block, so it is not
	// about this answer and should not be shown at all — not even in the trailing gallery.
	Unrelated []bool
}

// AnchorFigures is the EXCLUSIVE assignment, unchanged: one figure per block, one block per figure. Kept as
// its own entry point because this is the arrangement spike_34 scored at 11 correct / 1 wrong, and that
// number has to stay re-measurable against the committed ground truth.
func AnchorFigures(ctx context.Context, emb Embedder, blocks []string, figures []Figure, floor float64) ([]int, error) {
	a, err := AnchorFiguresReusing(ctx, emb, blocks, figures, floor)
	return a.Placed, err
}

// AnchorFiguresReusing returns that same exclusive assignment PLUS the extra placements for blocks it left
// bare, where a figure already placed also clears the floor. See the second pass below for why.
func AnchorFiguresReusing(ctx context.Context, emb Embedder, blocks []string, figures []Figure, floor float64) (Anchoring, error) {
	out := make([]int, len(figures))
	for i := range out {
		out[i] = -1
	}
	if emb == nil || len(blocks) == 0 || len(figures) == 0 {
		return Anchoring{Placed: out}, nil
	}
	if floor <= 0 {
		floor = FigureAnchorFloor
	}

	// Blocks are queries (instruction-prefixed), captions are documents (raw, boilerplate stripped). A
	// blank block can never be a sensible home for a photograph, so it is excluded from candidacy rather
	// than embedded — an empty string's vector is meaningless but not necessarily distant.
	texts := make([]string, 0, len(blocks)+len(figures))
	liveBlocks := make([]int, 0, len(blocks))
	for i, b := range blocks {
		if strings.TrimSpace(b) == "" {
			continue
		}
		liveBlocks = append(liveBlocks, i)
		texts = append(texts, "Instruct: "+figureAnchorInstruct+"\nQuery: "+b)
	}
	if len(liveBlocks) == 0 {
		return Anchoring{Placed: out}, nil
	}
	// A caption is the ONLY evidence a figure carries here. A blank one cannot justify a placement, and
	// embedding "" yields a vector that is arbitrary rather than distant — it can and did score above the
	// floor. Such a figure stays unplaced by construction.
	liveFigs := make([]int, 0, len(figures))
	for i, f := range figures {
		if strings.TrimSpace(f.Caption) == "" {
			continue
		}
		liveFigs = append(liveFigs, i)
		texts = append(texts, StripCaptionBoilerplate(f.Caption))
	}
	if len(liveFigs) == 0 {
		return Anchoring{Placed: out}, nil
	}

	vecs, err := embedAll(ctx, emb, texts)
	if err != nil {
		return Anchoring{Placed: out}, err
	}
	blockVecs, capVecs := vecs[:len(liveBlocks)], vecs[len(liveBlocks):]

	type pair struct {
		score float64
		fig   int
		block int // index into liveBlocks
	}
	// best[fi] is how close this figure came to ANY block — the evidence for whether it belongs to this
	// answer at all, which is a different question from whether it belongs to one step.
	best := make([]float64, len(capVecs))
	pairs := make([]pair, 0, len(capVecs)*len(blockVecs))
	for fi, cv := range capVecs {
		for bi, bv := range blockVecs {
			s := cosine(cv, bv)
			if s > best[fi] {
				best[fi] = s
			}
			if s >= floor {
				pairs = append(pairs, pair{s, fi, bi})
			}
		}
	}
	// Strongest first. Ties break on figure then block index so the result is deterministic — two runs
	// over the same answer must place figures identically or the UI flickers between refreshes.
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].score != pairs[j].score {
			return pairs[i].score > pairs[j].score
		}
		if pairs[i].fig != pairs[j].fig {
			return pairs[i].fig < pairs[j].fig
		}
		return pairs[i].block < pairs[j].block
	})
	usedBlock := make(map[int]bool, len(liveBlocks))
	for _, p := range pairs {
		if out[liveFigs[p.fig]] == -1 && !usedBlock[p.block] {
			out[liveFigs[p.fig]] = liveBlocks[p.block]
			usedBlock[p.block] = true
		}
	}

	// SECOND PASS — a figure may illustrate MORE THAN ONE step.
	//
	// The pass above is the measured one and is unchanged. It enforces both halves of exclusivity, and the
	// second half is what leaves a long procedure bare: measured on the Aspen CMOS battery answer, 13 steps
	// had only 4 with any candidate over the floor, and elsewhere one photo scored above it on two steps
	// describing the same part in opposite directions — the same frame, genuinely illustrating both. One
	// placement was allowed, so the second step showed nothing.
	//
	// So bare blocks now take the best figure they clear the floor with, even one already placed elsewhere.
	// At most one figure per block still holds, which is the half that stops two or three images stacking
	// onto one step; only the "a figure is spent once" half is lifted.
	var reuse []Placement
	for _, p := range pairs {
		if usedBlock[p.block] {
			continue
		}
		usedBlock[p.block] = true // strongest pair wins the block, exactly as above
		reuse = append(reuse, Placement{Figure: liveFigs[p.fig], Block: liveBlocks[p.block]})
	}
	// A figure that never reached the DISPLAY floor is not about this answer. Figures with no caption were
	// never candidates and are left alone — absence of evidence is not evidence of irrelevance.
	unrelated := make([]bool, len(figures))
	for i, fi := range liveFigs {
		unrelated[fi] = best[i] < FigureDisplayFloor
	}
	return Anchoring{Placed: out, Reuse: reuse, Unrelated: unrelated}, nil
}

// embedAll prefers one batched request and falls back to sequential calls. The fallback is correctness,
// not performance: it keeps AnchorFigures working against any Embedder, including the hash backend the
// parity tests use.
func embedAll(ctx context.Context, emb Embedder, texts []string) ([][]float64, error) {
	if b, ok := emb.(BatchEmbedder); ok {
		return b.EmbedBatch(ctx, texts)
	}
	out := make([][]float64, 0, len(texts))
	for _, t := range texts {
		v, err := emb.Embed(ctx, t)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

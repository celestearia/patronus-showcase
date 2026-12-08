package rag

import (
	"math"
	"testing"
)

const eps = 1e-6

func approx(a, b float64) bool { return math.Abs(a-b) < eps }

// Hand-computed against retriever.py's exact constants (w_code 3.5, w_part 2.5, w_short 1.0, b -1.5).
func TestComputeIntentAlpha(t *testing.T) {
	if a := ComputeIntentAlpha(""); a != 0.50 {
		t.Errorf("empty -> 0.50, got %v", a)
	}
	// "E-402": has_code=1, 1 word inv_len=1/ln2. logit=3.5+1.4427-1.5=3.4427 -> sigmoid .969 -> clamp 0.90.
	if a := ComputeIntentAlpha("E-402"); !approx(a, 0.90) {
		t.Errorf("error-code query should clamp to 0.90, got %v", a)
	}
	// "ASP-613": has_part=1, 1 word -> logit 2.4427 -> .920 -> clamp 0.90.
	if a := ComputeIntentAlpha("ASP-613"); !approx(a, 0.90) {
		t.Errorf("part-number query -> 0.90, got %v", a)
	}
	// concept query, 11 words, no code/part: inv_len=1/ln12=.402430, logit=-1.097570, sigmoid=.250195.
	got := ComputeIntentAlpha("how do I troubleshoot the intermittent black screen display fault now")
	if !approx(got, 0.250195) {
		t.Errorf("concept query alpha = %v, want ~0.250195", got)
	}
	// 3-word concept "reset the clock": inv_len=1/ln4=.721348, logit=-.778652, sigmoid=.314610 (short->more lexical).
	if a := ComputeIntentAlpha("reset the clock"); !approx(a, 0.314610) {
		t.Errorf("short concept alpha = %v, want ~0.314610", a)
	}
}

// Hand-computed RRF+ with alpha 0.5, k0 60. dense=[A,B], bm25=[B,C]. B is in both -> top.
func TestFuseRRFPlus(t *testing.T) {
	dense := []Hit{{ID: "A"}, {ID: "B"}}
	bm25 := []Hit{{ID: "B"}, {ID: "C"}}
	fused := FuseRRFPlus(dense, bm25, 0.5, 60)
	if len(fused) != 3 {
		t.Fatalf("want 3 fused, got %d", len(fused))
	}
	order := []string{fused[0].ID, fused[1].ID, fused[2].ID}
	if order[0] != "B" || order[1] != "A" || order[2] != "C" {
		t.Fatalf("fused order = %v, want [B A C]", order)
	}
	// B: 0.5/(60+1) + 0.5/(60+2) = 0.5/61 + 0.5/62.
	wantB := 0.5/61 + 0.5/62
	if !approx(fused[0].RRFScore, wantB) {
		t.Errorf("B RRF+ = %v, want %v", fused[0].RRFScore, wantB)
	}
	// missing rank -> 999: A dense rank 1, bm25 999.
	wantA := 0.5/(60+999) + 0.5/(60+1)
	if !approx(fused[1].RRFScore, wantA) {
		t.Errorf("A RRF+ = %v, want %v", fused[1].RRFScore, wantA)
	}
	if FuseRRFPlus(nil, nil, 0.5, 60) != nil {
		t.Error("empty inputs -> nil/empty")
	}
}

// MMR must prefer a diverse chunk over a near-duplicate even when the duplicate has higher relevance.
func TestSelectMMRPrefersDiversity(t *testing.T) {
	a := Hit{ID: "A", Vector: []float64{1, 0}, RRFScore: 0.030}
	b := Hit{ID: "B", Vector: []float64{1, 0.01}, RRFScore: 0.029} // ~identical to A
	c := Hit{ID: "C", Vector: []float64{0, 1}, RRFScore: 0.020}    // diverse, lower relevance
	sel := SelectMMRContext([]Hit{a, b, c}, 0.75, 2)
	if len(sel) != 2 || sel[0].ID != "A" || sel[1].ID != "C" {
		t.Fatalf("MMR should pick [A C] (diverse), got %v", []string{sel[0].ID, sel[1].ID})
	}
	if SelectMMRContext(nil, 0.75, 5) != nil {
		t.Error("empty candidates -> nil")
	}
}

func TestVerifyGrounding(t *testing.T) {
	ctx := []Hit{{Text: "reset the aspen clock open settings then resync and powercycle the unit known firmware issue"}}
	// fully supported answer
	g, f := VerifyGrounding("Reset the Aspen clock open Settings. Then resync and powercycle the unit.", ctx, 0.4)
	if !g || !approx(f, 1.0) {
		t.Errorf("supported answer: grounded=%v fraction=%v, want true/1.0", g, f)
	}
	// off-context answer
	g, f = VerifyGrounding("The capital of France is Paris and the Eiffel Tower is tall", ctx, 0.4)
	if g || f != 0.0 {
		t.Errorf("off-context: grounded=%v fraction=%v, want false/0.0", g, f)
	}
	// degenerate
	if g, f := VerifyGrounding("", ctx, 0.4); !g || f != 1.0 {
		t.Errorf("empty answer -> (true,1.0), got (%v,%v)", g, f)
	}
	if g, f := VerifyGrounding("anything here", nil, 0.4); g || f != 0.0 {
		t.Errorf("no context -> (false,0.0), got (%v,%v)", g, f)
	}
}

func TestCosineAndPairSim(t *testing.T) {
	if !approx(cosine([]float64{1, 0}, []float64{1, 0}), 1.0) {
		t.Error("identical cosine != 1")
	}
	if cosine([]float64{0, 0}, []float64{1, 1}) != 0 {
		t.Error("zero vector cosine != 0")
	}
	// negative cosine clamps to 0 in pairSimilarity (opposite = not redundant).
	if s := pairSimilarity(Hit{Vector: []float64{1, 0}}, Hit{Vector: []float64{-1, 0}}); s != 0 {
		t.Errorf("opposite vectors pairSim = %v, want 0 (clamped)", s)
	}
	// Jaccard fallback when no vectors.
	s := pairSimilarity(Hit{Text: "a b c"}, Hit{Text: "b c d"})
	if !approx(s, 2.0/4.0) { // intersection {b,c}=2, union {a,b,c,d}=4
		t.Errorf("jaccard = %v, want 0.5", s)
	}
}

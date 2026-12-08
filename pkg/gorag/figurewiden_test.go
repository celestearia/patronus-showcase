package gorag

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// A store holding one document's figures, each with a distinct caption and vector.
func widenStore(n int) *rag.Store {
	rows := []rag.Hit{{ID: "doc:m#0", DocID: "doc:m", Source: "document", Text: "body", Vector: []float64{1, 0, 0}}}
	for i := 0; i < n; i++ {
		theta := float64(i) * 0.01 // nearer first, so FiguresNearVec has a stable order
		rows = append(rows, rag.Hit{
			ID: "doc:m#fig" + itoaT(i), DocID: "doc:m", Source: "document.figure",
			Image: "img-" + itoaT(i) + ".jpg", Title: "Manual",
			Text:   "A photo showing bench detail number " + itoaT(i),
			Vector: []float64{math.Cos(theta), math.Sin(theta), 0},
		})
	}
	return &rag.Store{Rows: rows}
}

func itoaT(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func stepsOf(n int) []llm.AnswerBlock {
	out := []llm.AnswerBlock{{Type: "summary", Text: "do the job"}}
	for i := 0; i < n; i++ {
		out = append(out, llm.AnswerBlock{Type: "step", Text: "step " + itoaT(i)})
	}
	return out
}

func retrievedFigures(n int) []llm.Figure {
	out := make([]llm.Figure, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, llm.Figure{Label: "Figure " + itoaT(i+1), Image: "img-" + itoaT(i) + ".jpg",
			Caption: "A photo showing bench detail number " + itoaT(i)})
	}
	return out
}

// THE POINT: a long procedure could never show more than the four figures retrieval attached, because that
// constant is a RETRIEVAL budget and raising it changes which documents are retrieved. Widening here offers
// the anchor more candidates from the answer's own document, after the answer exists.
func TestWideningOffersMoreCandidatesOnALongProcedure(t *testing.T) {
	r := &Runtime{store: widenStore(20), emb: fakeEmb{vecs: map[string][]float64{}}}
	figures := retrievedFigures(4)
	got := r.widenFigureCandidates(context.Background(), "how do I do the job?", stepsOf(13),
		[]string{"doc:m#fig0", "doc:m#0"}, figures)

	if len(got) <= len(figures) {
		t.Fatalf("widening added nothing: %d candidates", len(got))
	}
	if len(got) > displayFigureBudget {
		t.Errorf("widening produced %d candidates, over the %d budget", len(got), displayFigureBudget)
	}
	seen := map[string]bool{}
	for i, f := range got {
		if f.Image == "" || seen[f.Image] {
			t.Errorf("candidate %d is empty or a duplicate: %+v", i, f)
		}
		seen[f.Image] = true
		if strings.TrimSpace(f.Caption) == "" {
			t.Errorf("candidate %d has no caption, so the anchor cannot judge it", i)
		}
		if want := "Figure " + itoaT(i+1); f.Label != want {
			t.Errorf("candidate %d has label %q, want %q — labels must stay contiguous", i, f.Label, want)
		}
	}
	// The four retrieval chose must survive, and lead.
	for i, f := range retrievedFigures(4) {
		if got[i].Image != f.Image {
			t.Errorf("retrieved figure %d was displaced: %q != %q", i, got[i].Image, f.Image)
		}
	}
}

// One figure per block is the anchor's rule, so candidates beyond the step count buy nothing and cost
// ~59ms each. A short answer must not pay for them.
func TestWideningIsBoundedByTheStepCount(t *testing.T) {
	r := &Runtime{store: widenStore(20), emb: fakeEmb{vecs: map[string][]float64{}}}
	for _, steps := range []int{0, 1, 3, 5} {
		got := r.widenFigureCandidates(context.Background(), "q", stepsOf(steps),
			[]string{"doc:m#fig0"}, retrievedFigures(4))
		if len(got) > max(steps, 4) {
			t.Errorf("%d steps produced %d candidates — more than the steps that could hold them", steps, len(got))
		}
	}
}

// FAIL-OPEN: every reason the widening cannot run must leave exactly what retrieval chose, because a
// missing extra image is cosmetic and a lost answer is not.
func TestWideningFailsOpen(t *testing.T) {
	base := retrievedFigures(4)
	for _, tc := range []struct {
		name  string
		r     *Runtime
		chunk []string
	}{
		{"no store", &Runtime{emb: fakeEmb{}}, []string{"doc:m#fig0"}},
		{"no embedder", &Runtime{store: widenStore(20)}, []string{"doc:m#fig0"}},
		{"embedder refuses", &Runtime{store: widenStore(20), emb: fakeEmb{err: errors.New("down")}}, []string{"doc:m#fig0"}},
		{"no figure chunk to name the document", &Runtime{store: widenStore(20), emb: fakeEmb{}}, []string{"doc:m#0"}},
		{"no chunks at all", &Runtime{store: widenStore(20), emb: fakeEmb{}}, nil},
	} {
		got := tc.r.widenFigureCandidates(context.Background(), "q", stepsOf(13), tc.chunk, base)
		if len(got) != len(base) {
			t.Errorf("%s: returned %d figures, want the %d retrieval chose", tc.name, len(got), len(base))
		}
	}
	// ...and an answer with no figures at all stays that way rather than gaining invented ones.
	r := &Runtime{store: widenStore(20), emb: fakeEmb{}}
	if got := r.widenFigureCandidates(context.Background(), "q", stepsOf(13), []string{"doc:m#fig0"}, nil); len(got) != 0 {
		t.Errorf("an answer with no figures gained %d", len(got))
	}
}

// The document is read off the chunk ids, so the shape of those ids is load-bearing.
func TestPrimaryFigureDocIsReadFromTheChunkIDs(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		in         []string
	}{
		{"figure chunk", "doc:m", []string{"doc:m#fig3"}},
		{"skips text chunks", "doc:m", []string{"sfcase:1#0", "doc:m#0", "doc:m#fig7"}},
		{"none present", "", []string{"doc:m#0", "sfcase:1#2"}},
		{"empty", "", nil},
		{"malformed leading marker", "", []string{"#fig0"}},
	} {
		if got := primaryFigureDoc(tc.in); got != tc.want {
			t.Errorf("%s: primaryFigureDoc(%v) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

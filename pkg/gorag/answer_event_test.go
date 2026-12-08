package gorag

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/obs"
	"patronus/pkg/rag"
	"patronus/pkg/retrieval"
)

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func emitted(t *testing.T, fn func(ctx context.Context)) string {
	t.Helper()
	var buf syncBuf
	obs.SetOutput(&buf)
	fn(context.Background())
	return buf.String()
}

// The event must fire on EVERY exit, not just the happy one. A refusal that took four seconds is the
// most interesting line in the file, and an emitter that only ran on success would omit it.
func TestAnswerEventFiresOnEveryOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		res    rag.AnswerResult
		answer llm.Answer
		err    error
		want   []string
	}{
		"success":  {rag.AnswerResult{Grounding: 0.8}, llm.Answer{Confidence: "high"}, nil, []string{"answer.complete", "confidence=high", "grounding=0.8"}},
		"refused":  {rag.AnswerResult{Refused: true}, llm.Answer{Confidence: "refusal"}, nil, []string{"answer.complete", "refused=true"}},
		"warded":   {rag.AnswerResult{Warded: true}, llm.Answer{}, nil, []string{"answer.complete", "warded=true"}},
		"clarify":  {rag.AnswerResult{Clarify: true}, llm.Answer{}, nil, []string{"answer.complete", "clarify=true"}},
		"drafted":  {rag.AnswerResult{Drafted: true}, llm.Answer{Confidence: "model_only"}, nil, []string{"answer.complete", "drafted=true"}},
		"error":    {rag.AnswerResult{}, llm.Answer{}, errors.New("boom"), []string{"answer.failed", "err="}},
		"zero res": {rag.AnswerResult{}, llm.Answer{}, nil, []string{"answer.complete", "intent=procedural"}},
	} {
		t.Run(name, func(t *testing.T) {
			res, answer := tc.res, tc.answer
			out := emitted(t, func(ctx context.Context) {
				emitAnswerEvent(ctx, retrieval.IntentProcedural, false, &res, &answer, tc.err)
			})
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("want %q in: %s", want, out)
				}
			}
		})
	}
}

// An absent stage and a zero stage mean different things: "the reranker was off" versus "the reranker
// was instant". Emitting zeros for stages that never ran would erase that distinction.
func TestOnlyStagesThatRanAreEmitted(t *testing.T) {
	res := rag.AnswerResult{Stages: map[string]int64{
		rag.StageEmbed:        44,
		rag.StageFigureAnchor: 213,
	}}
	answer := llm.Answer{Confidence: "high"}
	out := emitted(t, func(ctx context.Context) {
		emitAnswerEvent(ctx, retrieval.IntentProcedural, false, &res, &answer, nil)
	})
	if !strings.Contains(out, "embed_ms=44") || !strings.Contains(out, "figure_anchor_ms=213") {
		t.Errorf("a recorded stage was lost: %s", out)
	}
	if strings.Contains(out, "rerank_ms") {
		t.Errorf("a stage that never ran was emitted as zero: %s", out)
	}
}

// An unmapped stage name must be skipped silently rather than offered to obs, which would drop it and
// inflate the drop counter — turning a real signal ("a caller is losing a field") into noise.
func TestUnmappedStageDoesNotInflateTheDropCounter(t *testing.T) {
	res := rag.AnswerResult{Stages: map[string]int64{"invented_stage": 5, rag.StageEmbed: 1}}
	answer := llm.Answer{Confidence: "high"}
	before := obs.Dropped()
	out := emitted(t, func(ctx context.Context) {
		emitAnswerEvent(ctx, retrieval.IntentProcedural, false, &res, &answer, nil)
	})
	if got := obs.Dropped() - before; got != 0 {
		t.Errorf("an unmapped stage caused %d drops; it should be skipped before reaching obs", got)
	}
	if strings.Contains(out, "invented_stage") {
		t.Errorf("an unmapped stage was emitted: %s", out)
	}
	if !strings.Contains(out, "embed_ms=1") {
		t.Errorf("the mapped stage alongside it was lost: %s", out)
	}
}

// The placed/withheld split is the health signal for the spike_34 matcher: a run of answers with
// everything withheld means the floor has drifted relative to the corpus.
func TestFigureCountsSplitPlacedFromWithheld(t *testing.T) {
	zero, two := 0, 2
	answer := llm.Answer{Figures: []llm.Figure{
		{Label: "Figure 1", Block: &zero},
		{Label: "Figure 2"},
		{Label: "Figure 3", Block: &two},
	}}
	res := rag.AnswerResult{}
	out := emitted(t, func(ctx context.Context) {
		emitAnswerEvent(ctx, retrieval.IntentProcedural, false, &res, &answer, nil)
	})
	for _, want := range []string{"figures=3", "figures_placed=2", "figures_withheld=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in: %s", want, out)
		}
	}
	// Block index 0 is a REAL placement, not an absent one — a nil check that used the zero value would
	// silently count the first block as withheld.
	placed, withheld := figureCounts(answer.Figures)
	if placed != 2 || withheld != 1 {
		t.Errorf("figureCounts = (%d, %d), want (2, 1)", placed, withheld)
	}
}

// Called from a defer on a path that returned early, so a nil answer is normal, not exceptional.
func TestEmitToleratesANilAnswer(t *testing.T) {
	res := rag.AnswerResult{RetrievalMS: 10}
	out := emitted(t, func(ctx context.Context) {
		emitAnswerEvent(ctx, retrieval.IntentProcedural, false, &res, nil, nil)
	})
	if !strings.Contains(out, "answer.complete") {
		t.Fatalf("no event emitted for a nil answer: %s", out)
	}
	if strings.Contains(out, "confidence=") {
		t.Errorf("confidence was emitted without an answer to read it from: %s", out)
	}
}

// The guard is upstream, but this asserts the EVENT cannot become a leak by accretion — every field it
// adds must be a count, a flag, a bounded score, or a closed token.
func TestAnswerEventCarriesNoContentEvenWhenTheResultDoes(t *testing.T) {
	const secret = "A close-up photo showing the coin cell holder"
	res := rag.AnswerResult{
		Answer:     secret,
		Thought:    secret,
		Chunks:     []string{"sfcase:00071234", secret},
		Advisories: []string{secret},
		Grounding:  0.5,
	}
	answer := llm.Answer{
		Confidence: "high",
		Figures:    []llm.Figure{{Label: "Figure 1", Caption: secret, Image: "case_00071234.jpg"}},
		Blocks:     []llm.AnswerBlock{{Type: "step", Text: secret}},
	}
	out := emitted(t, func(ctx context.Context) {
		emitAnswerEvent(ctx, retrieval.IntentProcedural, false, &res, &answer, nil)
	})
	for _, forbidden := range []string{"coin cell", "00071234", secret} {
		if strings.Contains(out, forbidden) {
			t.Errorf("LEAK: %q reached the answer event: %s", forbidden, out)
		}
	}
	// The counts derived from that content must still be there — the point is to keep the signal.
	if !strings.Contains(out, "hits=2") || !strings.Contains(out, "advisories=1") {
		t.Errorf("counts derived from the content were lost: %s", out)
	}
}

// Every intent must produce an emittable token; a new intent whose string form is not enum-shaped would
// silently lose the field that makes the whole event filterable.
func TestEveryIntentIsEmittable(t *testing.T) {
	for _, intent := range []retrieval.PromptIntent{
		retrieval.IntentProcedural, retrieval.IntentDocumentQA, retrieval.IntentCaseQuery,
		retrieval.IntentEmailDraft, retrieval.IntentProseGeneration,
	} {
		res, answer := rag.AnswerResult{}, llm.Answer{Confidence: "high"}
		out := emitted(t, func(ctx context.Context) {
			emitAnswerEvent(ctx, intent, false, &res, &answer, nil)
		})
		if !strings.Contains(out, "intent="+string(intent)) {
			t.Errorf("intent %q was dropped — it is not enum-shaped: %s", intent, out)
		}
	}
}

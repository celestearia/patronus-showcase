package gorag

import (
	"context"
	"log/slog"

	"patronus/pkg/llm"
	"patronus/pkg/obs"
	"patronus/pkg/rag"
	"patronus/pkg/retrieval"
)

// BUSINESS PURPOSE: one structured record per answer, so "why was that answer wrong, or slow?" has an
// answer after the fact. It carries what the answer WAS (intent, confidence, whether it refused, warded,
// clarified or drafted), what retrieval found (hit count, grounding score, figures placed versus
// withheld), and where the time went (per stage). Joined to the access log by request id.
//
// CRITICALITY: LOW — emitting never changes an answer. Every field is a count, a flag, a bounded score,
// or a closed-vocabulary token; pkg/obs drops anything else, so this cannot become a leak by accretion.
//
// DEPENDENCIES: pkg/obs for the guarded sink, pkg/rag for the stage names and result shape.

// emitAnswerEvent records the outcome of one answer. Called from a defer, so it must tolerate a
// half-built result: an early return leaves res zero-valued and answer empty, which is exactly the case
// worth recording.
func emitAnswerEvent(ctx context.Context, intent retrieval.PromptIntent, think bool,
	res *rag.AnswerResult, answer *llm.Answer, err error) {
	attrs := []slog.Attr{
		obs.Enum("intent", string(intent)),
		obs.Flag("think", think),
		obs.Count("retrieval_ms", int(res.RetrievalMS)),
		obs.Count("generation_ms", int(res.GenerationMS)),
		obs.Count("hits", len(res.Chunks)),
		obs.Score("grounding", res.Grounding),
		obs.Flag("refused", res.Refused),
		obs.Flag("warded", res.Warded),
		obs.Flag("clarify", res.Clarify),
		obs.Flag("drafted", res.Drafted),
		obs.Count("advisories", len(res.Advisories)),
	}
	// Stage breakdown. Only stages that actually ran appear, so a reader can tell "the reranker was off"
	// from "the reranker was instant" — an absent key and a zero mean different things.
	for name, ms := range res.Stages {
		if key, ok := stageKeys[name]; ok {
			attrs = append(attrs, obs.Count(key, int(ms)))
		}
	}
	if answer != nil {
		placed, withheld := figureCounts(answer.Figures)
		attrs = append(attrs,
			obs.Enum("confidence", nonEmpty(answer.Confidence, "none")),
			obs.Count("figures", len(answer.Figures)),
			obs.Count("figures_placed", placed),
			obs.Count("figures_withheld", withheld),
			obs.Flag("figures_anchored", answer.FiguresAnchored),
		)
	}
	if err != nil {
		// An answer that failed outright is the most interesting one in the file.
		obs.Error(ctx, "answer.failed", append(attrs, obs.Err(err))...)
		return
	}
	obs.Info(ctx, "answer.complete", attrs...)
}

// stageKeys maps rag's stage names to the allowlisted log keys. An unmapped stage is skipped rather than
// emitted under its raw name — pkg/obs would drop it anyway, and skipping keeps the drop counter honest
// as a signal of real mistakes rather than of this loop.
var stageKeys = map[string]string{
	rag.StageEmbed:        "embed_ms",
	rag.StageRerank:       "rerank_ms",
	rag.StageFigureAnchor: "figure_anchor_ms",
	rag.StageCondense:     "condense_ms",
	rag.StageReflex:       "reflex_ms",
}

// figureCounts splits figures into those the gateway anchored to a block and those left for the gallery.
// The ratio is the health signal for the spike_34 matcher: a run of answers with everything withheld
// means the floor has drifted relative to the corpus.
func figureCounts(figures []llm.Figure) (placed, withheld int) {
	for _, f := range figures {
		if f.Block != nil {
			placed++
			continue
		}
		withheld++
	}
	return placed, withheld
}

func nonEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

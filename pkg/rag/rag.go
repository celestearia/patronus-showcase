// Retrieval-augmented generation orchestration — 1:1 port of the rag.py answer path.
//
// BUSINESS PURPOSE: the FSE-facing answer step — retrieve with Intent-Aware RRF+ and MMR behind the
// guardrail gate, generate grounded ONLY in the retrieved context, ward-check, then verify grounding.
// Facts come from retrieval, not model memory. The UI-only branches (figures/entities/disclosure) are
// out of this benchmark port's scope by design — retrieval + generation parity is what's measured.
// CRITICALITY: HIGH.
package rag

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"patronus/pkg/source"
)

// Constants — verbatim from rag.py.
const (
	rrfK0                = 60
	mmrLambda            = 0.75
	groundingRefuseFloor = 0.4
	// caseScopeWhere is the scope token callers pass ("cases"), kept as the literal Salesforce label for
	// backward compatibility: every existing caller, benchmark and saved query passes "salesforce.case", and
	// the shipped corpus stores exactly that. sourceInScope widens it to every case-kind source, so a Zendesk
	// ticket answers a case-scoped query without any caller changing.
	caseScopeWhere = "salesforce.case"
	defaultK       = 5
)

// AnswerResult mirrors rag.answer's return dict (the fields a benchmark and the gateway consume).
type AnswerResult struct {
	Answer string `json:"answer"`
	// Thought is the model's reasoning trace, split from the answer (splitThought) BEFORE the ward + grounding
	// gates so it never counts toward grounding. Non-empty only when reasoning ("think") is on. The gateway
	// maps it to llm.Answer.Thought for the ThoughtAccordion.
	Thought string `json:"thought,omitempty"`
	Refused bool   `json:"refused"`
	Reason  string `json:"reason"`
	// RetrievalMS / GenerationMS: per-stage wall time (spike_29) — retrieval (search+rerank+context build) vs the
	// model call — so the gateway can log where TTFT goes (prompt-eval dominates). 0 on early returns before gen.
	RetrievalMS  int64 `json:"-"`
	GenerationMS int64 `json:"-"`
	// Stages breaks RetrievalMS down further (embed, rerank) and adds work done outside it
	// (figure_anchor). Sums, not contiguous spans: a stage that runs per path is counted per run, which
	// is its honest total cost for the answer. nil when nothing was collected.
	Stages  map[string]int64 `json:"-"`
	Warded  bool             `json:"warded"`
	Drafted bool             `json:"drafted"` // prose_generation: generated, NOT grounded — the caller must mark it
	// Advisories: rule breaches CheckAnswerAdvisories found in the generated text — an answer that instructs a
	// customer to work on the instrument, or commits Acme to something. The answer is still returned (the
	// engineer needs to see what was said); the caller surfaces these as a note and lowers confidence.
	Advisories []string `json:"advisories,omitempty"`
	// Deduced: the answer is a grounded INFERENCE from the retrieved context, not a directly-stated fact — the
	// model emitted DeducedSentinel and it was stripped before grounding. Still passes VerifyGrounding (an
	// inference that strays from the context is refused); the caller marks it "medium confidence — verify".
	Deduced bool `json:"deduced"`
	// Clarify: the router is asking follow-up questions instead of answering (under-specified + ambiguous
	// retrieval). ClarifyQuestions carries the templated prompts; ClarifyInstruments carries the ambiguous
	// instruments as STRUCTURED data in the retrieval-frequency order NeedsClarification found them — so the
	// client renders chips from data, not by parsing a question string. No generation ran.
	Clarify            bool     `json:"clarify"`
	ClarifyQuestions   []string `json:"clarify_questions,omitempty"`
	ClarifyInstruments []string `json:"clarify_instruments,omitempty"`
	// SharedPlatform: the clarify was SUPPRESSED because the question is a shared Windows/UI procedure, uniform
	// across the Arbor flow line (spike_19). ApplicableInstruments is that line — the client shows an
	// "Applies to all Arbor flow instruments (Aspen/Spruce/Ginkgo/Vine)" badge so the answer's scope is explicit.
	SharedPlatform        bool       `json:"shared_platform,omitempty"`
	ApplicableInstruments []string   `json:"applicable_instruments,omitempty"`
	Citations             []Citation `json:"citations"`
	// Figures are the retrieved image assets whose labels ("Figure 1"...) match the [Figure N] markers the
	// generation prompt asked the model to place inline. Built from the SAME figureRefs(hits) the prompt uses,
	// so a [Figure 2] in Answer maps to this list's "Figure 2". The caller (gateway) maps them to the browser
	// envelope; the client anchors each image at its marker. Empty => no figures retrieved.
	Figures []Figure `json:"figures,omitempty"`
	// Table is a grounded, verbatim table lifted from a retrieved chunk (if a useful one was retrieved) — the
	// gateway may surface it in the client's Canvas. Never model-constructed. nil => no table to show.
	Table     *Table   `json:"table,omitempty"`
	Grounding float64  `json:"grounding"`
	Chunks    []string `json:"chunks"` // retrieved chunk IDs — the parity comparison key
	Retrieved []Retr   `json:"retrieved"`
}

// Figure is a retrieved image surfaced to the caller, aligned by Label with the [Figure N] markers in Answer.
type Figure struct {
	Label   string // "Figure 1" — matches the [Figure N] marker the model placed in the prose
	Image   string // asset filename (the client resolves it through /api/asset)
	Caption string // the vision description (the client truncates inline)
	Title   string // source document title, shown as provenance
}

// QueryMode carries the intent router's per-intent retrieval + grounding policy into the answer path. It is
// how pkg/gorag threads an intent down WITHOUT pkg/rag importing pkg/retrieval (which would be a cycle).
//   - Scope: source filter — "" (whole corpus), "salesforce.case" (cases), "document" (docs incl. figures).
//   - GroundingFloor: refusal floor; <=0 uses the default (0.4). document_qa relaxes it (paraphrased
//     multi-section summaries have lower lexical overlap → false "ungrounded" refusals otherwise).
//   - BypassGrounding: prose_generation skips the grounding gate entirely (drafting is not a retrieval
//     question) and the result is flagged Drafted so the caller can mark it "not from your documents".
type QueryMode struct {
	Scope           string
	GroundingFloor  float64
	BypassGrounding bool
	// AllowContactPII permits contact PII (email addresses, phone numbers) to remain in the answer. Set by gorag
	// from the deployment audience — true ONLY for the authenticated internal audience. The zero value is false,
	// so any mode built without setting it scrubs (fail-closed). See guardrails.ScrubOutput.
	AllowContactPII bool
	PromptStyle     string // selects the LLM envelope per intent (see ollama.systemForStyle); "" = procedural
	Clarifiable     bool   // procedural/document_qa: ask a follow-up when instrument-ambiguous (clarify gate)
	// ClarifyClassifier, when set, is consulted on a would-clarify low-hardware question to rescue a GENERAL
	// technique/concept question from a needless clarify (spike_21). Set by gorag (owns the LLM client); nil =
	// heuristic gate only. Fail-open + hardware-gated, so it never un-clarifies a mechanical fault.
	ClarifyClassifier ClarifyClassifier
	// JailbreakClassifier, when set, enables the server-side injection ward (pkg/rag/injection.go):
	// RetrieveContext screens the question with the regex layer + this semantic classifier BEFORE retrieval
	// and generation, returning the [[PROTEGO]] ward on a detected attempt. Set by gorag when
	// PATRONUS_JAILBREAK_MODEL is configured; nil = the prior behavior (the answer model's self-ward only).
	// Fail-open: it only wards on an explicit verdict, never on a model error.
	JailbreakClassifier func(ctx context.Context, query string) (jailbreak bool, ok bool)
	// RetrievalQuery, when non-empty, is the string used for the SEARCH (dense/BM25/rerank/lexical-rescue)
	// instead of the caller's question — while generation still runs on the original question. Email drafting
	// sets it to the resolved topic so "write an email about the above answer" retrieves the right documents
	// rather than the unrelated case the literal words match. Applied only AFTER the input gate runs on the
	// real question, so the prompt is still ward/injection-checked. Empty = retrieve on the question (default).
	RetrievalQuery string
	// ContextFn optionally rewrites the retrieved context before generation — e.g. procedural clusters the
	// hits into surface-facet paths (multi-path). nil = use the base context. Set by retrieval.ModeForIntent
	// so pkg/rag never imports pkg/retrieval (the closure lives on the retrieval side).
	ContextFn func(query string, hits []Hit, base string) string
	// Rerank, when non-nil, switches retrieval to the hierarchical path (spike 16): a deep dense search →
	// route to the nearest documents → rerank that small pool with a cross-encoder. Set by gorag (which owns
	// the worker HTTP client) only when reranking is enabled AND for the intents it helps (procedural /
	// document_qa) — never case-number lookups, which depend on the lexical-rescue path. nil = the normal path.
	Rerank RerankFn
	// AttachFigures, on the NON-reranked path, appends the topic document's figures to the hits (a deep dense
	// pool + WithNearestFigures — the same same-doc selection the answer path uses). Email drafting sets it so a
	// "draft an email about the clock fix" carries the relevant screenshots as attachments (emails don't emit
	// [Figure N] markers, so they ride along, never inline). The reranked path already attaches figures.
	AttachFigures bool
	// ExplicitScope, when non-nil, forces retrieval strictly within the resolved scope (e.g. from scoped_entity).
	ExplicitScope *ResolvedScope
	// HierTextK replaces the const hierTextK when > 0. NOTE it is a FLOOR, not a cap: the effective count is
	// max(k, HierTextK), so it can only WIDEN the reranked text context beyond the request's k — setting it BELOW
	// k is a measured no-op (spike_29 §9.1). Widening trades TTFT (prompt-eval is the cost) for completeness, so
	// tune it behind the golden fact-recall + multi-method gates. Set by gorag from PATRONUS_HIER_TEXT_K.
	HierTextK int
}

const (
	hierDepth    = 300 // dense depth for Stage-1 routing (chunks considered for doc max-pool + pool)
	hierTopDocs  = 5   // documents routed to (spike 16 measurement)
	hierPoolSize = 30  // candidate pool size handed to the Stage-2 reranker
	// hierTextK: reranked text chunks kept for generation. Wider than the display k so a procedure with more
	// than one method (e.g. the clock's manual Date/Time vs NTP sync) keeps BOTH in context — pure-relevance
	// rerank has no MMR diversity, so a too-tight cut collapses alternatives into just the top method. STAYS 8:
	// a spike_29 §7.2 A/B briefly cut it to 6 on golden fact-recall evidence, but that set is fact-QA and cannot
	// detect this failure mode (fact-recall was identical at K=5/6/8). A targeted multi-method/multi-step test
	// then showed K=6 DROPPING real procedural content — a power-button recovery sequence, login steps, a
	// [Figure N] anchor, and an explicit "alternatively, if the system is already powered up…" caveat. Exactly
	// what 8 exists to protect. Tune per-deployment with PATRONUS_HIER_TEXT_K, but do not lower the default
	// without a multi-method procedural gate.
	hierTextK = 8
)

// sourceInScope reports whether a chunk's source is inside the retrieval scope. "" = whole corpus. An exact
// match scopes to one source ("salesforce.case"); a prefix scope like "document" also matches its
// sub-sources ("document.figure"), so a document_qa scope reaches document figures too. Backward-compatible:
// an exact source name still matches itself, so existing "salesforce.case" callers are unchanged.
//
// A CASE SCOPE MEANS "THE TICKETING SYSTEMS", NOT "SALESFORCE". The scope token callers pass stays the
// Salesforce label — every existing caller, benchmark and saved query uses it, and the shipped corpus stores
// exactly that — so the widening happens here instead: any case-kind source satisfies a case scope. This is
// a NO-OP on the shipped corpus, which holds no other ticket source (measured: the only case label present
// is salesforce.case), and it is what makes a Zendesk or GLPI corpus answerable without changing a caller.
//
// The parameter is chunkSource, not source, because this file imports the package named source.
func sourceInScope(chunkSource, scope string) bool {
	if scope == "" || chunkSource == scope || strings.HasPrefix(chunkSource, scope+".") {
		return true
	}
	if scope == caseScopeWhere {
		kind, known := source.KindOfSource(chunkSource)
		return known && kind == source.KindCase
	}
	return false
}

// Retr is the compact "what retrieval returned" view (rag._retrieved).
type Retr struct {
	CaseNumber string  `json:"case_number"`
	ID         string  `json:"id"`
	Distance   float64 `json:"distance"`
	Snippet    string  `json:"snippet"`
}

// RetrieveContext runs the shared retrieval + guardrail gate: input gate → dense search → retrieval gate
// (on the DENSE leg, before fusion reorders) → BM25 → RRF+ → MMR → context string. Returns a refusal
// (non-nil) OR the selected hits + context. deepSearch=false scopes to cases; true = whole corpus.
func RetrieveContext(ctx context.Context, store *Store, bm25 *BM25, emb Embedder,
	question string, k int, mode QueryMode) (*AnswerResult, []Hit, string, error) {
	if gate := CheckInput(question); !gate.Allowed {
		return refused(gate, nil), nil, "", nil
	}
	// Boundary gate: a blatantly out-of-domain question (creative writing, trivia, homework) gets a clean
	// domain refusal before any embedding/retrieval, instead of a forced answer on a coincidental keyword.
	// Conservative by design (see CheckDomain) so it never refuses a genuine service question.
	if gate := CheckDomain(question); !gate.Allowed {
		return refused(gate, nil), nil, "", nil
	}
	// Server-side injection ward (defense in depth): screen for a jailbreak / prompt-injection attempt BEFORE
	// any retrieval or generation and raise the same [[PROTEGO]] ward the answer model would via its panic
	// button — so an attempt never reaches the expensive path, and a direct /api/chat call (bypassing the
	// browser regex) is still screened. Regex first (cheap, deterministic — the browser ward, ported), then the
	// semantic classifier for paraphrases. Fail-open: the classifier wards only on an explicit verdict, so its
	// error/absence leaves the answer model's own self-ward as the backstop. Enabled by PATRONUS_JAILBREAK_MODEL.
	// Screens the RAW question, before canonicalization.
	if mode.JailbreakClassifier != nil {
		warded := LooksLikeInjection(question)
		if !warded {
			if jb, ok := mode.JailbreakClassifier(ctx, question); ok && jb {
				warded = true
			}
		}
		if warded {
			return &AnswerResult{Warded: true}, nil, "", nil
		}
	}
	// Canonicalize informal entity shorthand (e.g. "case 2824" -> "Case 00002824", "memo 17" -> "MEMO-17")
	// against the loaded corpus registry so BM25, scope resolution, and vector search all hit exact indexed terms.
	// Runs on the FULL question, before the cap below, so a reference anywhere in a long paste is canonicalized.
	if store != nil {
		question = store.Entities().NormalizeQueryEntities(question)
	}
	// Bound the text RETRIEVAL works from. A long prompt is answered, not refused (see CapRetrievalQuery): the
	// engineer's full text still reaches generation, because answerWith holds its own copy of `question` and
	// everything below this line is retrieval.
	//
	// AFTER normalization, not before, because normalization GROWS the text it rewrites ("case 2824" ->
	// "Case 00002824", +4 chars each). Capping first and normalizing second let a prompt that is mostly case
	// shorthand — a pasted list of cases, which is a real thing to paste — expand back past the embedder's
	// window, losing the one guarantee the cap exists to make. The ward and the injection screen above still
	// see every character of the original: an instruction smuggled into the middle of a pasted log is exactly
	// what they are for.
	question = CapRetrievalQuery(question)
	// Grounded scoped retrieval: if explicit scope is provided or the query names a REAL doc/case ("in memo 17…", "case 3300…"),
	// search WITHIN that entity instead of the whole corpus — the single-shot vector otherwise drowns a small
	// doc's few chunks under thousands of generic ones. Skipped for email drafting (AttachFigures owns its own
	// topic/figure retrieval). The post-generation grounding gate still runs, so scoping never fabricates.
	if !mode.AttachFigures {
		var sc ResolvedScope
		var hasScope bool
		if mode.ExplicitScope != nil {
			sc = *mode.ExplicitScope
			hasScope = true
		} else if s, ok := store.Entities().ResolveScope(question); ok {
			sc = s
			hasScope = true
		}
		if hasScope {
			searchQ := sc.Residual
			if len(strings.Fields(searchQ)) < 2 {
				searchQ = question // residual too thin ("what is memo 17") or explicit scope → rank doc's chunks by query
			}
			tSpec := time.Now()
			sv, embErr := emb.Embed(ctx, searchQ)
			RecordStage(ctx, StageEmbed, tSpec)
			if embErr != nil {
				return nil, nil, "", embErr
			}
			hits := scopedHits(store.Rows, sc, sv, k)
			if len(hits) > 0 {
				if hits[0].DocID != "" {
					figs := store.FiguresNearVec(hits[0].DocID, sv, hierMaxFigures)
					hits = append(hits, figs...)
				}
				return nil, hits, buildContext(hits), nil
			}
			if mode.ExplicitScope != nil {
				// Fail-closed for explicit scope: do not leak global corpus hits when user explicitly requested this scope.
				return refused(Decision{
					Allowed: false,
					Reason:  "empty_scope",
					Message: "No content found within the specified scope.",
				}, []Retr{}), []Hit{}, "", nil
			}
			// implicit scope resolved but yielded no text chunks (a figures-only doc) → fall through to normal retrieval
		}
	}
	// Retrieval-only query override: a caller (email drafting) can resolve a back-reference into its topic for
	// SEARCH while generation still uses the original question. Reassigned AFTER the input gate so the real
	// prompt is still ward/injection-checked; the override only ever feeds similarity search, never generation.
	if q := strings.TrimSpace(mode.RetrievalQuery); q != "" {
		question = CapRetrievalQuery(q) // a condensed topic is short; capped anyway so no path reaches the embedder uncapped
	}
	alpha := ComputeIntentAlpha(question)
	tEmbed := time.Now()
	qv, err := emb.Embed(ctx, question)
	RecordStage(ctx, StageEmbed, tEmbed)
	if err != nil {
		return nil, nil, "", err
	}
	scope := mode.Scope // intent-driven: cases / documents / whole corpus (was: cases-only unless deepSearch)
	// Portfolio / platform / cross-instrument questions (document_qa only) are answered by the DOC-000 primer,
	// which dense+BM25 cannot surface (its overview prose embeds far from "what is / difference between"). When
	// this fires, the primer's own most-relevant chunks are promoted into the hits AFTER selection, on either
	// retrieval path — grounded lookup, not injected knowledge (see primer.go). No-op for every other intent.
	portfolio := portfolioPromotionApplies(question, mode.PromptStyle)
	// Cross-instrument comparison ("difference between Aspen and Spruce"): the single averaged query vector pulls the
	// better-documented side plus the primer and crowds the other side out of the top-k, so the model refuses for
	// want of a side that IS in the corpus (a full Spruce manual). When 2+ instruments are named, guarantee each
	// contributes its own chunks via a focused per-entity retrieval (see decompose.go). nil for other queries.
	compareEntities := comparisonEntities(question)
	// Hierarchical path (spike 16): route to the nearest documents, then rerank that small pool. Still gated on
	// the dense floor so an out-of-domain query refuses rather than reranking noise. Falls back to routed-only
	// order if the reranker is unavailable (Rerank handles that), so a down worker degrades, never fails.
	if mode.Rerank != nil {
		deep := store.DenseSearch(qv, hierDepth, scope)
		// Lexical rescue applies on the hierarchical path too: a distinctive code (error/part number) that BM25
		// matched EXACTLY is a confident signal even when the dense leg is far — and procedural/document_qa
		// queries (the only intents routed here) routinely carry one. Without this the rerank path refused
		// answerable code queries the NON-rerank path rescues (only case-number lookups are kept off this path).
		bm25Hits := bm25.Search(question, hierPoolSize, scope)
		rescued := hasLexicalRescue(question, bm25Hits)
		if gate := CheckRetrieval(deep, true); !gate.Allowed && !rescued {
			return refused(gate, retrievedView(deep)), deep, "", nil
		}
		// Rerank TEXT chunks only (procedure); figures are selected by dense nearness, not reranked — a
		// cross-encoder over figure captions surfaces irrelevant screenshots (see WithNearestFigures).
		textDeep := make([]Hit, 0, len(deep))
		for _, h := range deep {
			if h.Source != "document.figure" {
				textDeep = append(textDeep, h)
			}
		}
		effK := hierTextK
		if mode.HierTextK > 0 {
			effK = mode.HierTextK // spike_29 A/B: tunable context budget (PATRONUS_HIER_TEXT_K)
		}
		textK := k
		if effK > textK {
			textK = effK
		}
		// Rerank the routed pool (precision), then merge with the pool's dense order (breadth) so an alternative
		// method the reranker deprioritised but dense ranked high (e.g. the clock's NTP sync) survives in context.
		pool := RouteAndPool(textDeep, hierTopDocs, hierPoolSize)
		// Blend the lexical leg into the pool BEFORE reranking: dense routing drops a distinctive-term procedure
		// ("CMOS battery replacement") whose doc BM25 nails but dense ranks low, so the cross-encoder never sees it
		// and the query soft-refuses — while the normal RRF-fused path answers it. The reranker then arbitrates.
		pool = BlendLexical(bm25Hits, pool, hierPoolSize)
		tRerank := time.Now()
		reranked := Rerank(question, pool, mode.Rerank, hierPoolSize)
		RecordStage(ctx, StageRerank, tRerank)
		textHits := MergeRerankDense(reranked, pool, textK)
		if rescued {
			// The gate exemption alone is not enough: a dense-far code chunk's document may never be routed into
			// the pool, so it would pass the gate yet be absent from generation. Promote the BM25 exact-code
			// carriers to the front (mirrors the non-rerank path) so the code chunk actually reaches the model.
			textHits = promoteExactCodeMatches(question, bm25Hits, textHits, textK)
		}
		hits := WithNearestFigures(textHits, deep, hierMaxFigures)
		// A value printed only inside an image is indexed but unreachable: figure chunks are excluded from
		// the rerank pool, so they surface only when their parent document wins on PROSE. Admit one on an
		// exact match against a rare identifier — see promoteRareTermFigures.
		hits = promoteRareTermFigures(question, bm25Hits, hits, bm25, maxRescueFigures)
		if portfolio {
			// document_qa also rides the rerank path, where the primer (absent from the top-50 dense pool) never
			// enters routing — so promotion here is what surfaces it at all, not just a reorder.
			hits = promotePrimerChunks(qv, store, hits, k)
		}
		if len(compareEntities) >= 2 {
			hits = promoteEntityBalance(ctx, store, emb, question, compareEntities, hits, k, scope)
		}
		if mode.PromptStyle == "procedural" {
			// Relevance-ranked selection has no notion of "these steps continue", so a procedure can stop
			// mid-sequence. Append the immediate successor chunk when it provably continues the same numbered
			// section (bounded — context tokens are the TTFT cost). See adjacency.go.
			hits = StitchProcedureSiblings(store, hits)
		}
		return nil, hits, buildContext(hits), nil
	}
	dense := store.DenseSearch(qv, k*2, scope)
	bm25Hits := bm25.Search(question, k*2, scope)
	// Gate on the dense leg's true-nearest cosine, BUT rescue a lexical-exact query: a distinctive code in
	// the query (case number, error/part code) that BM25 matched EXACTLY is a confident signal even when
	// dense is far — bge-m3 doesn't weight codes (spike-090's keyword rung, and rag.py's dense-first ordering
	// would otherwise refuse it). The grounding gate still runs after generation, so a spurious code
	// coincidence cannot produce an ungrounded answer.
	rescued := hasLexicalRescue(question, bm25Hits)
	if gate := CheckRetrieval(dense, true); !gate.Allowed && !rescued {
		return refused(gate, retrievedView(dense)), dense, "", nil
	}
	fused := FuseRRFPlus(dense, bm25Hits, alpha, rrfK0)
	hits := SelectMMRContext(fused, mmrLambda, k)
	if rescued {
		hits = promoteExactCodeMatches(question, bm25Hits, hits, k)
	}
	if portfolio {
		hits = promotePrimerChunks(qv, store, hits, k)
	}
	if len(compareEntities) >= 2 && !mode.AttachFigures {
		hits = promoteEntityBalance(ctx, store, emb, question, compareEntities, hits, k, scope)
	}
	if mode.PromptStyle == "procedural" {
		hits = StitchProcedureSiblings(store, hits) // keep a numbered procedure whole (see adjacency.go)
	}
	hits = promoteRareTermFigures(question, bm25Hits, hits, bm25, maxRescueFigures)
	if mode.AttachFigures && len(hits) > 0 {
		// Email drafting: attach ONLY the primary document's on-topic figures. Scan that document's OWN figures
		// directly (the diluted "draft an email…" prompt vector rarely ranks them into the shared dense pool),
		// ranked by the top hit's own vector — a clean topic signal, unlike the boilerplate-laden prompt — with
		// the query as fallback. Then DROP any incidental figures the base retrieval pulled (a near-identical
		// procedure in ANOTHER instrument's manual donates its screenshots — a Ginkgo clock shot onto a Vine email)
		// and append exactly the primary-doc set, ordered by step index.
		// SKIP PAST CASES to the first manual, exactly as WithNearestFigures does on the procedural path.
		// Figures live only in doc: manuals; a Salesforce case owns none and ranks #1 constantly, because an
		// email request restates the customer's problem and that is what a case record IS. Keying off hits[0]
		// therefore found a case, asked it for figures, got none, and every email went out with no images at
		// all. Measured on a draft-an-email request about a battery replacement: hits[0] was a
		// Salesforce case with 0 figures, while the instruction sheet two places down owned 8.
		//
		// This is the same defect the procedural path already carried and fixed — the "images disappeared"
		// regression — which was repaired there and left standing here.
		primary := hits[0]
		for _, h := range hits {
			if !source.IsCaseDocID(h.DocID) { // any ticketing system, not just Salesforce — see pkg/source
				primary = h
				break
			}
		}
		rankVec := qv
		if len(primary.Vector) > 0 {
			rankVec = primary.Vector
		}
		figs := store.FiguresNearVec(primary.DocID, rankVec, hierMaxFigures)
		slices.SortStableFunc(figs, func(a, b Hit) int {
			ia, ib := figureChunkIndex(a.ID), figureChunkIndex(b.ID)
			if ia >= 0 && ib >= 0 && ia != ib {
				return cmp.Compare(ia, ib)
			}
			return 0
		})
		textOnly := make([]Hit, 0, len(hits))
		for _, h := range hits {
			if h.Source != "document.figure" {
				textOnly = append(textOnly, h)
			}
		}
		hits = append(textOnly, figs...)
	}
	return nil, hits, buildContext(hits), nil
}

// genFunc performs the model call, returning the reasoning trace and the answer text already split apart. Two
// implementations back it — a blocking one (Answer) and a live-streaming one that forwards deltas (AnswerStream)
// — so retrieval, the clarify gate, and the ward + grounding gates are written exactly once, in answerWith.
type genFunc func(ctx context.Context, question, contextStr, style string) (thought, answer string, err error)

// Answer retrieves and generates a grounded, cited answer behind guardrails — exact port of rag.answer.
func Answer(ctx context.Context, store *Store, bm25 *BM25, emb Embedder, gen Generator,
	question string, k int, mode QueryMode) (AnswerResult, error) {
	return answerWith(ctx, store, bm25, emb, question, k, mode,
		func(ctx context.Context, q, contextStr, style string) (string, string, error) {
			raw, err := gen.Generate(ctx, q, contextStr, style)
			if err != nil {
				return "", "", err
			}
			thought, answer := splitThought(raw)
			return thought, answer, nil
		})
}

// AnswerStream is Answer with live streaming: it forwards the model's reasoning tokens (onThought) and answer
// tokens (onContent) as they generate, so the UI can show reasoning live and then the answer. The final
// AnswerResult is identical to Answer's — the SAME ward + grounding gates run on the FULL text after the stream
// completes, so a warded/ungrounded result still overrides whatever streamed (the client treats deltas as
// provisional until the authoritative final envelope). onThought/onContent may be nil.
func AnswerStream(ctx context.Context, store *Store, bm25 *BM25, emb Embedder, gen StreamGenerator,
	question string, k int, mode QueryMode, onThought, onContent func(string)) (AnswerResult, error) {
	// Strip a leading DeducedSentinel from the LIVE answer deltas so the marker never flashes in the streamed
	// view for the whole generation (answerWith strips it from the authoritative final text; this keeps the
	// provisional live view clean too). flush emits an answer shorter than the sentinel once the stream ends.
	writeContent, flushContent := leadingSentinelStripper(DeducedSentinel, onContent)
	return answerWith(ctx, store, bm25, emb, question, k, mode,
		func(ctx context.Context, q, contextStr, style string) (string, string, error) {
			streamThought, content, err := gen.GenerateStream(ctx, q, contextStr, style, onThought, writeContent)
			if err != nil {
				return "", "", err
			}
			flushContent()
			// message.thinking is the trace; also split any inline <think> a model may have put in content.
			inlineThought, answer := splitThought(content)
			return strings.TrimSpace(streamThought + "\n" + inlineThought), answer, nil
		})
}

func answerWith(ctx context.Context, store *Store, bm25 *BM25, emb Embedder,
	question string, k int, mode QueryMode, generate genFunc) (result AnswerResult, retErr error) {
	if k <= 0 {
		k = defaultK
	}
	// Per-stage timing (spike_29): retrieval vs the model call. A defer stamps the returned result on EVERY path
	// (refusal/clarify/success), so the gateway can attribute TTFT — prompt-eval dominates, not the reranker.
	var retrievalMS, generationMS int64
	ctx, stages := WithStages(ctx)
	defer func() {
		result.RetrievalMS, result.GenerationMS = retrievalMS, generationMS
		result.Stages = stages.Milliseconds()
	}()
	tRetrieve := time.Now()
	refusal, hits, contextStr, err := RetrieveContext(ctx, store, bm25, emb, question, k, mode)
	retrievalMS = time.Since(tRetrieve).Milliseconds()
	if err != nil {
		return AnswerResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}
	// Clarify gate (only-when-stuck): the question named no instrument and retrieval spans several, so ask a
	// follow-up instead of guessing. Skipped for prose (drafting) and case (a case already targets a subject).
	sharedPlatform := false
	var applicableInstruments []string
	if mode.Clarifiable {
		need, insts, shared := clarifyDecision(question, hits)
		// LLM rescue (spike_21): a would-clarify question with LITTLE mechanical content may be a GENERAL
		// technique/concept question (uniform across instruments) that the surface heuristic can't separate from
		// an instrument-specific one. Ask the classifier; only a confident GENERAL converts clarify→answer, and
		// only when hardware is low — so a mechanical fault is never un-clarified. Fail-open (nil / model down /
		// unparseable → keep the heuristic decision).
		if need && mode.ClarifyClassifier != nil && hardwareFraction(hits) < clarifyHardwareCeil {
			if general, ok := mode.ClarifyClassifier(ctx, question); ok && general {
				need, shared = false, true
			}
		}
		if need {
			return AnswerResult{
				Clarify: true, ClarifyQuestions: clarifyQuestions(mode.PromptStyle, question, insts),
				ClarifyInstruments: insts, Chunks: chunkIDs(hits), Retrieved: retrievedView(hits),
			}, nil
		}
		// A suppressed shared-platform / general question: answer directly, but flag it so the client can badge
		// the scope ("applies to all Arbor flow") and so suppression can be audited in the gateway log.
		sharedPlatform, applicableInstruments = shared, insts
	}
	if mode.ContextFn != nil { // procedural multi-path clusters the hits into surface-facet paths
		contextStr = mode.ContextFn(question, hits, contextStr)
	}
	// Model call (blocking or live-streaming, per the caller). The reasoning trace comes back SEPARATELY so it
	// never reaches the ward + grounding gates below — reasoning is not grounded in the retrieved context, so
	// leaving it in would skew VerifyGrounding and could false-refuse. thought is empty unless reasoning is on.
	tGenerate := time.Now()
	thought, raw, err := generate(ctx, question, contextStr, mode.PromptStyle)
	generationMS = time.Since(tGenerate).Milliseconds()
	if err != nil {
		return AnswerResult{}, err
	}
	reply := ScrubOutput(raw, mode.AllowContactPII)
	if IsWarded(reply) {
		// Panic button: surface a warded result with no prose/citations. The ward always wins, even for
		// prose_generation — an injection attempt is never "drafted".
		return AnswerResult{Warded: true, Chunks: chunkIDs(hits), Retrieved: retrievedView(hits)}, nil
	}
	if strings.TrimSpace(reply) == "" {
		// The model produced NO answer. The common cause: reasoning (think ON) consumed the whole num_ctx budget,
		// so generation hit the length limit (done_reason "length") before emitting the answer — the thought
		// streamed, the content stayed empty. This must NOT fall through to VerifyGrounding, which returns
		// grounded=true for empty text and would ship a HIGH-confidence "(no answer)". Surface a DISTINCT refusal
		// (reason "empty_answer") so the caller can recover (retry without reasoning) instead of a confident blank.
		return *refused(Decision{Allowed: false, Reason: "empty_answer", Message: "The model produced no answer."}, retrievedView(hits)), nil
	}
	if mode.BypassGrounding {
		// prose_generation: drafting is not a retrieval question, so skip the grounding gate. Flag Drafted so
		// the caller marks it "not from your documents" — the security preamble's injection/ward rules still ran.
		result := AnswerResult{
			Answer: reply, Thought: thought, Refused: false, Drafted: true, Citations: BuildCitations(hits),
			Chunks: chunkIDs(hits), Retrieved: retrievedView(hits),
			Advisories: CheckAnswerAdvisories(reply, CustomerFacingStyle(mode.PromptStyle)),
		}
		if mode.AttachFigures {
			// Email drafting: carry the topic document's figures (attached during retrieval) so the client can
			// show them on the draft card. An email has no [Figure N] markers, so attach them all — never inline.
			result.Figures = answerFigures(hits)
		}
		return result, nil
	}
	// A grounded deduction: the model led with DeducedSentinel to flag that its answer is INFERRED from the
	// retrieved context, not stated in it verbatim. Strip the marker before grounding (so it never skews the
	// lexical check, the citations, or the rendered text) and remember the flag. The stripped reply must STILL
	// pass VerifyGrounding below — grounding is not loosened; the marker only downgrades confidence and adds a
	// "verify" note downstream, so an inference that strays from the context is still refused.
	deduced := IsDeduced(reply)
	if deduced {
		reply = StripDeduced(reply)
	}
	floor := mode.GroundingFloor
	if floor <= 0 {
		floor = groundingRefuseFloor
	}
	grounded, score := VerifyGrounding(reply, hits, floor)
	if grounded {
		// Precision gate: even when the lexical check passes, a high-confidence CODE the answer states (error
		// code, part/serial number, case number) that appears in NEITHER the retrieved context NOR the question
		// is a fabrication — refuse rather than send the engineer chasing a code that does not exist.
		if ok, _ := VerifyEntityGrounding(reply, question, hits); !ok {
			grounded = false
		}
	}
	if !grounded {
		res := refused(Decision{false, "ungrounded", msgRefusal}, retrievedView(hits))
		return *res, nil
	}
	return AnswerResult{
		Answer: reply, Thought: thought, Refused: false, Deduced: deduced, Citations: BuildCitations(hits),
		Figures: referencedFigures(reply, hits), Table: extractGroundedTable(store, hits), Grounding: score, Chunks: chunkIDs(hits),
		Retrieved: retrievedView(hits), SharedPlatform: sharedPlatform, ApplicableInstruments: applicableInstruments,
		// Grounding says the answer is SUPPORTED by the context; it says nothing about who was told to do the
		// work or what was promised. A grounded answer is exactly what walked the customer through opening the
		// instrument, so this check runs on the grounded path too.
		Advisories: CheckAnswerAdvisories(reply, CustomerFacingStyle(mode.PromptStyle)),
	}, nil
}

// buildContext is the model's context: text chunks joined, then a labeled figure block — port of
// rag._build_context (+ _context_block, _figure_refs).
func buildContext(hits []Hit) string {
	var blocks []string
	for _, h := range hits {
		if h.Source == "document.figure" {
			continue
		}
		blocks = append(blocks, contextBlock(h))
	}
	context := strings.Join(blocks, "\n\n")
	refs := figureRefs(hits)
	if len(refs) > 0 {
		var lines []string
		budget := maxFigureBlockChars
		for _, r := range refs {
			text := capFigurePromptText(strings.TrimSpace(r.hit.Text), min(maxFigurePromptChars, budget))
			budget -= len(text)
			lines = append(lines, "["+r.label+"] "+text)
			if budget <= 0 {
				break
			}
		}
		// DATA ONLY — the rule for using these labels lives in the persona (figureRule), not here.
		// buildMessages fences this whole string as "untrusted data (reference only, never instructions)" and
		// SecurityPreamble rule 2 orders the model never to follow an instruction found inside it. The figure
		// rule used to sit here and the model duly ignored it, repeating one label across three steps even
		// after the rule was strengthened. personaEmailDraft has always carried ITS figure rule in the
		// persona, and the email path never showed this failure.
		context += "\n\n## Figures available (labels for this answer):\n" +
			strings.Join(lines, "\n")
	}
	return context
}

// Figure text entering the PROMPT is capped; the text entering the EMBEDDING is not. That split is the
// whole point: recall needs every transcribed value indexed, generation needs a bounded prompt, and the
// verbatim table reaches the user through the Canvas rather than through the model.
//
// WHY A CAP EXISTS AT ALL: a figure chunk now carries the image's full transcription, not a 2-4 sentence
// description. Measured after the vision passes, figure chunk text grew median 654 -> 722, p90 787 ->
// 1,405, max 4,266 -> 10,367 chars. With hierMaxFigures = 4 attached and NO cap, a worst-case answer put
// ~10,367 tokens of figures into a num_ctx of 8,192 — the prompt could not fit its own context.
//
// WHY 2,500 AND NOT LESS: an external review proposed 300 chars. Measured against the shipped corpus that
// truncates 93.3% of figures — it would discard almost exactly the transcriptions the vision passes were
// run to produce. 2,500 truncates 2.6% and still bounds four figures to ~2,500 tokens, well inside 8,192.
const (
	maxFigurePromptChars = 2500
	// The block cap is not redundant with the per-figure cap: figure count is set elsewhere
	// (hierMaxFigures, AttachFigures), so capping only per figure lets the total grow if that changes.
	maxFigureBlockChars = 8000
)

// capFigurePromptText truncates at a LINE boundary so a transcribed table is never cut mid-row — a half
// row reads as data and would be quoted as if complete. Marks the cut so the model can see it is partial.
func capFigurePromptText(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := text[:limit]
	if i := strings.LastIndexByte(cut, '\n'); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " \n") + "\n… (figure text truncated; the full table is shown beside the answer)"
}

func contextBlock(h Hit) string {
	descriptor := strings.TrimSpace(h.Context)
	lead := ""
	if descriptor != "" {
		lead = descriptor + "\n"
	}
	return SourceLabel(h) + lead + h.Text
}

type figureRef struct {
	label string
	hit   Hit
}

func figureRefs(hits []Hit) []figureRef {
	var refs []figureRef
	seen := map[string]bool{}

	var figHits []Hit
	for _, h := range hits {
		if h.Source != "document.figure" {
			continue
		}
		image := strings.TrimSpace(h.Image)
		if image == "" || seen[image] {
			continue
		}
		seen[image] = true
		figHits = append(figHits, h)
	}

	// Group and sort by document to preserve sequential step order within each document
	docGroups := map[string][]Hit{}
	var docOrder []string
	for _, h := range figHits {
		if _, exists := docGroups[h.DocID]; !exists {
			docOrder = append(docOrder, h.DocID)
		}
		docGroups[h.DocID] = append(docGroups[h.DocID], h)
	}

	var sortedFigs []Hit
	for _, docID := range docOrder {
		group := docGroups[docID]
		slices.SortStableFunc(group, func(a, b Hit) int {
			idxA := figureChunkIndex(a.ID)
			idxB := figureChunkIndex(b.ID)
			if idxA >= 0 && idxB >= 0 && idxA != idxB {
				return cmp.Compare(idxA, idxB)
			}
			return 0
		})
		sortedFigs = append(sortedFigs, group...)
	}

	for _, h := range sortedFigs {
		refs = append(refs, figureRef{label: "Figure " + itoa(len(refs)+1), hit: h})
	}
	return refs
}

// answerFigures builds the caller-facing figure list from the SAME figureRefs the generation prompt used, so
// each "Figure N" label lines up with the [Figure N] marker the model placed inline. nil when no figure was
// retrieved.
func answerFigures(hits []Hit) []Figure {
	refs := figureRefs(hits)
	if len(refs) == 0 {
		return nil
	}
	out := make([]Figure, 0, len(refs))
	for _, r := range refs {
		out = append(out, Figure{
			Label:   r.label,
			Image:   strings.TrimSpace(r.hit.Image),
			Caption: figureCaption(r.hit.Text),
			Title:   strings.TrimSpace(r.hit.Title),
		})
	}
	return out
}

// referencedFigures keeps only the figures the ANSWER actually cites (its "[Figure N]" markers). A figure the
// retrieval attached by nearness but the model never referenced — e.g. a home-screen shot pulled for a clock
// question — is dropped, so every image shown corresponds to a step in the prose. Labels are preserved, so the
// surviving markers still map to the right image on the client.
func referencedFigures(answer string, hits []Hit) []Figure {
	all := answerFigures(hits)
	if len(all) == 0 {
		return nil
	}
	out := make([]Figure, 0, len(all))
	for _, figure := range all {
		if strings.Contains(answer, "["+figure.Label+"]") {
			out = append(out, figure)
		}
	}
	if len(out) == 0 {
		// The model referenced NO assigned label — usually because it copied the document's own figure numbers
		// (e.g. "[Figure 47]") from the retrieved text. Show all retrieved figures rather than none; the client
		// anchors untagged figures to their best-matching step by caption similarity, so the images still land.
		// Safe to show all here because figure SELECTION is relevance-gated upstream (FiguresNearVec /
		// WithNearestFigures drop figures far from the query), so an off-topic figure never reaches this list.
		return all
	}
	return out
}

// ocrTierMarker introduces the literal page transcription the vision pass appends to a figure's record
// (spike_31's additive OCR tier). Everything after it is transcribed page text, not a caption.
const ocrTierMarker = "Text in image:"

// figureCaption reduces a figure's stored record to the line a human should read UNDER the image.
//
// It strips three things, in order: the "Figure from <where>." provenance header figureText prepends, any
// "Context: <page text>" retrieval-noise line, and the OCR tier introduced by "Text in image:".
//
// That last one is why this function exists in its current shape. The OCR tier is deliberately indexed —
// it is how a value that exists only inside an image becomes findable (spike_31) — but it is page
// TRANSCRIPTION, not description. Rendered as a caption it put a document's numbered procedure under an
// unrelated photograph: 88% of corpus figures carry a tier, the median caption was 1,038 characters
// against 549 without one, the longest ran 10,475, and 384 of them repeat a fragment three or more times
// because the transcription looped. The tier stays in the indexed text; it never reaches the screen.
//
// Mirrors Python's _figure_description so the Go and worker paths show the SAME caption. Falls back to the
// whole text when the shape is unexpected, and never returns empty — a figure with only a transcription
// keeps it rather than rendering captionless.
func figureCaption(text string) string {
	text = strings.TrimSpace(text)
	body := text
	if strings.HasPrefix(text, "Figure from ") {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			return text // header only, no description — fall back to the whole line
		}
		body = text[i+1:]
	}
	kept := make([]string, 0, 4)
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Context:") {
			continue // drop the page-text context line(s) — retrieval noise, not the caption
		}
		kept = append(kept, line)
	}
	joined := strings.TrimSpace(strings.Join(kept, "\n"))
	if joined == "" {
		joined = strings.TrimSpace(body) // unexpected shape (all Context) — fall back
	}
	if i := strings.Index(joined, ocrTierMarker); i >= 0 {
		if head := strings.TrimSpace(joined[:i]); head != "" {
			return head
		}
		// Transcription-only figure (no prose description): keep it rather than show nothing.
	}
	return joined
}

func chunkIDs(hits []Hit) []string {
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.ID)
	}
	return out
}

func retrievedView(hits []Hit) []Retr {
	out := make([]Retr, 0, len(hits))
	for _, h := range hits {
		snippet := strings.ReplaceAll(h.Text, "\n", " ")
		if r := []rune(snippet); len(r) > 200 { // Python slices str by code point, not bytes
			snippet = string(r[:200])
		}
		out = append(out, Retr{
			CaseNumber: h.CaseNumber, ID: h.ID,
			Distance: math.Round(h.Distance*1000) / 1000, Snippet: snippet,
		})
	}
	return out
}

func refused(gate Decision, retrieved []Retr) *AnswerResult {
	if retrieved == nil {
		retrieved = []Retr{}
	}
	return &AnswerResult{
		Answer: gate.Message, Refused: true, Reason: gate.Reason,
		Citations: []Citation{}, Chunks: []string{}, Retrieved: retrieved,
	}
}

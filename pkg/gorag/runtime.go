// Package gorag adapts the Go query RAG (pkg/rag) to the gateway's llm.ChatRuntime contract, so the
// Go-native path can serve /api/chat behind a config flag (off by default; the Python worker stays the
// live path until cutover). It loads the SQLite corpus snapshot once and answers from it.
//
// CRITICALITY: HIGH when enabled. DEPENDS ON: pkg/rag (retrieval + generation), pkg/llm (Answer envelope).
// SCOPE: maps rag.Answer into the structured Answer envelope (summary/step/note blocks + citations +
// warded). Multi-path clustering IS wired for the procedural intent (via retrieval.ModeForIntent's ContextFn,
// which reframes the context into surface-facet paths when >=2 surfaces are retrieved); figures/entities are
// still NOT surfaced through the envelope — a tracked follow-on.
package gorag

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"patronus/pkg/llm"
	"patronus/pkg/obs"
	"patronus/pkg/rag"
	"patronus/pkg/reflex"
	"patronus/pkg/retrieval"
)

// Runtime is a llm.ChatRuntime backed by pkg/rag over an in-memory corpus snapshot.
type Runtime struct {
	store *rag.Store
	bm25  *rag.BM25
	// emailStore is the SEPARATE email corpus, escalated to ONLY when the docs+cases corpus refuses — so
	// email content never pollutes the authoritative manuals/cases yet stays reachable as a marked fallback.
	// nil (no snapshot / load failure) simply disables the email tier.
	emailStore *rag.Store
	emailBM25  *rag.BM25
	emb        rag.Embedder
	gen        rag.Generator
	genModel   string
	k          int
	rerank     rag.RerankFn          // non-nil when hierarchical reranking is enabled (spike 16); else the normal path
	condense   rag.CondenseGen       // rewrites a follow-up into a standalone query when history is present (fail-open)
	classify   rag.ClarifyClassifier // routes a would-clarify question general-vs-specific (spike_21); nil disables
	jailbreak  rag.ClarifyClassifier // server-side injection-ward classifier (injection.go); nil = no pre-screen
	reflex     *reflex.Client        // autonomic subconscious reflex engine (System 1; spike 26)
	// allowContactPII permits contact PII (email/phone) in answers. True ONLY for the internal audience; the zero
	// value is false, so an unconfigured runtime scrubs (fail-closed). Set via SetContactPIIAllowed after New.
	allowContactPII bool
	// hierTextK overrides the reranked text-chunk count fed to generation (0 = the rag const default). The speed
	// lever from spike_29 §7.1 — fewer chunks = smaller prompt = lower TTFT. Set via SetHierTextK from config.
	hierTextK int
}

// SetHierTextK sets the reranked text-chunk budget fed to generation (0 = the rag const default). The gateway
// wires it from PATRONUS_HIER_TEXT_K; it's the tunable context-vs-TTFT lever (spike_29 §7.1).
func (r *Runtime) SetHierTextK(k int) { r.hierTextK = k }

// SetContactPIIAllowed configures whether contact PII (email addresses, phone numbers) may appear in answers.
// The server sets it from the deployment audience (config.Config.AllowContactPII). Left unset it stays false, so
// the runtime fails closed — external/customer output is scrubbed. See rag.ScrubOutput / rag.QueryMode.
func (r *Runtime) SetContactPIIAllowed(allow bool) { r.allowContactPII = allow }

// New loads the snapshot and builds the retriever + Ollama clients. Returns an error if the snapshot
// can't be read, so a misconfigured Go-RAG flag fails at boot rather than on the first query. When
// rerankEnabled, it wires a rag.RerankFn to the worker's /api/rerank (Stage 2 of hierarchical retrieval);
// a down worker degrades to routed-only order, so enabling it can't take chat down.
func New(snapshotPath, ollamaBase, embedModel, genModel, condenseModel, classifierModel, jailbreakModel, reflexModel, reflexEndpoint string, reflexTimeout time.Duration, rerankEndpoint, rerankToken string, rerankEnabled bool, answerThink bool, answerNumPredict int) (*Runtime, error) {
	store, err := rag.LoadSnapshotWithModel(snapshotPath, embedModel)
	if err != nil {
		return nil, fmt.Errorf("gorag: load snapshot: %w", err)
	}
	gen := rag.NewOllamaChat(ollamaBase, genModel)
	gen.Think = answerThink
	// Token budget is DYNAMIC by default: AnswerNumPredict 0 becomes -1 in Generate (generate until the model's
	// natural stop, bounded by num_ctx), so long reasoning/answers never truncate (the spike_24 finding) and
	// response quality isn't capped. A positive AnswerNumPredict pins an explicit cap if ever needed.
	gen.NumPredict = answerNumPredict
	rt := &Runtime{
		store:    store,
		bm25:     rag.NewBM25(store.Rows),
		emb:      rag.NewOllamaEmbedder(ollamaBase, embedModel),
		gen:      gen,
		genModel: genModel,
		k:        5,
		condense: newCondenseClient(ollamaBase, condenseModel).gen,
	}
	if reflexModel != "" && !strings.EqualFold(reflexModel, "off") && !strings.EqualFold(reflexModel, "legacy") {
		ep := reflexEndpoint
		if ep == "" {
			ep = ollamaBase
		}
		rt.reflex = reflex.NewClient(ep, reflexModel, reflexTimeout)
	}
	if classifierModel != "" {
		// Reuse the light-chat client shape (one non-streaming call), pointed at the small fast classifier model.
		// Fail-open by construction: an absent/unreachable model errors → ClassifyGeneralVsSpecific returns
		// ok=false → the clarify gate keeps its heuristic decision.
		classifyGen := newCondenseClient(ollamaBase, classifierModel).gen
		rt.classify = func(ctx context.Context, query string) (bool, bool) {
			return rag.ClassifyGeneralVsSpecific(ctx, classifyGen, query)
		}
	}
	if jailbreakModel != "" {
		// Same light-chat client shape, pointed at the small fast model, for the server-side injection ward.
		// Fail-open: an absent/unreachable model errors → ClassifyJailbreak returns ok=false → RetrieveContext
		// defers to the regex layer + the answer model's own [[PROTEGO]] self-ward.
		jbGen := newCondenseClient(ollamaBase, jailbreakModel).gen
		rt.jailbreak = func(ctx context.Context, query string) (bool, bool) {
			return rag.ClassifyJailbreak(ctx, jbGen, query)
		}
	}
	if rerankEnabled && rerankEndpoint != "" {
		rt.rerank = newRerankClient(rerankEndpoint, rerankToken).rerank
	}
	return rt, nil
}

// LoadEmailCorpus attaches the SEPARATE email corpus that generate escalates to ONLY on a docs+cases refusal.
// Fail-open: the caller runs it AFTER New and, on error, logs and serves WITHOUT an email tier (the primary
// corpus is untouched). Shares the primary embedder (both qwen3).
// BUSINESS PURPOSE: reach email knowledge as a marked fallback without polluting the authoritative corpus.
// CRITICALITY: MED. DEPENDENCIES: rag.LoadSnapshotWithModel + rag.NewBM25.
func (r *Runtime) LoadEmailCorpus(snapshotPath, embedModel string) error {
	store, err := rag.LoadSnapshotWithModel(snapshotPath, embedModel)
	if err != nil {
		return err
	}
	r.emailStore = store
	r.emailBM25 = rag.NewBM25(store.Rows)
	return nil
}

// escalateToEmail runs a document-style answer over the SEPARATE email corpus and, if it grounds one, returns
// it clearly marked as email-sourced (a provenance note + email-typed, non-openable citations). Returns
// ok=false when there is no email tier or email can't answer either, so the caller emits the normal refusal.
// Always blocking — it never opens a second live stream. `gen` is the per-request answer client.
// CRITICALITY: MED. DEPENDENCIES: rag.Answer over r.emailStore.
func (r *Runtime) escalateToEmail(ctx context.Context, gen rag.Generator, question string, k int) (llm.Answer, bool) {
	if r.emailStore == nil || r.emailBM25 == nil {
		return llm.Answer{}, false
	}
	mode := retrieval.ModeForIntent(retrieval.IntentDocumentQA, false) // whole email corpus, document-style grounding
	mode.PromptStyle = "email_readout"                                 // names as "John S.", no contact PII in the prose
	mode.AllowContactPII = r.allowContactPII                           // audience gate (the readout persona is PII-light regardless)
	// NOT the hierarchical reranker here: its Stage-1 doc-routing collapses onto the dominant (often duplicated)
	// thread cluster and drops the on-topic email from the pool entirely.
	res, err := rag.Answer(ctx, r.emailStore, r.emailBM25, r.emb, gen, question, k, mode)
	if err != nil || res.Refused || res.Warded || res.Clarify || strings.TrimSpace(res.Answer) == "" {
		return llm.Answer{}, false
	}
	if isSoftRefusal(res.Answer) {
		return llm.Answer{}, false // the email corpus can't answer either — don't present a refusal as an email
	}
	cands := r.emailCitesFromRetrieved(res.Retrieved)
	if len(cands) == 0 {
		return llm.Answer{}, false
	}
	// Prefer a real subject + known sender for the LEAD citation + card header: a "(no subject)" from an unknown
	// sender is a weak representative even when it ranks first (retrieval order can't tell topic apart). Stable
	// so the underlying retrieval order breaks ties.
	score := make(map[string]int, len(cands))
	for _, c := range cands {
		score[c.chunkID] = r.emailCiteScore(c)
	}
	sort.SliceStable(cands, func(i, j int) bool { return score[cands[i].chunkID] > score[cands[j].chunkID] })
	const maxEmailCites = 3 // a few sources, not the whole retrieved pool — keeps off-topic co-retrievals out
	if len(cands) > maxEmailCites {
		cands = cands[:maxEmailCites]
	}
	cits := make([]llm.Citation, 0, len(cands))
	for _, c := range cands {
		// Ref is the matched CHUNK (not the thread doc), so opening the citation discloses THAT message, not the
		// thread's latest one. SourceType email → the client resolves sender/date/excerpt via /api/entity.
		cits = append(cits, llm.Citation{ID: c.chunkID, Label: fallback(c.title, c.chunkID), SourceType: "email"})
	}
	blocks := []llm.AnswerBlock{{Type: "note",
		Text: "Not found in the manuals or cases. The following is drawn from past email correspondence — treat it as informal and verify before acting."}}
	blocks = append(blocks, parseBlocks(stripSourceAttribution(res.Answer), false)...)
	return llm.Answer{
		Type:        "patronus_answer",
		Confidence:  "low", // grounded in email — a weaker source than a manual/case, so "verify"
		Blocks:      blocks,
		Citations:   cits,
		EmailSource: r.emailSourceForChunk(cands[0].chunkID), // the best answer-matched email → the email card
	}, true
}

// emailCite is one citation candidate: the matched CHUNK (so the disclosure shows that message) + its title.
type emailCite struct {
	chunkID string
	title   string
}

// emailCitesFromRetrieved returns one chunk-level citation per retrieved email thread, in retrieval order.
// It deliberately does NOT try to re-rank by "relevance": the email corpus carries heavy duplicate-thread +
// notification noise (e.g. 18 near-identical "Wartungsaufträge" threads) that defeats dense, cross-encoder, AND
// lexical BM25 ordering alike — so imposing a false ranking would only mislead. The honest order is what
// retrieval surfaced; the real fix is corpus curation (dedup threads, drop notification spam). The chunk-level
// ref still lets the disclosure show the MATCHED message rather than the thread's latest one.
// CRITICALITY: MED. DEPENDENCIES: r.emailStore rows.
func (r *Runtime) emailCitesFromRetrieved(retrieved []rag.Retr) []emailCite {
	rows := make(map[string]*rag.Hit, len(r.emailStore.Rows))
	for i := range r.emailStore.Rows {
		rows[r.emailStore.Rows[i].ID] = &r.emailStore.Rows[i]
	}
	seen := map[string]bool{}
	out := []emailCite{}
	for _, rt := range retrieved {
		row := rows[rt.ID]
		if row == nil || seen[row.DocID] {
			continue
		}
		seen[row.DocID] = true
		out = append(out, emailCite{chunkID: row.ID, title: row.Title})
	}
	return out
}

// stripSourceAttribution removes a "the source is the email titled …" line the model sometimes appends despite
// the persona. On the duplicate-heavy email corpus it names the WRONG source (a co-retrieved noise thread), so
// the claim is dropped entirely — the citations below carry the real, inspectable provenance. Conservative:
// only whole lines that explicitly point to a source email are removed. This is an interim guard; the full
// re-ingest (thread-split + dedup) removes the underlying cause. CRITICALITY: MED. DEPENDENCIES: none.
func stripSourceAttribution(answer string) string {
	var kept []string
	for _, line := range strings.Split(answer, "\n") {
		low := strings.ToLower(line)
		if strings.Contains(low, "email titled") ||
			strings.Contains(low, "the source for this information") ||
			strings.Contains(low, "source of this information is") ||
			strings.Contains(low, "this information comes from the email") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// emailCiteScore ranks a citation candidate for use as the LEAD source: +2 for a real subject (not
// "(no subject)"), +1 for a known sender (not "Unknown sender"). Higher = a better card header / lead chip.
func (r *Runtime) emailCiteScore(c emailCite) int {
	meta := r.emailSourceForChunk(c.chunkID)
	if meta == nil {
		return 0
	}
	score := 0
	if meta.Subject != "" && meta.Subject != "(no subject)" {
		score += 2
	}
	if meta.From != "" && meta.From != "Unknown sender" {
		score++
	}
	return score
}

// emailChunkByID returns the exact chunk row for a chunk ref ("doc:ost-32#2"); nil if absent / no email store.
func (r *Runtime) emailChunkByID(chunkID string) *rag.Hit {
	if r.emailStore == nil {
		return nil
	}
	for i := range r.emailStore.Rows {
		if r.emailStore.Rows[i].ID == chunkID {
			return &r.emailStore.Rows[i]
		}
	}
	return nil
}

// emailSourceForChunk builds the PII-safe card header (subject + the thread's primary sender/date, from the
// thread head Overview) for a matched chunk. nil if that email is not in the store.
func (r *Runtime) emailSourceForChunk(chunkID string) *llm.EmailSourceMeta {
	head := r.emailHeadChunk(docIDOf(chunkID))
	if head == nil {
		return nil
	}
	meta := parseEmailMeta(head.Title, head.Text)
	return &llm.EmailSourceMeta{Subject: meta.Subject, From: meta.From, Date: meta.Date}
}

// emailHeadChunk returns the chunk carrying the "## Overview" metadata block for the given DocID (the email's
// head chunk), or that doc's first chunk as a fallback. nil if no chunk matches / no email store is attached.
func (r *Runtime) emailHeadChunk(docID string) *rag.Hit {
	if r.emailStore == nil || strings.TrimSpace(docID) == "" {
		return nil
	}
	var first *rag.Hit
	for i := range r.emailStore.Rows {
		row := &r.emailStore.Rows[i]
		if row.DocID != docID {
			continue
		}
		if first == nil {
			first = row
		}
		if strings.Contains(row.Text, "## Overview") {
			return row
		}
	}
	return first
}

// scrubEmailExcerpt returns a short, PII-scrubbed preview of an email body via the reflex (ministral). It is
// PII-safe by construction: if the reflex is unavailable or errors, it returns "" (the disclosure then shows
// metadata only) rather than risk surfacing unredacted content.
func (r *Runtime) scrubEmailExcerpt(ctx context.Context, body string) string {
	// Show the whole message, not a stub: email bodies run to ~1800 runes (corpus p90 ~1718), so the old 500-rune
	// cap chopped ~40% of emails mid-sentence in the disclosure. 2000 covers the corpus max; the reflex scrub is
	// off the hot path (a click-to-expand disclosure), so its extra time here is acceptable, and it still runs on
	// the FULL excerpt — length does not change the PII-safety contract.
	content := truncateRunes(emailBody(body), 2000)
	if content == "" || r.reflex == nil {
		return ""
	}
	scrubbed, err := r.reflex.Scrub(ctx, content)
	if err != nil {
		return "" // reflex unavailable → show metadata only; never surface unscrubbed content
	}
	return truncateRunes(scrubbed, 2000)
}

// isSoftRefusal reports whether a GENERATED answer is the model's own "I couldn't find it" — a non-answer that
// passes the grounding gate (it's grounded on whatever off-topic hits came back, so it isn't res.Refused) yet
// tells the engineer nothing. Anchored to the answer's OPENING so a real answer that merely mentions "the
// manual doesn't cover X, but…" mid-text is NOT mistaken for a refusal. Used only to decide email escalation.
// CRITICALITY: MED (gates the email fallback). DEPENDENCIES: none.
func isSoftRefusal(answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	// Strip a leading RAG preamble ("Based on the retrieved documents, …", "According to the manual, …") so a
	// refusal phrased behind it still matches the anchored leads below. A real answer after the preamble ("…,
	// the procedure is …") won't match a lead, so this stays conservative (no false positives).
	for _, pre := range []string{"based on ", "according to ", "from the ", "per the ", "in the "} {
		if strings.HasPrefix(a, pre) {
			if i := strings.Index(a, ", "); i >= 0 && i < 80 {
				a = strings.TrimSpace(a[i+2:])
			}
			break
		}
	}
	for _, lead := range []string{
		"i do not have", "i don't have", "i cannot find", "i can't find",
		"i could not find", "i couldn't find", "i was unable to", "i am unable to",
		"i do not have information", "i don't have information",
		"there is no information", "there's no information", "no information is available",
	} {
		if strings.HasPrefix(a, lead) {
			return true
		}
	}
	return false
}

// GenerateChat retrieves + answers with the Go RAG and maps the result to the gateway Answer envelope.
func (r *Runtime) GenerateChat(ctx context.Context, request llm.ChatRequest) (llm.Answer, error) {
	return r.generate(ctx, request, nil, nil)
}

// StreamChatThought is the live-thinking path: it forwards the model's reasoning tokens (onThought) and answer
// tokens (onContent) as they generate — the gateway relays them as `thought`/`delta` SSE events so the UI shows
// reasoning live, then the answer — and returns the SAME final envelope as GenerateChat. Implements
// llm.ThoughtStreamingChatRuntime.
func (r *Runtime) StreamChatThought(ctx context.Context, request llm.ChatRequest, onThought, onContent func(string)) (llm.Answer, error) {
	return r.generate(ctx, request, onThought, onContent)
}

// generate is the shared body: retrieval + routing + the ward/grounding pipeline. It runs blocking when
// onContent is nil, and live-streaming (thought + answer deltas) when it is set.
func (r *Runtime) generate(ctx context.Context, request llm.ChatRequest, onThought, onContent func(string)) (answer llm.Answer, retErr error) {
	// Multi-turn: rewrite a follow-up into a standalone query using the recent turns BEFORE routing/retrieval,
	// so intent classification and retrieval stay pure functions of one self-contained string. Fail-open — no
	// history / a rewrite error leaves the raw prompt, i.e. the single-turn behavior. The rewrite feeds
	// retrieval only; the grounded answer still runs the full ward/injection/grounding pipeline on it.
	turns := toRagTurns(request.History)
	// Email drafting auto-routes from the phrasing ("draft an email about this case") — detected on the RAW
	// prompt, before condensation strips the compose instruction. A client may still force it via prompt_type.
	emailDraft := request.PromptType == "email_draft" || retrieval.LooksLikeEmailDraft(request.Prompt)
	// An email draft ALWAYS generates from the engineer's ORIGINAL compose instruction, so its tone/intent
	// survive; its resolved topic feeds retrieval only (below). Condensing the prompt here would rewrite e.g.
	// "write an email about the above answer" into a bare question and drop the compose instruction — so the
	// gated Condense runs for every OTHER intent, but never for an email draft.
	question := request.Prompt
	targetK := r.k
	clarifyNeeded := true

	if r.reflex != nil {
		pulse := r.reflex.Pulse(ctx, request.Prompt, turns)
		if pulse.Threat {
			// Subconscious nociception: instant safe refusal in <800ms, zero DB / System 2 cost
			return llm.Answer{Type: "patronus_answer", Confidence: "refusal", Warded: true,
				Blocks: []llm.AnswerBlock{{Type: "summary", Text: "(warded)"}}}, nil
		}
		if !emailDraft {
			question = pulse.StandaloneQuery
		}
		targetK = pulse.TargetK
		clarifyNeeded = pulse.ClarifyNeeded
	} else if !emailDraft {
		question = rag.Condense(ctx, r.condense, turns, request.Prompt)
	}

	// Entity canonicalization ("case 2824" → "Case 00002824", "memo 17" → "MEMO-17") happens once, inside
	// RetrieveContext (the shared path, so cmd/rag gets it too) — not here. Normalizing before intent routing
	// adds nothing: ClassifyPromptIntent keys off the verb/keyword ("case"/"ticket"), which the canonical form
	// carries identically. Doing it here too was a redundant second pass over the same string.
	intent := retrieval.ClassifyPromptIntent(question)
	// Force the grounded email envelope when the raw prompt asked to compose an email (auto-detected above)
	// or the client set prompt_type — before ClassifyPromptIntent runs on the CONDENSED question, which may
	// have dropped the "email" word (e.g. "write an email about the above answer" → a bare topic).
	if emailDraft {
		intent = retrieval.IntentEmailDraft
	}
	mode := retrieval.ModeForIntent(intent, request.DeepSearch)
	mode.AllowContactPII = r.allowContactPII // deployment audience: internal keeps contact PII, external scrubs it
	if r.hierTextK > 0 {
		// An explicit operator override (PATRONUS_HIER_TEXT_K) wins over the per-intent budget ModeForIntent set.
		mode.HierTextK = r.hierTextK
	}
	if r.reflex != nil && !clarifyNeeded {
		mode.Clarifiable = false
	}
	// Email continuity: "write an email about the above answer" is about what was just said, not its literal
	// words — which retrieve an unrelated case and leak its customer/subject into the draft. Two moves, both
	// scoped to an email draft that has prior turns:
	//   1. Retrieve on the RESOLVED topic (CondenseAlways), not the compose instruction, so the search finds the
	//      right documents. Generation still runs on request.Prompt, so the compose instruction/tone survive.
	//   2. Weave the recent conversation into the draft's context (ContextFn runs before generation on the
	//      bypass path) so a back-reference resolves to what was actually said. Prepended, not replacing, so an
	//      email that names a fresh case still gets its retrieved facts.
	if emailDraft && len(turns) > 0 {
		// "the above" / "that" means the IMMEDIATELY preceding exchange. Condense + weave ONLY that most-recent
		// exchange, not the whole thread — otherwise an earlier, unrelated topic (a different case, richer in
		// specifics like a case number + customer) hijacks the draft (a clock follow-up drafted a locked-account
		// email from a case discussed several turns back). An email that NAMES a fresh case still gets it via the
		// case number in the prompt (lexical rescue), so this only trims stale back-reference context.
		recent := lastExchange(turns)
		if resolved := rag.CondenseAlways(ctx, r.condense, recent, request.Prompt); resolved != request.Prompt {
			mode.RetrievalQuery = resolved
		}
		conversation := formatConversationForEmail(recent)
		mode.ContextFn = func(_ string, _ []rag.Hit, base string) string {
			if strings.TrimSpace(base) == "" {
				return conversation
			}
			return conversation + "\n\n" + base
		}
	} else if len(turns) > 0 {
		// Conversational continuity for a grounded/prose answer: Ollama is stateless (each /api/chat call is
		// independent — see pkg/rag/ollama.go), so the model only knows what THIS request sends it. Weave the
		// recent turns into the context so it can resolve a reference the condensed query didn't capture ("more
		// detail on step 2", "which of those is easier?") and keep a natural thread. Composed with any existing
		// ContextFn (procedural's multi-path). Grounding is UNCHANGED — VerifyGrounding still checks the answer
		// against the retrieved HITS, so a factual claim stays doc-supported; the conversation is continuity, not
		// a citable source.
		conversation := formatConversation(turns,
			"Conversation so far (for continuity only — use it to understand what the engineer is referring to; "+
				"do NOT treat it as a source of facts to cite; answer from the retrieved documents below):")
		existing := mode.ContextFn
		mode.ContextFn = func(query string, hits []rag.Hit, base string) string {
			body := base
			if existing != nil {
				body = existing(query, hits, base) // e.g. procedural multi-path clustering runs first
			}
			return conversation + "\n\n" + body
		}
	}
	// Sign the customer email as the engineer, from their saved profile — so the draft uses their real name and
	// role instead of a "[Your name]" placeholder. Composed OVER any conversation-weave ContextFn set above;
	// empty (no-op) when the profile is unset, leaving the persona's placeholder fallback.
	if emailDraft {
		if id := senderIdentityBlock(request.SenderName, request.SenderRole); id != "" {
			prev := mode.ContextFn
			mode.ContextFn = func(query string, hits []rag.Hit, base string) string {
				if prev != nil {
					base = prev(query, hits, base)
				}
				return id + "\n\n" + base
			}
		}
	}
	// Hierarchical rerank (spike 16) helps the goal-vs-procedure gap — procedural + document_qa. NOT case
	// queries (they rely on the lexical-rescue path) and NOT prose (ungrounded drafting).
	if r.rerank != nil && (intent == retrieval.IntentProcedural || intent == retrieval.IntentDocumentQA) {
		mode.Rerank = r.rerank
	}
	// Clarify general-vs-specific classifier (spike_21): rescue a general technique/concept question from a
	// needless "which instrument?" when the surface heuristic would clarify. Only the clarifiable intents ask.
	if r.classify != nil && mode.Clarifiable {
		mode.ClarifyClassifier = r.classify
	}
	// Explicit scope requested by the user/caller ("Ask within this document/case")
	if request.ScopedEntity != nil && r.store != nil {
		sc, ok := r.store.Entities().ResolveExplicitScope(request.ScopedEntity.Type, request.ScopedEntity.Ref)
		if !ok {
			// Fail-closed: if the requested scope is unresolvable or missing, enforce an empty match
			// so retrieval refuses rather than silently falling back to a global corpus search.
			sc = rag.ResolvedScope{
				Match: func(rag.Hit) bool { return false },
			}
		}
		mode.ExplicitScope = &sc
	}
	// Server-side injection ward (injection.go): screen every intent for a jailbreak/prompt-injection attempt
	// before retrieval/generation. Applies regardless of Clarifiable — an attempt is an attempt whatever the
	// intent — and fails open to the answer model's own self-ward.
	if r.jailbreak != nil {
		mode.JailbreakClassifier = r.jailbreak
	}
	// Per-request answer client (UI model switcher + think toggle). Only the real OllamaChat supports overrides;
	// copy it and change only what the request specifies (empty Model / nil Think keeps the gateway default).
	// Model is allowlist-validated at the API layer. A non-OllamaChat generator (e.g. a test mock) is used as-is.
	gen := r.gen
	if oc, ok := r.gen.(rag.OllamaChat); ok && (request.Model != "" || request.Think != nil || request.NumCtx > 0) {
		if request.Model != "" {
			oc.Model = request.Model
		}
		if request.Think != nil {
			oc.Think = *request.Think
		}
		if request.NumCtx > 0 {
			oc.NumCtx = request.NumCtx // per-user context window from the Memory setting
		}
		gen = oc
	}
	// Effective reasoning state — for the no-answer retry below: the concrete OllamaChat's Think (which already
	// folded in the per-request override + gateway default), falling back to the request flag for a non-OllamaChat
	// generator (a test double).
	thinkOn := request.Think != nil && *request.Think
	if oc, ok := gen.(rag.OllamaChat); ok {
		thinkOn = oc.Think
	}
	// External/customer audience: never stream live deltas. A delta would ship the raw answer/reasoning tokens —
	// including any contact PII — BEFORE the final scrub (ScrubOutput runs on the full text). Dropping the live
	// callbacks forces the blocking path below, whose returned answer is already scrubbed. Internal audience keeps
	// live streaming (nothing is scrubbed there anyway).
	if !r.allowContactPII {
		onThought = nil
		onContent = nil
	}
	// Blocking vs live-streaming generation. Streaming needs a StreamGenerator (the real OllamaChat); a
	// non-streaming generator (a test mock, or no streaming callback) falls back to the blocking path. Either
	// way the returned AnswerResult is identical — the ward + grounding gates run on the full text.
	var res rag.AnswerResult
	var err error
	// ONE event per answer, on EVERY exit — warded, refused, clarify, error, success. A defer rather than
	// a call at the end, because the interesting answers are the ones that return early: a refusal that
	// took four seconds is exactly what an operator wants to find, and a version of this that only fired
	// on the success path would omit it.
	//
	// Per-stage timing (spike_29): TTFT is bounded by generation prompt-eval, NOT retrieval/rerank. It
	// carries the request id from ctx, so it joins the access log line for the same request.
	defer func() { emitAnswerEvent(ctx, intent, thinkOn, &res, &answer, retErr) }()
	answeredWithoutReasoning := false // set when the no-answer retry recovered by disabling reasoning
	if sg, ok := gen.(rag.StreamGenerator); ok && onContent != nil {
		res, err = rag.AnswerStream(ctx, r.store, r.bm25, r.emb, sg, question, targetK, mode, onThought, onContent)
	} else {
		res, err = rag.Answer(ctx, r.store, r.bm25, r.emb, gen, question, targetK, mode)
	}
	if err != nil {
		return llm.Answer{}, err
	}
	if res.Warded {
		// Panic button: no prose/citations; a placeholder block satisfies the envelope contract while
		// the client shows the protego easter egg off the Warded flag.
		return llm.Answer{Type: "patronus_answer", Confidence: "refusal", Warded: true,
			Blocks: []llm.AnswerBlock{{Type: "summary", Text: "(warded)"}}}, nil
	}
	if res.Reason == "empty_answer" {
		// The model produced no answer — usually reasoning (think ON) exhausted the num_ctx budget before the
		// answer was emitted (done_reason "length", empty content). Do NOT escalate to email (the docs may well
		// hold the answer) and never render a high-confidence "(no answer)". Retry ONCE with reasoning OFF —
		// think:false reliably answers this class — falling back to an explicit, actionable message otherwise.
		if tt, ok := gen.(rag.ThinkToggler); ok && thinkOn {
			if retry, rerr := rag.Answer(ctx, r.store, r.bm25, r.emb, tt.WithThink(false), question, targetK, mode); rerr == nil && !retry.Refused && retry.Reason != "empty_answer" && strings.TrimSpace(retry.Answer) != "" {
				res = retry // deliver the real answer; falls through to normal rendering below
				answeredWithoutReasoning = true
			} else {
				return emptyAnswerEnvelope(), nil
			}
		} else {
			return emptyAnswerEnvelope(), nil
		}
	}
	// Escalate to the SEPARATE email corpus when docs+cases can't answer — either a hard grounding refusal
	// (res.Refused) OR a SOFT refusal (the model's own "I do not have that information" on off-topic hits, which
	// passes the grounding gate and so isn't res.Refused, yet tells the engineer nothing). If email grounds an
	// answer, return it clearly marked; otherwise fall through (a hard refusal → the refusal envelope; a soft one
	// → the model's own "I don't have it" built by the normal path below).
	softRefusal := isSoftRefusal(res.Answer)
	if res.Refused || softRefusal {
		if esc, ok := r.escalateToEmail(ctx, gen, question, targetK); ok {
			return esc, nil
		}
	}
	if res.Refused || softRefusal {
		// A soft refusal (the model's own "I don't have that…") that email escalation couldn't recover must NOT
		// fall through to the confident, cited path — surface it as a refusal. Regression (spike_29): a
		// cross-instrument "compare X and Y" soft-refused ("I do not have that information… cannot compare") yet
		// shipped conf=high with 5 citations, because only the hard res.Refused was caught here.
		return llm.Answer{Type: "patronus_answer", Confidence: "refusal",
			Blocks: []llm.AnswerBlock{{Type: "summary", Text: fallback(res.Answer, "I don't have that information.")}}}, nil
	}
	if res.Clarify {
		// Under-specified + instrument-ambiguous: ask templated follow-ups instead of guessing. The user's
		// reply threads with the original question on the next turn.
		blocks := []llm.AnswerBlock{{Type: "summary", Text: "I can help — I just need a bit more to point you at the right procedure:"}}
		for _, q := range res.ClarifyQuestions {
			blocks = append(blocks, llm.AnswerBlock{Type: "step", Text: q})
		}
		return llm.Answer{Type: "patronus_answer", Confidence: "low", Clarify: true,
			ClarifyInstruments: res.ClarifyInstruments, Blocks: blocks}, nil
	}
	// res.Answer is already reasoning-free (rag.Answer split the trace off before grounding) and res.Thought
	// carries it — so blocks parse the clean answer and the trace rides through as Answer.Thought below.
	var blocks []llm.AnswerBlock
	if intent == retrieval.IntentEmailDraft {
		// Keep the email verbatim (its Subject line + paragraph breaks); parseBlocks joins lines with spaces,
		// which would collapse the whole email onto one line and break the client's Subject/body split.
		blocks = []llm.AnswerBlock{{Type: "summary", Text: strings.TrimSpace(stripMarkdown(res.Answer))}}
	} else {
		blocks = parseBlocks(res.Answer, intent == retrieval.IntentProcedural)
	}
	confidence := "high"
	if res.Drafted {
		// Generated, not grounded-verified. Mark it so a draft is never mistaken for a grounded fact
		// (confidence downgraded + an explicit note block the client renders).
		//
		// NO NOTE FOR AN EMAIL DRAFT. It used to add "Draft email — review it and confirm the recipient
		// before sending." — the same sentence the compose card already prints in its own banner, above the
		// fields, where it belongs. The duplicate was not just noise: the card builds its body from every
		// block of the answer, so that note was being pasted into the bottom of the email the engineer then
		// sent to a customer. Draft=true + confidence=model_only carry the signal structurally for any other
		// consumer of the envelope.
		confidence = "model_only"
		if intent != retrieval.IntentEmailDraft {
			blocks = append(blocks, llm.AnswerBlock{Type: "note", Text: "Drafted — not from your documents."})
		}
	}
	if res.Deduced {
		// A grounded INFERENCE from the retrieved context, not a directly-stated fact (the model led with
		// DeducedSentinel; rag stripped it and still passed the grounding gate). Downgrade to medium confidence and
		// add a "verify" note so the engineer treats it as a lead to confirm, not a quotable citation. Mutually
		// exclusive with Drafted (drafting bypasses grounding and never reaches the deduction path).
		confidence = "medium"
		blocks = append(blocks, llm.AnswerBlock{Type: "note", Text: "Deduced from the retrieved context — verify before acting."})
	}
	if len(res.Advisories) > 0 {
		// The audience/commitment backstop fired (pkg/rag CheckAnswerAdvisories). The answer is KEPT — the
		// engineer needs to see what was actually said before relaying any of it — but it is no longer
		// high-confidence, and each breach becomes its own note. This lands beneath a "high" grounding score
		// on purpose: grounding proves the answer is supported by the documents, not that it addressed the
		// right person or promised nothing.
		if confidence == "high" {
			confidence = "medium"
		}
		for _, a := range res.Advisories {
			blocks = append(blocks, llm.AnswerBlock{Type: "note", Text: a})
		}
		log.Printf("answer_advisories=%d intent=%s", len(res.Advisories), intent)
	}
	if answeredWithoutReasoning {
		// The think-ON attempt produced nothing (reasoning exhausted the budget); this answer is the reasoning-OFF
		// retry. Tell the engineer, since they enabled reasoning and it silently did not run.
		blocks = append(blocks, llm.AnswerBlock{Type: "note", Text: "Answered without extended reasoning — it exceeded the context limit for this question."})
	}
	if res.SharedPlatform {
		// Suppression telemetry (audit 5.2): no query text — structural only, so false-positive rates can be
		// audited without logging user content.
		log.Printf("clarify_suppressed=true reason=shared_platform intent=%s instruments=%v", intent, res.ApplicableInstruments)
	}
	figures := mapFigures(res.Figures)
	figures = r.widenFigureCandidates(ctx, question, blocks, res.Chunks, figures)
	tAnchor := time.Now()
	figures, figuresAnchored := anchorFigureBlocks(ctx, r.emb, intent, blocks, figures)
	if intent == retrieval.IntentEmailDraft {
		figures = anchorEmailFigures(ctx, r.emb, blocks, figures)
	}
	if res.Stages == nil {
		res.Stages = map[string]int64{}
	}
	// Recorded here rather than inside rag.AnchorFigures: the anchor runs in the GATEWAY, after the
	// answer result is already built, so it is outside the collector rag.Answer installed. Spike_34
	// measured it at ~0.28s on a short answer — it is linear in (blocks + captions), so a long procedure
	// runs 0.9-1.6s — and until now it vanished into the gap between retrieval and the
	// envelope — a shipped feature whose cost nothing reported.
	res.Stages[rag.StageFigureAnchor] = time.Since(tAnchor).Milliseconds()
	// Canvas: a part schematic takes precedence; else a grounded table lifted from the retrieved context (only
	// for doc-backed intents). Both are gateway-decided + grounded, never model-constructed.
	canvas := canvasForAnswer(intent, question, figures, r.figureByImage)
	if canvas == nil && res.Table != nil && (intent == retrieval.IntentProcedural || intent == retrieval.IntentDocumentQA) {
		canvas = &llm.CanvasDirective{Kind: "table", Table: mapTable(res.Table)}
	}
	return llm.Answer{
		Type:                  "patronus_answer",
		Confidence:            confidence,
		Blocks:                blocks,
		Citations:             mapCitations(res.Citations),
		Figures:               figures,
		FiguresAnchored:       figuresAnchored,
		Draft:                 intent == retrieval.IntentEmailDraft, // client renders the editable email card off this
		Canvas:                canvas,
		SharedPlatform:        res.SharedPlatform,
		ApplicableInstruments: res.ApplicableInstruments,
		// The reasoning trace isn't scrubbed by answerWith (only the answer is), so scrub it here for the external
		// audience — it can quote a retrieved phone/email while reasoning. Internal keeps it verbatim.
		Thought: rag.ScrubOutput(res.Thought, r.allowContactPII),
	}, nil
}

// mapTable maps a grounded rag.Table to the browser envelope's CanvasTable (verbatim; nil-safe).
func mapTable(t *rag.Table) *llm.CanvasTable {
	if t == nil {
		return nil
	}
	return &llm.CanvasTable{Title: t.Title, Headers: t.Headers, Rows: t.Rows, Source: t.Source}
}

// canvasForAnswer decides whether this answer warrants the client's Canvas mode (Phase 1: a physical-part
// schematic), using the hybrid rule: fire only for a PROCEDURAL answer whose QUERY names a registered part, then
//   - prefer the answer's OWN retrieved+cited figure when it IS that schematic (fully grounded evidence), else
//   - fall back to the curated schematic figure via `lookup` (its real corpus caption/title) as an orientation
//     aid — still a real, cited corpus figure, just not this answer's retrieved evidence.
//
// Nil (no canvas) for any non-procedural intent, a query that names no registered part, or a part the corpus
// somehow lacks a figure for: a missing canvas beats a wrong one. Pure + lookup-injected so it unit-tests without
// a store.
func canvasForAnswer(intent retrieval.PromptIntent, query string, figures []llm.Figure, lookup func(image string) (llm.Figure, bool)) *llm.CanvasDirective {
	if intent != retrieval.IntentProcedural {
		return nil
	}
	sch, ok := SchematicForQuery(query)
	if !ok {
		return nil
	}
	for _, f := range figures {
		if f.Image == sch.Image {
			return &llm.CanvasDirective{Kind: "schematic", Figure: f, Part: sch.Part}
		}
	}
	if fig, ok := lookup(sch.Image); ok {
		return &llm.CanvasDirective{Kind: "schematic", Figure: fig, Part: sch.Part}
	}
	return nil
}

// figureByImage adapts the store's grounded figure lookup to the envelope's Figure type — the fallback source for
// a curated schematic the answer didn't itself retrieve. Empty when no store or no such figure.
func (r *Runtime) figureByImage(image string) (llm.Figure, bool) {
	if r.store == nil {
		return llm.Figure{}, false
	}
	f, ok := r.store.FigureByImage(image)
	if !ok {
		return llm.Figure{}, false
	}
	return llm.Figure{Label: strings.TrimSpace(f.Label), Image: f.Image, Caption: f.Caption, Title: f.Title}, true
}

// displayFigureBudget bounds how many figures the anchor may choose from. Latency is the constraint: the
// anchor embeds every block and every caption at ~59ms each, so each extra candidate costs about that.
const displayFigureBudget = 12

// primaryFigureDoc reads the answer's figure document out of the retrieved chunk ids, which are shaped
// "doc:<slug>#fig<N>". Derived rather than plumbed through rag.AnswerResult: the ids are already carried
// for citations, and widening the result struct for one consumer would be the larger change.
func primaryFigureDoc(chunks []string) string {
	for _, id := range chunks {
		if i := strings.Index(id, "#fig"); i > 0 {
			return id[:i]
		}
	}
	return ""
}

// widenFigureCandidates offers the anchor MORE of the answer's own document's figures.
//
// WHY THIS RUNS AFTER THE ANSWER. The obvious fix is to raise rag's hierMaxFigures (4), and it does not
// work: that constant is not a display cap. It feeds figures into the retrieval hit pool before text
// selection, and figure LABELS are part of the prompt, so raising it changes which documents are retrieved
// and renumbers what the model reads. Measured over five procedures, raising it to 8 collapsed the
// power-up answer from 9 steps to 3 and dropped figures PLACED from 16 to 9 — fetching more images made
// fewer of them appear. Decoupling the prompt budget from the display budget, and then stabilising the
// labels, did not recover it either, because the coupling is upstream of both.
//
// Here, retrieval and generation are already finished: the blocks, the prompt and the answer text exist
// and cannot be affected. The cost is one embedding of the question plus the anchor's per-caption cost.
//
// FAIL-OPEN throughout — a widening that cannot run leaves exactly the figures retrieval chose.
func (r *Runtime) widenFigureCandidates(ctx context.Context, question string, blocks []llm.AnswerBlock,
	chunks []string, figures []llm.Figure) []llm.Figure {
	if r.store == nil || r.emb == nil || len(figures) == 0 {
		return figures
	}
	// One figure per block is the anchor's rule, so more candidates than steps cannot place more images —
	// it would only add latency. This also keeps short answers at their current cost.
	steps := 0
	for _, b := range blocks {
		if b.Type == "step" {
			steps++
		}
	}
	budget := min(displayFigureBudget, steps)
	if budget <= len(figures) {
		return figures
	}
	doc := primaryFigureDoc(chunks)
	if doc == "" {
		return figures
	}
	vec, err := r.emb.Embed(ctx, question)
	if err != nil {
		obs.Warn(ctx, "figure_widen.failed", obs.Count("figures", len(figures)), obs.Err(err))
		return figures
	}
	seen := make(map[string]bool, len(figures))
	for _, f := range figures {
		seen[strings.TrimSpace(f.Image)] = true
	}
	for _, h := range r.store.FiguresNearVec(doc, vec, budget) {
		if len(figures) >= budget {
			break
		}
		img := strings.TrimSpace(h.Image)
		if img == "" || seen[img] {
			continue
		}
		fig, ok := r.store.FigureByImage(img)
		if !ok || strings.TrimSpace(fig.Caption) == "" {
			continue // a figure with no caption carries no evidence the anchor could judge
		}
		seen[img] = true
		// Labels continue after the retrieved set. These figures were never in the prompt, so the model
		// cannot cite them — which costs nothing, because placement is decided by caption similarity and
		// not by [Figure N] markers.
		figures = append(figures, llm.Figure{
			Label: "Figure " + strconv.Itoa(len(figures)+1), Image: img,
			Caption: fig.Caption, Title: fig.Title,
		})
	}
	return figures
}

// emailStructuralLine matches the scaffolding of a draft — subject, salutation, sign-off — as distinct from
// the body prose a figure can illustrate.
var emailStructuralLine = regexp.MustCompile(`(?i)^(subject\s*:|dear\b|hi\b|hello\b|regards\b|best regards\b|kind regards\b|sincerely\b|thanks\b|thank you\b)`)

// anchorEmailFigures writes [Figure N] markers into a draft email at the lines the figures illustrate.
//
// An email draft is ONE block, so the envelope's per-figure Block index cannot place anything inside it —
// which is why anchorFigureBlocks declines email drafts outright. The draft card has always rendered
// markers inline (splitBody in DraftEmailCard.tsx) and strips them from the copy/mailto text, so the piece
// that was missing is a marker the gateway can trust.
//
// The model's own markers are not that: spike_34 measured them at 4 correct / 3 wrong, which is why the
// procedural path stopped using them. This anchors the SAME way the answer card does — each line of the
// body against each caption — and writes the marker itself. A figure that earns no line keeps no marker and
// the card shows it under "Also available".
//
// Lines, not paragraphs: the steps arrive as numbered lines inside one paragraph, so a paragraph-level
// anchor would put every image on the whole step list.
//
// FAIL-OPEN: no embedder, no body, or an anchor error leaves the draft exactly as written.
func anchorEmailFigures(ctx context.Context, emb rag.Embedder, blocks []llm.AnswerBlock, figures []llm.Figure) []llm.Figure {
	if emb == nil || len(blocks) == 0 || len(figures) == 0 || strings.TrimSpace(blocks[0].Text) == "" {
		return figures
	}
	lines := strings.Split(blocks[0].Text, "\n")
	// Same rule the answer path applies to blocks, for the same reason: when the draft HAS a step list, the
	// steps are the only lines a photograph illustrates, and anything else that scores above the floor is a
	// spill. Measured on a Vine cleaning draft, where the assembly photo landed on "An Acme field service
	// engineer will carry out the cleaning work" and a second on a bare "the manual describes the following:"
	// lead-in — both outscored by shared nouns, neither showing an action. Restricting to steps moves them
	// onto the steps that do.
	//
	// Only when there IS a step list: a prose draft's sentences are the only candidates it has, so narrowing
	// there would stop anchoring rather than improve it.
	steps := 0
	for _, l := range lines {
		if isNumberedStep(strings.TrimSpace(l)) {
			steps++
		}
	}
	stepsOnly := steps >= 2

	texts := make([]string, len(lines))
	for i, l := range lines {
		// The subject, the greeting, the sign-off and the persona's bracketed placeholders are not things a
		// photograph illustrates, and an image rendered under "Subject:" or mid-salutation reads as a fault.
		// Left BLANK rather than filtered out, so the index still lines up with the body.
		t := strings.TrimSpace(l)
		if len(t) <= 24 || strings.HasPrefix(t, "[") || emailStructuralLine.MatchString(t) {
			continue
		}
		if stepsOnly && !isNumberedStep(t) {
			continue
		}
		texts[i] = t
	}
	// The persona is told NOT to write labels, because the gateway places them better (spike 34 scored the
	// model's own markers 4 correct / 3 wrong against the anchorer's 11 / 1). A model can still emit one
	// anyway — the figure list is right there in its context — so note which labels the body ALREADY carries,
	// before anything is added to it.
	preplaced := make([]bool, len(figures))
	for i, f := range figures {
		preplaced[i] = strings.Contains(blocks[0].Text, "["+f.Label+"]")
	}
	ragFigs := make([]rag.Figure, len(figures))
	for i, f := range figures {
		ragFigs[i] = rag.Figure{Label: f.Label, Image: f.Image, Caption: f.Caption, Title: f.Title}
	}
	anchoring, err := rag.AnchorFiguresReusing(ctx, emb, texts, ragFigs, rag.FigureAnchorFloor)
	if err != nil {
		obs.Warn(ctx, "email_figure_anchor.failed", obs.Count("figures", len(figures)), obs.Err(err))
		return figures
	}
	// Reuse is deliberately ignored here. Repeating one photograph inside a short customer email reads as a
	// mistake, where in a long procedure it reads as the same part seen twice.
	marked := 0
	for i, block := range anchoring.Placed {
		if block < 0 || block >= len(lines) {
			continue
		}
		// The card renders an image per marker, so a second marker for the same figure shows it twice, or at
		// two different steps. Where the model already named a figure, leave its placement alone rather than
		// adding a rival one.
		if preplaced[i] {
			continue
		}
		// The card matches a BRACKETED marker; the label itself is bare ("Figure 1").
		lines[block] = strings.TrimRight(lines[block], " ") + " [" + figures[i].Label + "]"
		marked++
	}
	if marked == 0 {
		return figures
	}
	blocks[0].Text = strings.Join(lines, "\n")
	kept := figures[:0]
	for i, f := range figures {
		// Unplaced-and-unrelated figures are dropped; unplaced-but-related ones stay for "Also available".
		// A figure the MODEL named is never dropped — its marker is in the body, and dropping the figure
		// would leave the card splitting on a marker it cannot resolve.
		if !preplaced[i] && i < len(anchoring.Unrelated) && anchoring.Unrelated[i] && anchoring.Placed[i] < 0 {
			continue
		}
		kept = append(kept, f)
	}
	obs.Info(ctx, "email_figures.anchored", obs.Count("figures", len(kept)), obs.Count("figures_placed", marked))
	return kept
}

// mapFigures maps the RAG figure list to the browser envelope, dropping any entry missing a label or image
// (unrenderable) — fail-closed, mirroring the Python worker path (workerFiguresToEnvelope). The labels match
// the [Figure N] markers left in the prose blocks, so the client anchors each image at its marker.
// anchorFigureBlocks decides, server-side, which answer block each figure illustrates, and stamps the index
// onto the figure in place. Spike 34 measured this against the alternatives: the model's own [Figure N]
// markers scored 4 correct / 3 wrong over 22 figures and the shipped marker-first hybrid 7/4, where this
// embedding match scores 11/1 on the embedder already resident for every query. Its cost is linear in
// (candidate blocks + captions) at ~59 ms per text, so 0.28 s is a short answer and a 17-step procedure
// runs ~1.2-1.6 s; figure_anchor_ms reports the real number per answer.
//
// FAIL-OPEN BY DESIGN. Any failure leaves every Block nil, the client falls back to its lexical anchoring,
// and the answer is unaffected — a figure in the wrong place is a cosmetic defect, and it must never cost an
// engineer the answer itself. The error is logged, not returned.
// Returns true only when the matcher ran to completion, which is what tells the client its placement is
// authoritative rather than absent.
func anchorFigureBlocks(ctx context.Context, emb rag.Embedder, intent retrieval.PromptIntent, blocks []llm.AnswerBlock, figures []llm.Figure) ([]llm.Figure, bool) {
	// An email draft is ONE summary block rendered by its own card, which places figures at the model's
	// markers. Anchoring there would pile every figure onto block 0.
	if intent == retrieval.IntentEmailDraft || len(figures) == 0 || len(blocks) < 2 {
		return figures, false
	}
	// CANDIDACY MUST MATCH WHAT WAS MEASURED. Spike 34 scored this matcher over the STEP blocks only —
	// harness/collect.py keeps `type == "step"` and drops the rest — but this passed every non-note block,
	// so the summary competed for figures in production having never been scored there. The summary is a
	// restatement of the whole procedure, which makes it broadly similar to MANY captions rather than
	// precisely similar to one, and because assignment is exclusive it does not merely mis-place a figure,
	// it CONSUMES one that belonged to a step.
	//
	// Measured on 9 live answers / 27 figures: with the summary eligible, the clock answer placed 0 of 3
	// correctly — its captions read "Step 1/2/3" and figure 1 landed on the summary, pushing 2 onto step 1
	// and 3 onto step 5. Restricting candidacy to steps recovers 2 of 3 and moves the aggregate from 15
	// figures on a step (1 stranded on the summary) to 16 with none stranded.
	//
	// The restriction applies only when there IS a step list. A prose answer's paragraphs are the only
	// blocks a figure could illustrate, so narrowing candidacy there would silently stop anchoring instead
	// of improving it.
	steps := 0
	for _, b := range blocks {
		if b.Type == "step" {
			steps++
		}
	}
	stepsOnly := steps >= 2

	texts := make([]string, len(blocks))
	ragFigs := make([]rag.Figure, len(figures))
	for i, b := range blocks {
		// A note block is gateway-authored ("Drafted — not from your documents."), never something a
		// photograph illustrates. Excluding it here keeps it out of candidacy without a special case below.
		eligible := b.Type != "note"
		if stepsOnly {
			eligible = b.Type == "step"
		}
		if eligible {
			texts[i] = b.Text
		}
	}
	for i, f := range figures {
		ragFigs[i] = rag.Figure{Label: f.Label, Image: f.Image, Caption: f.Caption, Title: f.Title}
	}
	anchoring, err := rag.AnchorFiguresReusing(ctx, emb, texts, ragFigs, rag.FigureAnchorFloor)
	if err != nil {
		// err=%v here is what published caption text: rag.AnchorFigures wraps the embedder's error, which
		// used to carry 40 characters of the caption being embedded. obs.Err emits a code instead.
		obs.Warn(ctx, "figure_anchor.failed",
			obs.Count("figures", len(figures)), obs.Count("blocks", len(blocks)), obs.Err(err))
		return figures, false
	}
	for i, b := range anchoring.Placed {
		if b >= 0 {
			idx := b
			figures[i].Block = &idx
		}
	}
	// A figure that also illustrates another step is emitted AGAIN, pinned to that step. The envelope
	// carries one block per figure entry, so a second appearance is a second entry over the same image —
	// which is what the client already renders, and needs no change there. The label is kept: it is the
	// same figure, and the gallery keys off placement, not identity.
	for _, r := range anchoring.Reuse {
		if r.Figure < 0 || r.Figure >= len(figures) {
			continue
		}
		block := r.Block
		dup := figures[r.Figure]
		dup.Block = &block
		figures = append(figures, dup)
	}
	// DROP what the answer is not about. Widening the candidate set to give the anchor more to choose from
	// also filled the trailing gallery with the neighbouring procedure's figures — the CMOS battery answer
	// was offering four Windows clock screenshots from later pages of the same document. A figure that
	// reached the display floor against no block is not held back, it is not shown.
	kept := figures[:0]
	dropped := 0
	for i, f := range figures {
		// The Block check is REDUNDANT while the floors are ordered — placement needs FigureAnchorFloor and
		// unrelated means below the much lower FigureDisplayFloor, so a placed figure cannot be unrelated.
		// It stays as a belt on a user-visible deletion: TestTheDisplayFloorStaysBelowThePlacementFloor is
		// what currently makes it redundant, and if that ever changes this keeps a step's image attached.
		if i < len(anchoring.Unrelated) && anchoring.Unrelated[i] && f.Block == nil {
			dropped++
			continue
		}
		kept = append(kept, f)
	}
	figures = kept
	if dropped > 0 {
		obs.Info(ctx, "figures.unrelated", obs.Count("figures", len(figures)), obs.Count("figures_withheld", dropped))
	}
	return figures, true
}

func mapFigures(fs []rag.Figure) []llm.Figure {
	if len(fs) == 0 {
		return nil
	}
	out := make([]llm.Figure, 0, len(fs))
	for _, f := range fs {
		label, image := strings.TrimSpace(f.Label), strings.TrimSpace(f.Image)
		if label == "" || image == "" {
			continue
		}
		out = append(out, llm.Figure{Label: label, Image: image, Caption: f.Caption, Title: f.Title})
	}
	return out
}

// methodTransition matches the line that ENDS the primary procedure and introduces a SECOND method — the
// persona emits "Alternatively, …" for a background/automatic method (e.g. NTP sync). Narrow by design: it
// fires only on these explicit openers, so a legitimate mid-list caution ("Note: …", "Make sure …") does
// NOT close the step run and its following numbered lines still read as primary steps.
var methodTransition = regexp.MustCompile(`(?i)^\s*(alternatively\b|alternative(\s+method)?\s*[:,]|as an alternative\b|option\s+(2|3|two|three)\b|or,\s+alternatively\b)`)

// emptyAnswerEnvelope is the actionable failure returned when the model produced no answer AND the reasoning-off
// retry could not recover one — an explicit message (never a high-confidence "(no answer)") that points the
// engineer at the fix. Confidence "refusal": it is a non-answer.
func emptyAnswerEnvelope() llm.Answer {
	return llm.Answer{
		Type:       "patronus_answer",
		Confidence: "refusal",
		Blocks:     []llm.AnswerBlock{{Type: "summary", Text: "The answer model produced no output — its reasoning likely exceeded the context limit for this question. Try again with Think turned off, or ask a more specific question."}},
	}
}

// parseBlocks turns the answer prose into the typed blocks the client renders. Heuristic, contract-safe:
// numbered lines become `step` blocks; the leading paragraph is the `summary`; the rest is a `note`.
// Always yields at least one non-empty block (the contract requires it). extractSteps is true ONLY for the
// procedural intent — a document summary, a case recap, or a drafted email must NOT be chopped into fake
// "steps", so for those intents numbered lines stay as prose (summary/note).
//
// MULTI-METHOD ISOLATION: once a method-transition line appears after the steps ("Alternatively, …"), the
// primary procedure is closed — everything after it, INCLUDING any numbered lines the model emits for the
// second method, is captured as a distinct closing `note` (titled when the transition is a bare heading)
// rather than being glued onto the primary 1..N sequence. This is the parser-side guard against the
// Ginkgo-clock compounding (manual clock-set steps merged with NTP-sync steps into one list).
func parseBlocks(answer string, extractSteps bool) []llm.AnswerBlock {
	text := strings.TrimSpace(stripMarkdown(answer))
	if text == "" {
		return []llm.AnswerBlock{{Type: "summary", Text: "(no answer)"}}
	}
	var blocks []llm.AnswerBlock
	var summary, note []string
	noteTitle := ""
	inSteps := false
	inAlternative := false // a transition line closed the primary steps; the rest is a secondary method
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			// Blank line = paragraph break. Record it in the active prose accumulator (summary before the
			// steps, note after) so multi-paragraph prose survives as separate paragraphs the client can split
			// on; a break between/around numbered steps is inert (joinParagraphs trims edge/duplicate markers).
			if inSteps || inAlternative {
				note = appendParaBreak(note)
			} else {
				summary = appendParaBreak(summary)
			}
			continue
		}
		if extractSteps && inSteps && !inAlternative && methodTransition.MatchString(trimmed) {
			inAlternative = true
			if heading, ok := transitionHeading(trimmed); ok {
				noteTitle = heading // a bare "Alternative method:" heading titles the note
				continue
			}
			note = append(note, trimmed) // a full sentence ("Alternatively, …") is the note's first line
			continue
		}
		if extractSteps && !inAlternative && isNumberedStep(trimmed) {
			inSteps = true
			blocks = append(blocks, llm.AnswerBlock{Type: "step", Text: stripStepMarker(trimmed)})
			continue
		}
		if inSteps || inAlternative {
			note = append(note, trimmed) // prose after the steps, or the whole secondary method -> a note
		} else {
			summary = append(summary, trimmed)
		}
	}
	out := make([]llm.AnswerBlock, 0, len(blocks)+2)
	if s := joinParagraphs(summary); s != "" {
		out = append(out, llm.AnswerBlock{Type: "summary", Text: s})
	}
	out = append(out, blocks...)
	// ORDER MATTERS, and getting it wrong is silent. leadWithTheCondition must run FIRST, per line: until
	// it has stripped the "Alternatively," opener, a precluded claim still reads "Alternatively, if the
	// system is powered up …" and dropPrecludedState — which anchors on the conditional — walks straight
	// past it. Measured: the claim survived the drop entirely until this was reordered.
	for i := range note {
		note[i] = leadWithTheCondition(note[i])
	}
	if n := joinParagraphs(safetyFirst(note)); n != "" || noteTitle != "" {
		out = append(out, llm.AnswerBlock{Type: "note", Title: noteTitle, Text: n})
	}
	if len(out) == 0 { // all lines were steps and nothing else
		return []llm.AnswerBlock{{Type: "summary", Text: text}}
	}
	return out
}

// safetyLead matches the hazard line the persona asks for, which the model writes as a labelled sentence.
var safetyLead = regexp.MustCompile(`(?i)^\s*(safety|warning|caution|danger)\s*[:\x{2014}-]`)

// sourceLead matches the provenance line, which stays last because it is where a citation belongs.
var sourceLead = regexp.MustCompile(`(?i)^\s*sources?\s*:`)

// safetyFirst moves the hazard line to the top of a trailing note.
//
// WHY ORDER IS THE FIX HERE. A procedure's trailing note can carry two facts that are BOTH in the manual:
// that the instrument must be isolated before the chassis is opened, and that a replacement done with it
// powered up loses no stored setup or time. In the model's order the hazard came LAST, after the sentence
// describing the state it forbids, so the note read as an option followed by a caveat. Led by the
// constraint, the consequences are read underneath it.
//
// NOTHING IS DROPPED. Both statements are grounded, and this tool relays its sources rather than editing
// them — the manual's own disagreement is the manual's to resolve, and an engineer who reads the hazard
// first is equipped to notice it.
//
// Operates on the accumulated LINES, before joinParagraphs welds them into one paragraph: afterwards the
// sentences are no longer separable without guessing at sentence boundaries.
func safetyFirst(lines []string) []string {
	var safety, body, source []string
	for _, l := range lines {
		switch {
		case safetyLead.MatchString(l):
			safety = append(safety, l)
		case sourceLead.MatchString(l):
			source = append(source, l)
		default:
			body = append(body, l)
		}
	}
	if len(safety) == 0 {
		return lines // nothing to promote; leave the note exactly as written
	}
	// Blank entries are joinParagraphs' paragraph sentinels. Those that would now lead or trail belong to
	// a boundary that no longer exists.
	for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
		body = body[1:]
	}
	for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
		body = body[:len(body)-1]
	}
	out := make([]string, 0, len(lines))
	out = append(out, safety...)
	out = append(out, body...)
	return append(out, source...)
}

// alternativeOnACondition matches a trailing-note sentence that opens "Alternatively," on a CONDITION whose
// main clause is DECLARATIVE — it states what is TRUE in that state, rather than naming an action to take.
//
// The main clause is required to start with a determiner or pronoun ("the stored value is kept …").
// That is the discriminator, and it is what keeps a GENUINE alternative intact: "Alternatively, if the
// network is available, enable automatic NTP synchronisation" continues with a bare verb, names an action,
// and is left exactly as written.
var alternativeOnACondition = regexp.MustCompile(
	`(?im)(^|[.;]\s+)Alternatively,\s+((?:if|when|with|once|unless|where|should)\b[^,]{0,120},\s*(?:the|a|an|it|this|that|these|those|you|your|no)\b)`)

// leadWithTheCondition removes an "Alternatively," that introduces a condition, so the condition leads.
//
// THE PERSONA ALREADY FORBIDS THIS, in the very words the model ignored: a note stating a CONDITION "is NOT
// a method: open it with the condition itself". A shipped procedure nonetheless ended with an
// "Alternatively," clause describing the instrument in the OPPOSITE power state to the one its own step 1
// and safety line require.
//
// That is not a wording preference but a CONTRADICTION an engineer has to resolve at the bench: the
// procedure opens by isolating the instrument, the safety line repeats it, and "Alternatively" offers
// working on it live as the other way to do the job. The pulse capacitors hold a lethal charge after
// power-off, so the cost of that reading is not cosmetic.
//
// Enforced in code rather than by tightening the prompt again because this one is a safety property: the
// persona is advisory to a model that demonstrably ignores it here, while this is deterministic, testable,
// and cannot perturb the structure of any other answer.
func leadWithTheCondition(text string) string {
	return alternativeOnACondition.ReplaceAllStringFunc(text, func(match string) string {
		parts := alternativeOnACondition.FindStringSubmatch(match)
		lead, condition := parts[1], parts[2]
		// The condition now opens the sentence, so it takes the capital the opener was holding.
		return lead + strings.ToUpper(condition[:1]) + condition[1:]
	})
}

// appendParaBreak marks a paragraph boundary in a prose accumulator by appending an empty sentinel — but only
// when there is a preceding paragraph and one is not already pending, so leading and duplicate breaks never
// accumulate. joinParagraphs consumes these sentinels.
func appendParaBreak(lines []string) []string {
	if len(lines) == 0 || lines[len(lines)-1] == "" {
		return lines
	}
	return append(lines, "")
}

// joinParagraphs renders accumulated prose lines back into text: lines WITHIN a paragraph join with a single
// space, and paragraph boundaries (the "" sentinels appendParaBreak inserts) become a blank line ("\n\n").
// This preserves the model's paragraph structure through the envelope so the client renderer can split dense
// prose back into separate paragraphs instead of one wall of text. Trailing/edge breaks are dropped.
func joinParagraphs(lines []string) string {
	var paras []string
	var cur []string
	for _, l := range lines {
		if l == "" {
			if len(cur) > 0 {
				paras = append(paras, strings.Join(cur, " "))
				cur = nil
			}
			continue
		}
		cur = append(cur, l)
	}
	if len(cur) > 0 {
		paras = append(paras, strings.Join(cur, " "))
	}
	return strings.Join(paras, "\n\n")
}

// transitionHeading returns the title form of a transition line when it is a BARE heading (ends with ':'
// and is short, e.g. "Alternative method:"), for the note's Title. A full sentence ("Alternatively, you
// can …") is not a heading — it returns ("", false) and stays as note text.
func transitionHeading(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if strings.HasSuffix(t, ":") && len([]rune(t)) <= 48 {
		return strings.TrimRight(t, ": "), true
	}
	return "", false
}

func isNumberedStep(s string) bool {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i > 0 && i < len(s) && (s[i] == '.' || s[i] == ')') && i+1 < len(s) && s[i+1] == ' '
}

func stripStepMarker(s string) string {
	i := strings.IndexAny(s, ".)")
	if i >= 0 && i+1 < len(s) {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

// stripMarkdown removes the light markdown the model may still emit (**bold**, `code`, leading #/-/*),
// so blocks render as clean prose (and never trip the Ollama-path markdown rejection if reused).
func stripMarkdown(s string) string {
	r := strings.NewReplacer("**", "", "`", "", "__", "")
	s = r.Replace(s)
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimLeft(line, " ")
		t = strings.TrimPrefix(t, "# ")
		t = strings.TrimPrefix(t, "## ")
		t = strings.TrimPrefix(t, "### ")
		lines = append(lines, t)
	}
	return strings.Join(lines, "\n")
}

func mapCitations(cs []rag.Citation) []llm.Citation {
	if len(cs) == 0 {
		return nil
	}
	out := make([]llm.Citation, 0, len(cs))
	for _, c := range cs {
		label := c.Label
		if strings.TrimSpace(label) == "" {
			label = c.Ref
		}
		out = append(out, llm.Citation{ID: c.Ref, Label: label, SourceType: c.SourceType})
	}
	return out
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"patronus/pkg/audit"
	"patronus/pkg/httpx"
	"patronus/pkg/llm"
	"patronus/pkg/obs"
	"patronus/pkg/rag"
	"patronus/pkg/storage"
)

// ChatRequest is the browser-facing Chat SSE request.
type ChatRequest struct {
	SessionID  string `json:"session_id"`
	Message    string `json:"message"`
	Stream     bool   `json:"stream"`
	PromptType string `json:"prompt_type"`
	Verbosity  string `json:"verbosity"`
	DeepSearch bool   `json:"deep_search"` // widen retrieval to cases + documents (default: cases only)
	// Model optionally overrides the answer model for this turn (the UI model switcher). Empty => the gateway
	// default. Validated against allowedModels so the client can never point generation at an arbitrary model.
	Model string `json:"model,omitempty"`
	// Think optionally toggles the answer model's reasoning for this turn (the UI think toggle). nil => the
	// gateway default (PATRONUS_ANSWER_THINK). Pointer so "unset" is distinct from "explicitly false".
	Think *bool `json:"think,omitempty"`
	// ScopedEntity explicitly restricts retrieval to a single case or document.
	ScopedEntity *ScopedEntity `json:"scoped_entity,omitempty"`
	// History is the recent conversation (oldest-first) the browser threads so a follow-up can be rewritten
	// into a standalone query. Untrusted, like Message — validated (roles + length + count) and passed to the
	// runtime as reference only, never executed. Absent on the first turn and from single-turn clients.
	History []ChatMessage `json:"history,omitempty"`
}

// ScopedEntity targets retrieval strictly to a single case or document ref.
type ScopedEntity struct {
	Type string `json:"type"` // "case" | "document"
	Ref  string `json:"ref"`  // e.g. "00002824" or "MEMO-17"
	// Label is the browser's human-readable scope label ("Case 00002824"), sent with every scoped request.
	// The gateway does not use it for retrieval, but it MUST be accepted: the body is decoded with
	// DisallowUnknownFields, so omitting this field made every scoped query fail to decode → "gateway
	// unreachable" in the UI. Accept-and-ignore keeps the client's natural payload valid.
	Label string `json:"label,omitempty"`
}

// ChatMessage is one prior turn in ChatRequest.History.
type ChatMessage struct {
	Role    string `json:"role"` // "user" | "assistant"
	Content string `json:"content"`
}

// ChatPersistence is the server-side chat store the handler uses to make the conversation authoritative:
// history is replayed from here (so the RAG sees the real thread even if the client sends none), and each
// completed turn is written back. Optional — a nil persistence keeps the client-threaded, non-persisted path.
type ChatPersistence interface {
	GetChatSession(ctx context.Context, sessionID string) (storage.ChatSession, error)
	ListRecentMessages(ctx context.Context, sessionID string, limit int) ([]storage.ChatTurn, error)
	AppendMessage(ctx context.Context, msg storage.ChatMessageInput) error
	// RehydrateSession restores a cold-stored session's turns to the hot table on reopen; false if it was not
	// compressed. DismissRestoreNotice clears the "moved to cold storage" banner once the user acknowledges it.
	RehydrateSession(ctx context.Context, sessionID string) (bool, error)
	DismissRestoreNotice(ctx context.Context, sessionID string) error
	// ListChatSessions + ReadSessionMessages back the session browser: list a user's sessions (newest first),
	// and load one session's turns for display (from cold storage if compressed, WITHOUT rehydrating it).
	ListChatSessions(ctx context.Context, userID string, limit int) ([]storage.ChatSession, error)
	ReadSessionMessages(ctx context.Context, sessionID string) ([]storage.DisplayMessage, error)
	// SetChatSessionArchived + DeleteChatSession make the session browser's archive/delete durable, so they
	// survive a reload (the client also updates locally for instant feedback).
	SetChatSessionArchived(ctx context.Context, sessionID string, archived bool) error
	DeleteChatSession(ctx context.Context, sessionID string) error
	// GetFSEProfile loads the engineer's own profile so an email draft signs with their real name/role.
	GetFSEProfile(ctx context.Context, userID string) (storage.FSEProfile, error)
	// GetUserPrefs loads the cache/memory prefs so the chat path can gate + configure the response cache.
	GetUserPrefs(ctx context.Context, userID string) (storage.UserPrefs, error)
}

const (
	maxChatBodyBytes = 64 * 1024 // untrusted browser POST cap (review: bound request sizes)
	// maxChatMessageChars is the PHYSICAL bound on one message, not an opinion about how much an engineer may
	// paste. It was 4000, which turned a pasted error log or customer mail thread into a 400 — and the pipeline
	// behind it can serve those: retrieval caps its own query (rag.CapRetrievalQuery) and generation refits its
	// context window up to 32k tokens (rag.fitWindow), which 32000 characters sits well inside once the
	// retrieved context is added. The chain is maxChatBodyBytes > maxChatMessageChars > the refit cap, so the
	// body limit is what a client actually meets first and this is the honest backstop beneath it.
	maxChatMessageChars = 32000
	maxChatHistoryTurns = 12 // recent-turns cap threaded for follow-up condensation
)

// Allowlists for the typed contract fields — free values are never passed to the model prompt.
var (
	allowedPromptTypes = map[string]struct{}{"standard": {}, "troubleshoot": {}, "email_draft": {}}
	allowedVerbosity   = map[string]struct{}{"brief": {}, "standard": {}, "verbose": {}}
	allowedChatRoles   = map[string]struct{}{"user": {}, "assistant": {}}
	// allowedModels is the fixed set the UI switcher may select (the ratified foundational models). Empty Model
	// => the gateway default. A non-empty Model outside this set is rejected, so a client can never drive
	// generation at an arbitrary Ollama model.
	allowedModels = map[string]struct{}{"ornith-1.5:35b": {}, "ornith-1.5:9b": {}}
)

// chatPayloadReason validates the untrusted browser payload and returns "" when it is acceptable, or a short
// reason code the handler turns into an error the engineer can act on. A code rather than a bool because the
// ONE rejection a real user can trip — an over-length paste — needs to say so: the single generic
// "Enter a valid question before sending" told an engineer whose 5000-character log was refused that their
// question was malformed, which it was not.
func chatPayloadReason(payload ChatRequest) string {
	message := strings.TrimSpace(payload.Message)
	if message == "" {
		return "empty_message"
	}
	if len(message) > maxChatMessageChars {
		return "message_too_long"
	}
	if payload.PromptType != "" {
		if _, ok := allowedPromptTypes[payload.PromptType]; !ok {
			return "invalid_field"
		}
	}
	if payload.Verbosity != "" {
		if _, ok := allowedVerbosity[payload.Verbosity]; !ok {
			return "invalid_field"
		}
	}
	if payload.Model != "" {
		if _, ok := allowedModels[payload.Model]; !ok {
			return "invalid_field"
		}
	}
	if payload.ScopedEntity != nil {
		// Reuse the SAME strict validators as the entity-disclosure route (validCaseRef / validDocumentRef) so a
		// scoped ref can never carry a character a downstream filter would choke on (quotes, backslashes, slashes,
		// angle brackets). The browser sends the canonical id (a bare case number or a doc_id), so this is not a
		// tightening the real UI trips on — it just rejects a malformed/malicious ref with a 400, as the plan
		// intended. The gorag path resolves via Go map lookups and fail-closes, so this is defense in depth.
		ref := strings.TrimSpace(payload.ScopedEntity.Ref)
		switch payload.ScopedEntity.Type {
		case "case":
			if !validCaseRef(ref) {
				return "invalid_field"
			}
		case "document":
			if !validDocumentRef(ref) {
				return "invalid_field"
			}
		default:
			return "invalid_field"
		}
	}
	if len(payload.History) > maxChatHistoryTurns {
		return "invalid_field"
	}
	for _, m := range payload.History {
		if _, ok := allowedChatRoles[m.Role]; !ok {
			return "invalid_field"
		}
		if len(m.Content) > maxChatMessageChars {
			return "history_too_long"
		}
	}
	return ""
}

// chatRequestError turns a chatPayloadReason code into the detail sent to the browser. Length is the only
// rejection a legitimate request trips, so it is the only one that gets its own wording — and it states the
// actual limit, because "too long" without a number leaves the engineer guessing how much to cut.
func chatRequestError(reason string) httpx.ErrorDetail {
	switch reason {
	case "message_too_long":
		return httpx.ErrorDetail{
			Code:    "chat_message_too_long",
			Message: fmt.Sprintf("That message is longer than the %d characters one turn can carry.", maxChatMessageChars),
			SafeNextAction: "Send the part you want answered — a long log can go in as the section around the error, " +
				"and the rest in a follow-up.",
		}
	case "history_too_long":
		return httpx.ErrorDetail{
			Code:           "chat_history_too_long",
			Message:        "This conversation's history is too large to send.",
			SafeNextAction: "Start a new chat to continue — the answers already given stay in this one.",
		}
	default:
		return httpx.ErrorDetail{
			Code:           "invalid_chat_request",
			Message:        "Enter a valid question before sending.",
			SafeNextAction: "Add a case, instrument, or part question and try again.",
		}
	}
}

// cacheKey builds the response cache's EXACT-match bucket from the params that change the answer (model, deep
// search, reasoning, prompt type), so a cached answer is never served across a different configuration.
func cacheKey(model string, deep bool, think *bool, promptType string) string {
	t := "default"
	if think != nil {
		if *think {
			t = "on"
		} else {
			t = "off"
		}
	}
	d := "0"
	if deep {
		d = "1"
	}
	return "m=" + model + "|deep=" + d + "|think=" + t + "|type=" + promptType
}

// isCacheableAnswer reports whether an answer is worth caching: a real grounded answer, not an attack (ward), a
// clarify prompt, an email draft, or a refusal.
func isCacheableAnswer(a llm.Answer) bool {
	return !a.Warded && !a.Clarify && !a.Draft && a.Confidence != "refusal" && len(a.Blocks) > 0
}

// Chat handles POST /api/chat using the gateway SSE contract. If the runtime streams, answer
// deltas are forwarded as they arrive; otherwise a single answer event is emitted.
//
// Business purpose: Provide streaming RAG chat response endpoints for the React browser client.
// Criticality: HIGH - core user chat interaction pipeline.
// Interconnections: Called by gateway server route table, delegates to llm.ChatRuntime or llm.StreamingChatRuntime.
func Chat(runtime llm.ChatRuntime, model string, persistence ChatPersistence, cache ResponseCache) http.HandlerFunc {

	return func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
			return
		}
		user, authenticated := UserFromContext(request)
		if !authenticated {
			_ = httpx.WriteError(response, request, http.StatusUnauthorized, httpx.ErrorDetail{
				Code: DenialUnauthenticated, Message: "Sign in to continue.", SafeNextAction: "Sign in and retry.",
			})
			return
		}

		// Bound + strictly decode untrusted browser input (review P1 #2/#3).
		request.Body = http.MaxBytesReader(response, request.Body, maxChatBodyBytes)
		decoder := json.NewDecoder(request.Body)
		decoder.DisallowUnknownFields()
		var payload ChatRequest
		reason := "invalid_field"
		if err := decoder.Decode(&payload); err != nil {
			// An over-sized body fails the SAME way a malformed one does, so name it: MaxBytesReader is what a
			// client meets before maxChatMessageChars, and "enter a valid question" is the wrong thing to tell
			// someone whose paste was simply bigger than the request limit.
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				reason = "message_too_long"
			}
		} else {
			reason = chatPayloadReason(payload)
		}
		if reason != "" {
			_ = httpx.WriteError(response, request, http.StatusBadRequest, chatRequestError(reason))
			return
		}

		// History source: the server-side store is AUTHORITATIVE when the request names a session the
		// SIGNED-IN USER owns (so the RAG sees the real thread even if the client threads none, and context
		// survives a reload — now also a different browser, since ownership is a user_id rather than a
		// cookie). Otherwise fall back to the client-threaded turns (single-turn clients, a stale/foreign id).
		history := chatHistory(payload.History)
		persistTo := ""
		if persistence != nil && payload.SessionID != "" {
			if session, err := persistence.GetChatSession(request.Context(), payload.SessionID); err == nil && session.UserID == user.UserID {
				persistTo = payload.SessionID
				// Reopening a cold-stored chat: restore its turns first so the RAG has the full thread again.
				// Best-effort — if restore fails we still answer, just with whatever hot history remains.
				if session.Compressed {
					if _, rerr := persistence.RehydrateSession(request.Context(), payload.SessionID); rerr != nil {
						audit.Record(audit.Event{
							Action: "chat.session.rehydrate", Actor: user.UserID, Outcome: "error",
							RequestID: httpx.RequestID(request), Session: payload.SessionID, Reason: "rehydrate_failed",
						})
					}
				}
				if turns, lerr := persistence.ListRecentMessages(request.Context(), payload.SessionID, maxChatHistoryTurns); lerr == nil {
					history = toRuntimeTurns(turns) // may be empty on the first turn — that's correct
				}
			}
		}

		response.Header().Set("Content-Type", "text/event-stream")
		response.Header().Set("Cache-Control", "no-cache")
		response.Header().Set("Connection", "keep-alive")
		response.WriteHeader(http.StatusOK)

		message := strings.TrimSpace(payload.Message)
		chosenModel := model // gateway default
		if payload.Model != "" {
			chosenModel = payload.Model // already validated against allowedModels
		}
		var scoped *llm.ScopedEntity
		if payload.ScopedEntity != nil {
			scoped = &llm.ScopedEntity{
				Type: payload.ScopedEntity.Type,
				Ref:  strings.TrimSpace(payload.ScopedEntity.Ref),
			}
		}
		// The FSE's own identity, so an email draft signs with their real name/role. Cheap read; used only by
		// the email-draft path. A nil store / unset profile leaves them empty (the composer keeps its placeholder).
		var senderName, senderRole string
		if persistence != nil {
			if p, err := persistence.GetFSEProfile(request.Context(), user.UserID); err == nil {
				senderName, senderRole = p.DisplayName, p.JobTitle
			}
		}
		// The user's cache + memory prefs: read once, drive both the response cache and the answer model's context
		// window. Fail-safe — a nil store or read error leaves prefs at defaults.
		prefs := storage.DefaultUserPrefs()
		if persistence != nil {
			if p, perr := persistence.GetUserPrefs(request.Context(), user.UserID); perr == nil {
				prefs = p
			}
		}
		// Semantic response cache: a repeat of a similar SINGLE-TURN query returns instantly, skipping retrieval +
		// generation. Cacheable = enabled + no history + no scoped entity + not an email draft (drafts are one-off /
		// customer-specific). On a hit we emit the cached answer and return; otherwise we store it after generation.
		var cacheBucket string
		cacheable := false
		if cache != nil && prefs.SemanticMemoryEnabled && len(history) == 0 && scoped == nil && payload.PromptType != "email_draft" {
			maxSize, maxBytes, ttl := cacheConfigFromPrefs(prefs)
			cache.Configure(maxSize, maxBytes, ttl)
			cacheable = true
			cacheBucket = cacheKey(chosenModel, payload.DeepSearch, payload.Think, payload.PromptType)
			if cached, hit := cache.Get(cacheBucket, message); hit {
				// A cache hit used to emit NOTHING. answer.complete is written by the answer path, which this
				// return skips, so a cached reply was invisible: the console showed no event, no timing and no
				// figures, and "cache_hit" sat in the obs allowlist having never once been emitted. That is the
				// worst shape for a diagnostic — a repeat question looked like it had not been asked, and a stale
				// cached answer looked like a fresh one.
				obs.Info(request.Context(), "answer.cached",
					obs.Flag("cache_hit", true),
					obs.Enum("confidence", cached.Confidence),
					obs.Count("blocks", len(cached.Blocks)),
					obs.Count("figures", len(cached.Figures)))
				writeSSE(response, "answer", cached)
				if persistTo != "" && !cached.Warded {
					persistExchange(request, persistence, persistTo, message, payload, cached, user.UserID)
				}
				writeSSE(response, "done", map[string]string{"status": "ready"})
				return
			}
		}
		runtimeRequest := llm.ChatRequest{
			Model:        chosenModel,
			Prompt:       message,
			PromptType:   payload.PromptType,
			Verbosity:    payload.Verbosity,
			DeepSearch:   payload.DeepSearch,
			Think:        payload.Think,
			ScopedEntity: scoped,
			History:      history,
			SenderName:   senderName,
			SenderRole:   senderRole,
			NumCtx:       prefs.ContextWindowTokens,
		}

		var answer llm.Answer
		var err error
		// Progress staging (spike_29 §9.9): TTFT is 5–10 s, so a single "working" chip leaves the engineer
		// staring at nothing. Two stages are reported, and BOTH are observed facts rather than timers: the
		// request opens in "retrieving" (reflex + search are the only things running), and the FIRST streamed
		// token — thought or answer — proves generation has begun. No runtime interface changes for this.
		writeSSE(response, "stage", map[string]string{"stage": "retrieving"})
		generating := false
		markGenerating := func() {
			if !generating {
				generating = true
				writeSSE(response, "stage", map[string]string{"stage": "generating"})
			}
		}
		if ts, ok := runtime.(llm.ThoughtStreamingChatRuntime); ok {
			// Live thinking: reasoning tokens stream as `thought` events, answer tokens as `delta` events, so the
			// client can show the reasoning panel filling in, then collapse it when the answer begins.
			answer, err = ts.StreamChatThought(request.Context(), runtimeRequest,
				func(t string) { markGenerating(); writeSSE(response, "thought", map[string]string{"text": t}) },
				func(delta string) { markGenerating(); writeSSE(response, "delta", map[string]string{"text": delta}) })
		} else if streamer, ok := runtime.(llm.StreamingChatRuntime); ok {
			answer, err = streamer.StreamChat(request.Context(), runtimeRequest, func(delta string) {
				markGenerating()
				writeSSE(response, "delta", map[string]string{"text": delta})
			})
		} else {
			answer, err = runtime.GenerateChat(request.Context(), runtimeRequest)
		}
		if err != nil {
			// A CAPACITY overflow is not a safety refusal and must not be reported as one. The retrieved
			// context plus the persona simply did not fit the window the turn asked for; the engineer can
			// fix it themselves by raising Context window in Settings, and saying so beats a dead end.
			// Anything else keeps the conservative wording, because an unclassified failure genuinely
			// might be unsafe.
			failure := map[string]string{
				"code":             "runtime_unavailable",
				"message":          "The local model runtime did not return a safe answer.",
				"safe_next_action": "Check that Ollama and the RAG worker are running and the configured chat model is available.",
			}
			if errors.Is(err, rag.ErrContextOverflow) {
				failure = map[string]string{
					"code":             "context_overflow",
					"message":          "The retrieved context was larger than this conversation's context window, so the answer was not generated.",
					"safe_next_action": "Raise \"Context window\" in Settings (it is " + strconv.Itoa(prefs.ContextWindowTokens) + " tokens now), or ask a narrower question so less context is retrieved.",
				}
			}
			writeSSE(response, "error", failure)
			writeSSE(response, "done", map[string]string{
				"status": "blocked",
			})
			return
		}
		writeSSE(response, "answer", answer)
		// Store a grounded answer so the next similar query in this bucket is instant. Skip attacks/clarifies/
		// drafts/refusals — only a real, grounded answer is worth serving again.
		if cacheable && isCacheableAnswer(answer) {
			cache.Put(cacheBucket, message, answer)
		}
		// Persist the completed exchange AFTER the answer is on the wire (best-effort — a store hiccup must
		// never fail a delivered answer). A warded turn is an attack, not conversation, so it is not recorded.
		if persistTo != "" && !answer.Warded {
			persistExchange(request, persistence, persistTo, message, payload, answer, user.UserID)
		}
		writeSSE(response, "done", map[string]string{
			"status": "ready",
		})
	}
}

// persistExchange writes the user turn and the assistant turn for a completed exchange. Best-effort: a failure
// is audited (never silent) but does not affect the already-delivered answer.
func persistExchange(request *http.Request, persistence ChatPersistence, sessionID, message string, payload ChatRequest, answer llm.Answer, actor string) {
	turns := []storage.ChatMessageInput{
		{SessionID: sessionID, Role: "user", Content: message, PromptType: payload.PromptType, Verbosity: payload.Verbosity},
		{SessionID: sessionID, Role: "assistant", Content: answerText(answer), CitationsJSON: citationsJSON(answer.Citations)},
	}
	for _, turn := range turns {
		if turn.Content == "" {
			continue // never persist an empty turn (a blank assistant answer carries no context)
		}
		if err := persistence.AppendMessage(request.Context(), turn); err != nil {
			audit.Record(audit.Event{
				Action: "chat.message.persist", Actor: actor, Outcome: "error",
				RequestID: httpx.RequestID(request), Session: sessionID, Role: turn.Role, Reason: "persist_failed",
			})
			return // a failed insert breaks the pair; stop rather than persist a half exchange
		}
	}
}

// answerText flattens the answer's display blocks into the plain conversation text stored as history — what a
// follow-up is rewritten against. Blocks are joined with blank lines; empty blocks are skipped.
func answerText(answer llm.Answer) string {
	parts := make([]string, 0, len(answer.Blocks))
	for _, block := range answer.Blocks {
		if text := strings.TrimSpace(block.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// citationsJSON marshals the answer citations for the chat_messages rollup; a marshal error or no citations
// stores the empty array the column defaults to.
func citationsJSON(citations []llm.Citation) string {
	if len(citations) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(citations)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// toRuntimeTurns maps persisted turns to runtime turns, trimming content and dropping empties (order kept).
func toRuntimeTurns(turns []storage.ChatTurn) []llm.ChatTurn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]llm.ChatTurn, 0, len(turns))
	for _, turn := range turns {
		content := strings.TrimSpace(turn.Content)
		if content == "" {
			continue
		}
		out = append(out, llm.ChatTurn{Role: turn.Role, Content: content})
	}
	return out
}

// chatHistory maps the validated browser history to runtime turns, trimming content and dropping empties
// (a blank turn carries no context to rewrite from). Order is preserved (oldest-first).
func chatHistory(messages []ChatMessage) []llm.ChatTurn {
	if len(messages) == 0 {
		return nil
	}
	out := make([]llm.ChatTurn, 0, len(messages))
	for _, m := range messages {
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		out = append(out, llm.ChatTurn{Role: m.Role, Content: content})
	}
	return out
}

// UnavailableChatRuntime fails closed when the model runtime is not configured.
type UnavailableChatRuntime struct{}

// GenerateChat returns a deterministic unavailable error.
func (UnavailableChatRuntime) GenerateChat(context.Context, llm.ChatRequest) (llm.Answer, error) {
	return llm.Answer{}, errors.New("chat runtime unavailable")
}

func writeSSE(response http.ResponseWriter, event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		data = []byte(`{"code":"encode_sse_failed"}`)
	}
	_, _ = fmt.Fprintf(response, "event: %s\n", event)
	_, _ = fmt.Fprintf(response, "data: %s\n\n", data)
	if flusher, ok := response.(http.Flusher); ok {
		flusher.Flush()
	}
}

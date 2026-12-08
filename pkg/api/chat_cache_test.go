package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"patronus/pkg/api"
	"patronus/pkg/llm"
	"patronus/pkg/storage"
)

// countingRuntime counts generations so a test can prove a cache hit SKIPS the model. Blocking path only
// (no StreamChat), so the handler calls GenerateChat.
type countingRuntime struct {
	answer llm.Answer
	calls  int
}

func (r *countingRuntime) GenerateChat(_ context.Context, _ llm.ChatRequest) (llm.Answer, error) {
	r.calls++
	return r.answer, nil
}

// fakeCache is an EXACT-match api.ResponseCache double (the real one is fuzzy; tests use identical queries).
type fakeCache struct {
	store              map[string]llm.Answer
	getCalls, putCalls int
}

func newFakeCache() *fakeCache { return &fakeCache{store: map[string]llm.Answer{}} }

func (c *fakeCache) Get(bucket, query string) (llm.Answer, bool) {
	c.getCalls++
	a, ok := c.store[bucket+"|"+query]
	return a, ok
}
func (c *fakeCache) Put(bucket, query string, a llm.Answer) {
	c.putCalls++
	c.store[bucket+"|"+query] = a
}
func (c *fakeCache) Configure(int, int, time.Duration) {}
func (c *fakeCache) Purge() time.Time                  { c.store = map[string]llm.Answer{}; return time.Now() }

func cacheableAnswer() llm.Answer {
	return llm.Answer{Type: "patronus_answer", Confidence: "high",
		Blocks: []llm.AnswerBlock{{Type: "summary", Text: "Set the clock in Settings."}}}
}

func sendChat(t *testing.T, h http.Handler, req api.ChatRequest) {
	t.Helper()
	body, _ := json.Marshal(req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest(httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(body))))
}

// A repeated single-turn query HITS the cache and skips generation; the first (miss) stores the answer.
func TestChat_ResponseCacheHitSkipsGeneration(t *testing.T) {
	rt := &countingRuntime{answer: cacheableAnswer()}
	fc := newFakeCache()
	h := http.HandlerFunc(signedIn(api.Chat(rt, "ornith:latest", &fakePersistence{}, fc)))

	sendChat(t, h, api.ChatRequest{Message: "how do I set the clock"})
	if rt.calls != 1 || fc.putCalls != 1 {
		t.Fatalf("first query must generate + store: calls=%d puts=%d", rt.calls, fc.putCalls)
	}
	sendChat(t, h, api.ChatRequest{Message: "how do I set the clock"})
	if rt.calls != 1 {
		t.Errorf("a repeated query must HIT the cache and NOT generate again: calls=%d", rt.calls)
	}
}

// Semantic cache OFF (memory setting) → the cache is bypassed entirely; every query generates.
func TestChat_CacheDisabledBypasses(t *testing.T) {
	disabled := storage.DefaultUserPrefs()
	disabled.SemanticMemoryEnabled = false
	rt := &countingRuntime{answer: cacheableAnswer()}
	fc := newFakeCache()
	h := http.HandlerFunc(signedIn(api.Chat(rt, "ornith:latest", &fakePersistence{prefs: &disabled}, fc)))

	sendChat(t, h, api.ChatRequest{Message: "how do I set the clock"})
	sendChat(t, h, api.ChatRequest{Message: "how do I set the clock"})
	if rt.calls != 2 {
		t.Errorf("cache disabled must generate every time: calls=%d", rt.calls)
	}
	if fc.getCalls != 0 || fc.putCalls != 0 {
		t.Errorf("cache disabled must not touch the cache: gets=%d puts=%d", fc.getCalls, fc.putCalls)
	}
}

// An email draft is never cached (one-off / customer-specific), and a follow-up with history is not cached
// (context-dependent).
func TestChat_NotCached_DraftAndHistory(t *testing.T) {
	rt := &countingRuntime{answer: cacheableAnswer()}
	fc := newFakeCache()
	h := http.HandlerFunc(signedIn(api.Chat(rt, "ornith:latest", &fakePersistence{}, fc)))

	sendChat(t, h, api.ChatRequest{Message: "draft an email to the customer", PromptType: "email_draft"})
	sendChat(t, h, api.ChatRequest{Message: "and on a Vine?", History: []api.ChatMessage{{Role: "user", Content: "how do I set the clock on a Ginkgo?"}}})
	if fc.getCalls != 0 || fc.putCalls != 0 {
		t.Errorf("email drafts and multi-turn follow-ups must not be cached: gets=%d puts=%d", fc.getCalls, fc.putCalls)
	}
}

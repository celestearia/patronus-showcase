package cache

import (
	"testing"
	"time"

	"patronus/pkg/llm"
)

func ans(text string) llm.Answer {
	return llm.Answer{
		Type:       "patronus_answer",
		Confidence: "high",
		Blocks:     []llm.AnswerBlock{{Type: "summary", Text: text}},
		Citations:  []llm.Citation{{ID: "case-00003398", Label: "Case 00003398", SourceType: "case"}},
	}
}

func TestSemanticCache_HitsAndMisses(t *testing.T) {
	c := NewSemanticCache(10, 0, 0.50, 10*time.Minute)
	c.Put("b1", "What is error code E-402?", ans("Verify the high-voltage cable."))

	got, hit := c.Get("b1", "How to fix error code E-402?")
	if !hit {
		t.Fatal("expected a hit for a similar query in the same bucket")
	}
	if got.Blocks[0].Text != "Verify the high-voltage cable." {
		t.Fatalf("wrong cached answer: %v", got.Blocks)
	}
	if _, miss := c.Get("b1", "Unrelated display brightness query"); miss {
		t.Fatal("expected a miss for an unrelated query")
	}
}

// Bucket isolation: the SAME query under a different param bucket (a different model/scope/think) must NOT hit
// — otherwise a cached answer for one configuration is wrongly served for another.
func TestSemanticCache_BucketIsolation(t *testing.T) {
	c := NewSemanticCache(10, 0, 0.50, 10*time.Minute)
	c.Put("model=ornith|deep=0", "how do I set the clock", ans("Set it in Settings."))
	if _, hit := c.Get("model=ornith|deep=0", "how do I set the clock"); !hit {
		t.Fatal("same bucket must hit")
	}
	if _, hit := c.Get("model=other|deep=0", "how do I set the clock"); hit {
		t.Fatal("a DIFFERENT bucket must NOT hit — no cross-config serving")
	}
}

// TTL: ttl<=0 means never expire (deterministic); a short ttl expires an entry.
func TestSemanticCache_TTL(t *testing.T) {
	never := NewSemanticCache(10, 0, 0.50, 0)
	never.Put("b", "query one two three", ans("A"))
	if _, hit := never.Get("b", "query one two three"); !hit {
		t.Error("ttl<=0 must never expire")
	}

	short := NewSemanticCache(10, 0, 0.50, time.Millisecond)
	short.Put("b", "query one two three", ans("A"))
	time.Sleep(8 * time.Millisecond)
	if _, hit := short.Get("b", "query one two three"); hit {
		t.Error("an entry past its ttl must expire")
	}
}

// Byte budget: a small maxBytes evicts the oldest to fit a new entry; an answer larger than the whole budget
// is not cached at all (it would evict everything and still not fit).
func TestSemanticCache_ByteBudget(t *testing.T) {
	one := len("b") + len("first query alpha") + answerBytes(ans("first answer"))
	c := NewSemanticCache(0, one+5, 0.50, time.Minute) // room for ~one entry
	c.Put("b", "first query alpha", ans("first answer"))
	c.Put("b", "second query bravo", ans("second answer")) // evicts the first
	if _, hit := c.Get("b", "first query alpha"); hit {
		t.Error("the oldest entry must be evicted to fit the new one under the byte budget")
	}
	if _, hit := c.Get("b", "second query bravo"); !hit {
		t.Error("the newest entry must be retained")
	}

	tiny := NewSemanticCache(0, 4, 0.50, time.Minute)
	tiny.Put("b", "a query that will not fit", ans("way too large for four bytes"))
	if tiny.Len() != 0 {
		t.Error("an answer larger than the whole byte budget must not be cached")
	}
}

func TestSemanticCache_EntryCap(t *testing.T) {
	c := NewSemanticCache(2, 0, 0.50, time.Minute)
	c.Put("b", "alpha alpha alpha", ans("1"))
	c.Put("b", "bravo bravo bravo", ans("2"))
	c.Put("b", "charlie charlie charlie", ans("3")) // evicts alpha
	if c.Len() != 2 {
		t.Fatalf("entry cap should hold 2, got %d", c.Len())
	}
	if _, hit := c.Get("b", "alpha alpha alpha"); hit {
		t.Error("the oldest entry must be evicted past the count cap")
	}
}

func TestSemanticCache_Purge(t *testing.T) {
	c := NewSemanticCache(10, 0, 0.50, time.Minute)
	c.Put("b", "keep me here now", ans("A"))
	before := c.LastPurged()
	time.Sleep(2 * time.Millisecond)
	c.Purge()
	if c.Len() != 0 {
		t.Error("purge must empty the cache")
	}
	if _, hit := c.Get("b", "keep me here now"); hit {
		t.Error("purge must remove entries")
	}
	if !c.LastPurged().After(before) {
		t.Error("purge must advance LastPurged")
	}
}

// Configure shrinks the caps at runtime (a settings save) and evicts anything now over budget.
func TestSemanticCache_Configure(t *testing.T) {
	c := NewSemanticCache(10, 0, 0.50, time.Minute)
	c.Put("b", "alpha alpha alpha", ans("1"))
	c.Put("b", "bravo bravo bravo", ans("2"))
	c.Put("b", "charlie charlie charlie", ans("3"))
	c.Configure(1, 0, time.Minute) // shrink to 1 entry
	if c.Len() != 1 {
		t.Fatalf("Configure(maxSize=1) must evict to 1, got %d", c.Len())
	}
	if _, hit := c.Get("b", "charlie charlie charlie"); !hit {
		t.Error("the newest entry must survive the shrink")
	}
}

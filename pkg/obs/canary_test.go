package obs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// CANARY is a sentinel standing in for content that must never be written to disk: a figure caption, an
// engineer's question, a customer name.
//
// It contains SPACES on purpose. The first version was "CANARY-DO-NOT-LOG-7f3a", which is token-shaped,
// and it sailed through an allowlisted enum key — correctly, because the shape check defends against
// PROSE and a hyphenated token is not prose. A canary that does not resemble the thing being defended
// against tests nothing. See TestShapeCheckingCannotCatchATokenShapedSecret for the residual limit.
//
// WHY A CANARY AND NOT THE REAL CORPUS: the first draft of this work proposed asserting zero n-gram
// overlap against actual corpus strings. That test cannot exist — it would require corpus data in the
// repository, which is precisely what must never be committed. A canary is also the stronger test: it
// exercises the MECHANISM against every route a value can take into a log line, rather than sampling one
// corpus and hoping it was representative.
const CANARY = "CANARY DO NOT LOG 7f3a"

// prose is what a real leak looks like — a caption, with the spaces and length that shape-checking keys on.
const prose = "A close-up photo showing the coin cell holder on the logic board, with the retaining clip lifted"

// capture installs a buffer as the log sink and returns everything written during fn.
func capture(t *testing.T, fn func(ctx context.Context)) string {
	t.Helper()
	var buf bytes.Buffer
	saved := logger
	SetOutput(&buf)
	t.Cleanup(func() { logger = saved })
	fn(context.Background())
	return buf.String()
}

// assertClean fails if the canary or the prose reached the output. One helper, used by every case below,
// so a new attack route only has to describe itself.
func assertClean(t *testing.T, out, route string) {
	t.Helper()
	if strings.Contains(out, CANARY) {
		t.Errorf("LEAK via %s: canary reached the log\n  output: %s", route, out)
	}
	if strings.Contains(out, "00071234") {
		t.Errorf("LEAK via %s: a case number reached the log\n  output: %s", route, out)
	}
	if strings.Contains(out, "coin cell holder") {
		t.Errorf("LEAK via %s: caption prose reached the log\n  output: %s", route, out)
	}
}

// Every route a value can take into a log line, attacked with something that must not survive.
func TestCanaryCannotReachTheLogByAnyRoute(t *testing.T) {
	type leakyStruct struct {
		Caption string
		DocID   string
	}

	routes := []struct {
		name string
		emit func(ctx context.Context)
	}{
		{"unknown key, plain string", func(ctx context.Context) {
			Info(ctx, "t", slog.String("question", CANARY))
		}},
		{"allowlisted string key carrying prose", func(ctx context.Context) {
			// `intent` IS allowlisted. The shape check is the only thing standing between a caption and
			// the disk here, which is exactly why it exists.
			Info(ctx, "t", slog.String("intent", prose))
		}},
		{"allowlisted key carrying the canary", func(ctx context.Context) {
			Info(ctx, "t", slog.String("intent", CANARY))
		}},
		{"case number under an allowlisted enum key", func(ctx context.Context) {
			// Token-shaped and therefore past the whitespace/length check — caught only by the
			// consecutive-digit rule, which exists for exactly this value.
			Info(ctx, "t", slog.String("intent", "00071234"))
		}},
		{"error message (the pkg/rag/embed.go shape)", func(ctx context.Context) {
			err := fmt.Errorf("ollama embeddings: empty vector for %q", CANARY)
			Info(ctx, "t", Err(err))
		}},
		{"wrapped error", func(ctx context.Context) {
			inner := fmt.Errorf("embedding %q failed", prose)
			Info(ctx, "t", Err(fmt.Errorf("anchor: %w", inner)))
		}},
		{"fs.PathError (path lives in Error(), not the type)", func(ctx context.Context) {
			Info(ctx, "t", Err(&fs.PathError{Op: "open", Path: "/Mika/Cases/" + CANARY + ".mhtml", Err: fs.ErrNotExist}))
		}},
		{"filesystem path", func(ctx context.Context) {
			Info(ctx, "t", Path("/Users/x/Mika/Cases/case_00071234_"+CANARY+".mhtml"))
		}},
		{"doc id carrying a case number", func(ctx context.Context) {
			Info(ctx, "t", DocID("sfcase:00071234"))
		}},
		{"struct rendered with %v", func(ctx context.Context) {
			Info(ctx, "t", slog.Any("hits", leakyStruct{Caption: prose, DocID: "sfcase:00071234"}))
		}},
		{"slog.Any holding a raw string", func(ctx context.Context) {
			Info(ctx, "t", slog.Any("count", CANARY))
		}},
		{"pre-bound via With()", func(ctx context.Context) {
			// The hole a Handle-only guard would leave.
			logger.With(slog.String("question", CANARY)).Info("t")
		}},
		{"nested inside a group", func(ctx context.Context) {
			Info(ctx, "t", slog.Group("ctx", slog.String("caption", prose), Count("hits", 3)))
		}},
		{"group nested in a group", func(ctx context.Context) {
			Info(ctx, "t", slog.Group("a", slog.Group("b", slog.String("caption", CANARY))))
		}},
		{"LogValuer expanding to prose", func(ctx context.Context) {
			Info(ctx, "t", slog.Any("intent", lazyLeak{}))
		}},
		{"LogValuer under an unknown key", func(ctx context.Context) {
			Info(ctx, "t", slog.Any("whatever", lazyLeak{}))
		}},
		{"the event message itself", func(ctx context.Context) {
			// Messages are dotted event names by contract. If someone interpolates, that is a real leak
			// this guard does NOT cover — asserted here so the limitation is visible, not assumed.
			Info(ctx, "answer.complete", Count("hits", 1))
		}},
	}

	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			out := capture(t, route.emit)
			assertClean(t, out, route.name)
		})
	}
}

type lazyLeak struct{}

// LogValue defers production until the handler asks — which is why the guard must Resolve() before it
// judges. A guard that kind-checked the unresolved value would see KindAny and never see this string.
func (lazyLeak) LogValue() slog.Value { return slog.StringValue(prose) }

// The guard must not be so aggressive that it eats the signal. A dropped field is a different failure
// from a leaked one, but it is still a failure — this pins what MUST survive.
func TestLegitimateAttributesSurvive(t *testing.T) {
	out := capture(t, func(ctx context.Context) {
		Info(ctx, "answer.complete",
			Enum("intent", "procedural"), Enum("confidence", "high"),
			Count("hits", 7), Count("figures_placed", 3),
			Flag("refused", false), Flag("figures_anchored", true),
			Score("grounding", 0.82), Dur("generation_ms", 1500000000),
			ID("request_id", "abc123def456"),
			Err(nil), DocID("document:manual-7"), Path("/tmp/x/report.pdf"),
		)
	})
	for _, want := range []string{
		"intent=procedural", "confidence=high", "hits=7", "figures_placed=3",
		"refused=false", "figures_anchored=true", "grounding=0.82",
		"generation_ms=1500", // duration normalised to whole milliseconds
		"request_id=abc123def456", "err=none", "doc_id=document:#", "path=#",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("legitimate attribute did not survive: want %q in\n  %s", want, out)
		}
	}
}

// A duration must render as whole milliseconds under every timing key, so one grep reads them all.
func TestDurationsNormaliseToMilliseconds(t *testing.T) {
	out := capture(t, func(ctx context.Context) {
		Info(ctx, "t", Dur("embed_ms", 280000000), Dur("rerank_ms", 1200000))
	})
	for _, want := range []string{"embed_ms=280", "rerank_ms=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in %s", want, out)
		}
	}
	for _, reject := range []string{"280ms", "1.2ms", "280000000"} {
		if strings.Contains(out, reject) {
			t.Errorf("duration rendered as %q rather than whole ms: %s", reject, out)
		}
	}
}

// Both sides of the shape check, since that boundary is what separates a token from prose.
func TestEnumShapeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		survives    bool
	}{
		{"simple token", "procedural", true},
		{"model tag with colon", "mxbai-embed-large:latest", true},
		{"route pattern", "/api/v1/admin/cleaner/status", true},
		{"96 chars (at the cap)", strings.Repeat("a", 96), true},
		{"97 chars (over the cap)", strings.Repeat("a", 97), false},
		{"contains a space", "two words", false},
		{"contains a newline", "a\nb", false},
		{"contains a tab", "a\tb", false},
		{"empty", "", false},
		{"leading separator", "-leading", false},
		{"unicode prose", "réparation de la pile", false},
		{"a sentence", prose, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := capture(t, func(ctx context.Context) { Info(ctx, "t", Enum("intent", tc.value)) })
			got := strings.Contains(out, "intent=")
			if got != tc.survives {
				t.Errorf("intent=%q survived=%v, want %v\n  %s", tc.value, got, tc.survives, out)
			}
		})
	}
}

// A digest key must reject a hand-written raw value, or the sanitisers become optional.
func TestDigestKeysRejectHandWrittenValues(t *testing.T) {
	for _, raw := range []string{
		"/Users/x/Mika/Cases/case.mhtml", "sfcase:00071234", "00071234", prose, CANARY,
	} {
		out := capture(t, func(ctx context.Context) {
			Info(ctx, "t", slog.String("doc_id", raw), slog.String("path", raw))
		})
		if strings.Contains(out, "doc_id=") || strings.Contains(out, "path=") {
			t.Errorf("hand-written %q passed a digest key: %s", raw, out)
		}
		assertClean(t, out, "hand-written digest")
	}
}

// DocID keeps the source type (the useful half) and destroys the number (the identifying half).
func TestDocIDKeepsSourceTypeAndHashesTheNumber(t *testing.T) {
	out := capture(t, func(ctx context.Context) {
		Info(ctx, "t", DocID("sfcase:00071234"))
	})
	if !strings.Contains(out, "doc_id=sfcase:") {
		t.Errorf("source type was lost — it is what answers 'case or manual?': %s", out)
	}
	if strings.Contains(out, "00071234") {
		t.Errorf("LEAK: the case number survived: %s", out)
	}
	// Stable, so the same document correlates across lines in one file.
	a := capture(t, func(ctx context.Context) { Info(ctx, "t", DocID("sfcase:00071234")) })
	b := capture(t, func(ctx context.Context) { Info(ctx, "t", DocID("sfcase:00071234")) })
	if extract(a, "doc_id=") != extract(b, "doc_id=") {
		t.Error("digest is not stable; the same document would not correlate")
	}
	c := capture(t, func(ctx context.Context) { Info(ctx, "t", DocID("sfcase:00009999")) })
	if extract(a, "doc_id=") == extract(c, "doc_id=") {
		t.Error("different documents collided")
	}
}

func extract(out, prefix string) string {
	i := strings.Index(out, prefix)
	if i < 0 {
		return ""
	}
	rest := out[i+len(prefix):]
	if j := strings.IndexAny(rest, " \n"); j >= 0 {
		return rest[:j]
	}
	return rest
}

// Strict mode is what makes a drop loud in tests instead of silent in production.
func TestStrictModeReportsDropsWithoutEchoingTheValue(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	SetStrict(func(key string, _ slog.Kind) {
		mu.Lock()
		keys = append(keys, key)
		mu.Unlock()
	})
	t.Cleanup(func() { SetStrict(nil) })

	capture(t, func(ctx context.Context) { Info(ctx, "t", slog.String("question", CANARY)) })

	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 1 || keys[0] != "question" {
		t.Fatalf("strict mode reported %v, want [question]", keys)
	}
	// The KEY is a developer constant and safe to surface; the VALUE never is.
	for _, k := range keys {
		if strings.Contains(k, CANARY) {
			t.Error("the drop report echoed the rejected value — the guard leaked what it just refused")
		}
	}
}

func TestDroppedCounterAdvances(t *testing.T) {
	before := Dropped()
	capture(t, func(ctx context.Context) {
		Info(ctx, "t", slog.String("question", "x"), slog.String("caption", "y"))
	})
	if got := Dropped() - before; got != 2 {
		t.Errorf("dropped counter advanced by %d, want 2", got)
	}
}

// Err must survive a nil, a bare error, and a deeply wrapped chain without ever reaching for Error().
func TestErrEmitsCodesNeverMessages(t *testing.T) {
	sentinel := errors.New("boom")
	RegisterError(sentinel, "boom_code")
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, "err=none"},
		{"registered sentinel", fmt.Errorf("wrapped: %w", sentinel), "err=boom_code"},
		{"context cancelled", context.Canceled, "err=canceled"},
		{"stdlib not-exist", fmt.Errorf("x: %w", fs.ErrNotExist), "err=not_found"},
		{"unregistered", errors.New("secret " + CANARY), "err=errorString"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := capture(t, func(ctx context.Context) { Info(ctx, "t", Err(tc.err)) })
			if !strings.Contains(out, tc.want) {
				t.Errorf("want %q in %s", tc.want, out)
			}
			assertClean(t, out, "Err")
		})
	}
}

// The guard is shared by every goroutine serving a request. Run under -race.
func TestGuardIsConcurrencySafe(t *testing.T) {
	var buf lockedBuffer
	saved := logger
	SetOutput(&buf)
	t.Cleanup(func() { logger = saved })

	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := WithRequestID(context.Background(), fmt.Sprintf("req%04d", i))
			Info(ctx, "answer.complete", Count("hits", i), Enum("intent", "procedural"),
				slog.String("question", CANARY), Err(fmt.Errorf("x %s", CANARY)))
		}(i)
	}
	wg.Wait()
	assertClean(t, buf.String(), "concurrent emission")
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// Correlation is the whole reason stage timings are worth emitting.
func TestRequestIDPropagatesFromContext(t *testing.T) {
	out := capture(t, func(_ context.Context) {
		ctx := WithRequestID(context.Background(), "abc123")
		Info(ctx, "t", Count("hits", 1))
	})
	if !strings.Contains(out, "request_id=abc123") {
		t.Errorf("request id did not reach the line: %s", out)
	}
	// An empty id must not emit an empty attribute — it would shape-fail and inflate the drop counter.
	before := Dropped()
	out = capture(t, func(_ context.Context) { Info(WithRequestID(context.Background(), ""), "t") })
	if strings.Contains(out, "request_id=") {
		t.Errorf("empty request id was emitted: %s", out)
	}
	if Dropped() != before {
		t.Error("empty request id was counted as a drop rather than skipped")
	}
}

// THE RESIDUAL LIMIT, pinned so it is a known property rather than a surprise.
//
// Shape-checking rejects prose and rejects long digit runs. It CANNOT reject a short, token-shaped secret
// under an allowlisted key — "acme-bio" under `intent` looks exactly like "procedural". Nothing in a
// value's bytes distinguishes them.
//
// What carries the safety there is the KEY allowlist: roughly forty keys exist, each documented, and each
// set from a closed vocabulary in code rather than from retrieved data. This test exists so that anyone
// adding a key sees the boundary of what the mechanism can and cannot do for them.
func TestShapeCheckingCannotCatchATokenShapedSecret(t *testing.T) {
	out := capture(t, func(ctx context.Context) {
		Info(ctx, "t", Enum("intent", "acme-bio"))
	})
	if !strings.Contains(out, "intent=acme-bio") {
		t.Skip("shape rules tightened since this was written — re-read the limit this documents")
	}
	// Asserted, not lamented: a token under an allowlisted key survives. Keys must therefore only ever be
	// fed from closed vocabularies, never from corpus-derived strings.
}

// The digest marker is what separates a hashed value from a raw one, so it must actually be present.
func TestDigestsCarryTheMarker(t *testing.T) {
	out := capture(t, func(ctx context.Context) {
		Info(ctx, "t", DocID("sfcase:00071234"), Path("/x/case_00071234.mhtml"))
	})
	if !strings.Contains(out, "doc_id=sfcase:#") {
		t.Errorf("doc_id digest lost its marker: %s", out)
	}
	if !strings.Contains(out, "path=#") {
		t.Errorf("path digest lost its marker: %s", out)
	}
	if strings.Contains(out, "00071234") {
		t.Errorf("LEAK: case number survived hashing: %s", out)
	}
}

// REGRESSION — an intermittent defect that made correlation work only half the time.
//
// The digit-run rule (added to catch a Salesforce case number under an enum key) was originally applied
// to KindID too. Gateway request ids are hex, and a run of six digits occurs by chance in 53% of them —
// measured, not estimated — so request_id vanished from roughly half of all access lines. Correlation
// succeeded or failed depending on the random id, which is far worse than failing outright: it looks like
// a flaky console rather than a rule.
func TestIDsAreNotDigitRunCheckedBecauseHexIdsContainDigitRuns(t *testing.T) {
	// The exact id that exposed it, plus the degenerate all-digits case.
	for _, id := range []string{
		"req_ea4ce46352fc382e82db7c2806314e1d", // contains "2806314"
		"req_00000000000000000000000000000000",
		"sess_123456789",
	} {
		out := capture(t, func(ctx context.Context) {
			Info(WithRequestID(ctx, id), "http.request", Count("status", 200))
		})
		if !strings.Contains(out, "request_id="+id) {
			t.Errorf("request id %q was dropped — correlation would fail for this request: %s", id, out)
		}
	}
	// ...while an ENUM carrying a case-number-shaped value is still refused, which is the rule's purpose.
	out := capture(t, func(ctx context.Context) { Info(ctx, "t", Enum("intent", "00071234")) })
	if strings.Contains(out, "intent=") {
		t.Errorf("the digit-run rule stopped protecting enums: %s", out)
	}
}

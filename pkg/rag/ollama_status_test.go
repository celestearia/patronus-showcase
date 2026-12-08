package rag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"patronus/pkg/obs"
)

func responseWith(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

// REGRESSION: "status 400" was the entire diagnosis. Ollama states the overflow and both token counts in
// the body, and discarding it turned a capacity problem into an apparent safety refusal — the Vine pump
// calibration question needed 8419 tokens against an 8192 window and reported "did not return a safe
// answer" instead.
func TestAContextOverflowIsClassifiedNotJustCounted(t *testing.T) {
	body := `{"error":"request (8419 tokens) exceeds the available context size (8192 tokens), try increasing it"}`
	err := chatStatusError("ollama chat stream", responseWith(http.StatusBadRequest, body))

	if !errors.Is(err, ErrContextOverflow) {
		t.Fatalf("overflow not classified: %v", err)
	}
	for _, want := range []string{"8419", "8192"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error dropped the %s token count: %v", want, err)
		}
	}
	// The code an operator greps for, rather than the type name a plain fmt.Errorf would yield.
	if got := obs.Err(err).Value.String(); got != "context_overflow" {
		t.Errorf("obs.Err reported %q, want context_overflow", got)
	}
}

// The body is read to CLASSIFY, never to republish: in the general case ollama can echo the request, and
// the request carries the retrieved context and the engineer's question.
func TestANonOverflowBodyIsNeverPutInTheError(t *testing.T) {
	secret := "CANARY-DO-NOT-LOG-7f3a"
	err := chatStatusError("ollama chat", responseWith(http.StatusBadRequest,
		`{"error":"unexpected token near `+secret+`"}`))

	if errors.Is(err, ErrContextOverflow) {
		t.Error("an unrelated 400 was misclassified as a context overflow")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("the response body leaked into the error: %v", err)
	}
	if !strings.Contains(err.Error(), "400") {
		t.Errorf("the status was lost: %v", err)
	}
	if got := obs.Err(err).Value.String(); got == "context_overflow" {
		t.Error("obs.Err coded an unrelated 400 as context_overflow")
	}
}

// A 5xx is not an overflow however similar the prose, and an empty body must not panic or misclassify.
func TestOtherStatusesStayGeneric(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"500 empty", "", http.StatusInternalServerError},
		{"503 prose", "context size trouble", http.StatusServiceUnavailable},
		{"400 empty", "", http.StatusBadRequest},
	} {
		err := chatStatusError("ollama chat", responseWith(tc.status, tc.body))
		if err == nil {
			t.Fatalf("%s: no error", tc.name)
		}
		if errors.Is(err, ErrContextOverflow) {
			t.Errorf("%s misclassified as overflow: %v", tc.name, err)
		}
	}
}

// A body far larger than the read limit must still classify, and must not be slurped whole.
func TestAHugeBodyIsBoundedButStillClassified(t *testing.T) {
	msg := "request (9000 tokens) exceeds the available context size (8192 tokens)"
	err := chatStatusError("ollama chat", responseWith(http.StatusBadRequest,
		msg+strings.Repeat("x", 1<<20)))
	if !errors.Is(err, ErrContextOverflow) {
		t.Errorf("overflow at the start of a huge body was missed: %v", err)
	}
	if len(err.Error()) > 200 {
		t.Errorf("the error grew with the body (%d chars)", len(err.Error()))
	}
}

// fitWindow decides how much KV cache a refit asks ollama for, so its arithmetic is the footprint budget.
func TestFitWindowBucketsAndCaps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		required int
		want     int
		ok       bool
	}{
		{"the measured case: 8419 + headroom rounds to 10240", 8419, 10240, true},
		{"already on a bucket boundary still gains headroom", 8192, 10240, true},
		{"a small prompt still gets a whole bucket", 100, 2048, true},
		{"exactly at the cap is allowed", autoFitCap - autoFitHeadroom, autoFitCap, true},
		{"past the cap is refused rather than evicting everything", autoFitCap, 0, false},
		{"absurd request refused", 1 << 20, 0, false},
		{"zero is not a prompt", 0, 0, false},
		{"negative is not a prompt", -1, 0, false},
	} {
		got, ok := fitWindow(tc.required)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: fitWindow(%d) = (%d, %v), want (%d, %v)",
				tc.name, tc.required, got, ok, tc.want, tc.ok)
		}
		if ok && got%autoFitBucket != 0 {
			t.Errorf("%s: window %d is not a whole bucket — ollama reloads the model on every change",
				tc.name, got)
		}
		if ok && got < tc.required {
			t.Errorf("%s: window %d is smaller than the %d-token prompt it must hold",
				tc.name, got, tc.required)
		}
	}
}

// overflowServer answers the first request with ollama's overflow 400 and later ones with a real stream,
// recording the num_ctx each request asked for.
func overflowServer(t *testing.T, required, window int) (*httptest.Server, *[]int) {
	t.Helper()
	var asked []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Options struct {
				NumCtx int `json:"num_ctx"`
			} `json:"options"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		asked = append(asked, payload.Options.NumCtx)
		if len(asked) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error":"request (%d tokens) exceeds the available context size (%d tokens)"}`,
				required, window)
			return
		}
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"message":{"content":"bench note"},"done":false}`+"\n")
		fmt.Fprint(w, `{"message":{"content":""},"done":true}`+"\n")
	}))
	t.Cleanup(server.Close)
	return server, &asked
}

// THE POINT OF THE REFIT: a prompt that does not fit must be retried at a window that does, ONCE, rather
// than failing the engineer's question. Verified live at 8419 tokens against an 8192 window.
func TestAnOverflowIsRetriedOnceAtAFittedWindow(t *testing.T) {
	server, asked := overflowServer(t, 8419, 8192)
	chat := OllamaChat{BaseURL: server.URL, Model: "m", Client: server.Client(), NumCtx: 8192}

	answer, err := chat.Generate(context.Background(), "q", "ctx", "troubleshoot")
	if err != nil {
		t.Fatalf("the refit did not recover the answer: %v", err)
	}
	if answer == "" {
		t.Error("recovered with an empty answer")
	}
	if len(*asked) != 2 {
		t.Fatalf("ollama saw %d requests (%v), want exactly 2 — one refused, one refitted", len(*asked), *asked)
	}
	if (*asked)[0] != 8192 {
		t.Errorf("first attempt asked for num_ctx %d, want the configured 8192", (*asked)[0])
	}
	if (*asked)[1] != 10240 {
		t.Errorf("refit asked for num_ctx %d, want 10240 (8419 + headroom, bucketed)", (*asked)[1])
	}
}

// Streaming refits too, and must not retry more than once.
func TestTheStreamingPathRefitsExactlyOnce(t *testing.T) {
	server, asked := overflowServer(t, 8419, 8192)
	chat := OllamaChat{BaseURL: server.URL, Model: "m", Client: server.Client(), NumCtx: 8192}

	var streamed strings.Builder
	_, answer, err := chat.GenerateStream(context.Background(), "q", "ctx", "troubleshoot",
		nil, func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatalf("the streaming refit failed: %v", err)
	}
	if answer == "" {
		t.Error("streaming refit returned no answer")
	}
	if len(*asked) != 2 {
		t.Errorf("ollama saw %d requests (%v), want exactly 2", len(*asked), *asked)
	}
	// The refused attempt emitted nothing, so the engineer sees the answer once and not twice.
	if got := streamed.String(); strings.Count(got, "bench note") != 1 {
		t.Errorf("streamed %q — the refit must not replay content", got)
	}
}

// Past the cap the refit must REFUSE, leaving the actionable overflow rather than asking for a window whose
// KV cache would evict every resident model.
func TestAnOverflowPastTheCapIsNotRefitted(t *testing.T) {
	server, asked := overflowServer(t, autoFitCap+1, 8192)
	chat := OllamaChat{BaseURL: server.URL, Model: "m", Client: server.Client(), NumCtx: 8192}

	_, err := chat.Generate(context.Background(), "q", "ctx", "troubleshoot")
	if !errors.Is(err, ErrContextOverflow) {
		t.Fatalf("want the overflow surfaced, got %v", err)
	}
	if len(*asked) != 1 {
		t.Errorf("ollama saw %d requests, want 1 — no retry past the cap", len(*asked))
	}
}

// A non-overflow failure must not be retried at all: retrying a malformed request just doubles the cost.
func TestAnUnrelatedFailureIsNotRetried(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer server.Close()
	chat := OllamaChat{BaseURL: server.URL, Model: "m", Client: server.Client()}

	if _, err := chat.Generate(context.Background(), "q", "ctx", "troubleshoot"); err == nil {
		t.Fatal("a 500 returned no error")
	}
	if calls != 1 {
		t.Errorf("a 500 was retried %d times, want 1 attempt", calls)
	}
}

// A PERSISTENT overflow must cost exactly one retry and then stop.
//
// This test exists because the previous ones did not catch it: their fake ollama refuses only the FIRST
// request, so a retry written as a LOOP instead of a single attempt passed them unchanged. A server that
// always refuses is what separates the two — and an unbounded retry against a model that will never fit is
// a hang on the answer path, the most expensive failure available here.
func TestAPersistentOverflowStopsAfterOneRefit(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"request (8419 tokens) exceeds the available context size (8192 tokens)"}`)
	}))
	defer server.Close()
	chat := OllamaChat{BaseURL: server.URL, Model: "m", Client: server.Client(), NumCtx: 8192}

	// Bounded so a looping implementation fails on the count rather than hanging the suite.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if _, err := chat.Generate(ctx, "q", "ctx", "troubleshoot"); err == nil {
		t.Fatal("a permanently oversized prompt reported success")
	}
	if calls != 2 {
		t.Errorf("ollama saw %d requests, want exactly 2 — the original and ONE refit", calls)
	}
}

// The streaming path has the same obligation.
func TestAPersistentOverflowStopsAfterOneRefitWhenStreaming(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"request (8419 tokens) exceeds the available context size (8192 tokens)"}`)
	}))
	defer server.Close()
	chat := OllamaChat{BaseURL: server.URL, Model: "m", Client: server.Client(), NumCtx: 8192}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if _, _, err := chat.GenerateStream(ctx, "q", "ctx", "troubleshoot", nil, func(string) {}); err == nil {
		t.Fatal("a permanently oversized prompt reported success")
	}
	if calls != 2 {
		t.Errorf("ollama saw %d requests, want exactly 2", calls)
	}
}

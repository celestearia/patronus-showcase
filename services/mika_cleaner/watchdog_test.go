package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The watchdog's danger is the OPPOSITE of the trimmer's. Detrim sees a whole reply and cuts a tail it has
// judged; the watchdog decides from a prefix and cannot see what would have come next. A false abort
// silently truncates real data. These tests weight that way: the must-NOT-fire cases are the real ones.

func TestWatchdogDoesNotFireOnRealContent(t *testing.T) {
	cases := []struct{ name, text string }{
		{"short reply", strings.Repeat("Real transcription of a label. ", 5)},
		{"prose page", strings.Repeat("The instrument must be powered down before servicing begins. ", 60)},
	}
	// A register emitted COLUMN-MAJOR: a real column of identical timestamps, the exact shape that looks
	// like a loop while it is being written. It must survive to the trimmer, which can see the whole reply.
	col := "System Events\n"
	for i := 0; i < 11; i++ {
		col += "04/19/22 3:22 PM\n"
	}
	col += "Date User Event Severity Details\n"
	for i := 0; i < 8; i++ {
		col += "04/19/22 acme 306" + string(rune('0'+i)) + " Audit Anti virus scan completed.\n"
	}
	cases = append(cases, struct{ name, text string }{"column-major register", col})

	// A real table whose rows differ only by digits.
	tbl := "| Date | User | Code |\n| --- | --- | --- |\n"
	for i := 0; i < 20; i++ {
		tbl += "| 04/19/22 | acme | 30" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + " |\n"
	}
	cases = append(cases, struct{ name, text string }{"20-row real table", tbl})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if looksLooping(c.text) {
				t.Errorf("watchdog fired on real content — it would silently truncate this")
			}
		})
	}
}

func TestWatchdogFiresOnEveryMeasuredLoopShape(t *testing.T) {
	pad := strings.Repeat("Real transcribed content at the start of the page. ", 12) + "\n"
	cases := []struct{ name, text string }{
		{"identical line loop", pad + strings.Repeat("```\n", 40)},
		{"alternating tokens", pad + strings.Repeat("Yes No ", 200)},
		{"single token", pad + strings.Repeat("POLAROID ", 200)},
		{"block cycle", pad + strings.Repeat("MaxCycle\nMADE IN U.S.A.\nAC 100-240V 2A\n50-60Hz\n", 20)},
		{"incrementing counter", pad + func() string {
			s := ""
			for i := 13; i <= 60; i++ {
				s += "10.2." + itoa(i) + ". Adjust the gates to capture the tetramer-positive CD8 T cell population.\n"
			}
			return s
		}()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !looksLooping(c.text) {
				t.Errorf("watchdog missed a measured loop shape — the full budget would be burned")
			}
		})
	}
}

func TestWatchdogIgnoresTextBelowTheMinimum(t *testing.T) {
	// A short reply must never be cut off mid-thought, even if it looks repetitive.
	if looksLooping(strings.Repeat("a\n", 30)) {
		t.Error("fired below the minimum length")
	}
}

// streamServer replies with ollama's NDJSON stream and records how many chunks it managed to send.
func streamServer(t *testing.T, chunks []string) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	sent := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		fl, _ := w.(http.Flusher)
		for i, c := range chunks {
			payload := map[string]any{
				"model": "glm-ocr:latest", "created_at": "2026-09-17T00:00:00Z",
				"message": map[string]string{"content": c}, "done": i == len(chunks)-1,
			}
			if i == len(chunks)-1 {
				payload["done_reason"] = "stop"
			}
			if err := json.NewEncoder(w).Encode(payload); err != nil {
				return
			}
			mu.Lock()
			sent++
			mu.Unlock()
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() int { mu.Lock(); defer mu.Unlock(); return sent }
}

func TestWatchdogAbortsALoopingStreamEarly(t *testing.T) {
	chunks := []string{strings.Repeat("Real content from the page. ", 30) + "\n"}
	for i := 0; i < 400; i++ {
		chunks = append(chunks, "```\n")
	}
	srv, sent := streamServer(t, chunks)
	cfg := VisionConfig{OllamaURL: srv.URL, Model: "glm-ocr:latest", Tier: TierOCR, Watchdog: true, MinBytes: 1}
	res, err := describeImage(bigBytes(51, 4096), "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.DoneReason != doneReasonLoopAborted {
		t.Fatalf("done_reason = %q, want %q", res.DoneReason, doneReasonLoopAborted)
	}
	if !strings.Contains(res.Text, "Real content from the page") {
		t.Fatal("the useful prefix was discarded along with the loop")
	}
	if n := sent(); n >= len(chunks) {
		t.Fatalf("the whole stream was consumed (%d chunks) — nothing was saved", n)
	} else {
		t.Logf("aborted after %d of %d chunks", n, len(chunks))
	}
}

func TestWatchdogLetsACleanStreamFinish(t *testing.T) {
	chunks := []string{"Date User Event\n", "04/19 acme 3062\n", "04/19 acme 4001\n", "End of table\n"}
	srv, _ := streamServer(t, chunks)
	cfg := VisionConfig{OllamaURL: srv.URL, Model: "glm-ocr:latest", Tier: TierOCR, Watchdog: true, MinBytes: 1}
	res, err := describeImage(bigBytes(53, 4096), "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.DoneReason != "stop" {
		t.Errorf("done_reason = %q, want stop", res.DoneReason)
	}
	for _, want := range []string{"3062", "4001", "End of table"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("clean stream lost %q", want)
		}
	}
	if res.Model != "glm-ocr:latest" || res.CreatedAt == "" {
		t.Errorf("provenance lost in the streaming path: %+v", res)
	}
}

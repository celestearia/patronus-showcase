// Adversarial tests for table/figure PAGE transcription. Ollama is the local httptest mock from
// vision_test.go (mockOllama/cfgFor/bigBytes) — no real model, safe anywhere.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanVisionMarkdown(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain records untouched",
			"### Processing Assembly R-50x8\n- Working Volume: 45-55µL",
			"### Processing Assembly R-50x8\n- Working Volume: 45-55µL"},
		{"strips code fence wrapper",
			"```markdown\n# Records\n- a: 1\n```",
			"# Records\n- a: 1"},
		{"drops act-referring preamble, keeps heading",
			"I'll transcribe this page faithfully.\n\n### Processing Assembly R-50x8\n- wells: 8",
			"### Processing Assembly R-50x8\n- wells: 8"},
		{"drops 'Here's the markdown:' preamble",
			"Here's the markdown:\n\n| A | B |\n|---|---|\n| 1 | 2 |",
			"| A | B |\n|---|---|\n| 1 | 2 |"},
		{"empty in, empty out", "   ", ""},
		{"chatter only -> empty", "Sure, here you go:\nCertainly:", ""},
	}
	for _, c := range cases {
		if got := cleanVisionMarkdown(c.in); got != c.want {
			t.Errorf("%s: cleanVisionMarkdown(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// Regression (bug caught in review): a "This table compares…" SUMMARY sentence is retrieval context and must
// be PRESERVED — an over-broad chatter filter that matched "This table" would delete it.
func TestCleanVisionMarkdownKeepsSummarySentence(t *testing.T) {
	in := "This table compares 14 processing assemblies (OC-25x3 … R-50x8) across launch year, wells, and GMP.\n\n### Processing Assembly R-50x8\n- wells: 8"
	got := cleanVisionMarkdown(in)
	if !strings.HasPrefix(got, "This table compares 14 processing assemblies") {
		t.Fatalf("summary sentence was dropped; got: %q", got)
	}
	if !strings.Contains(got, "### Processing Assembly R-50x8") {
		t.Fatalf("records lost after summary: %q", got)
	}
}

func TestTranscribeTablePageSendsRecordsPromptAndImage(t *testing.T) {
	m := newMockOllama(t, func([]byte) string {
		return "```markdown\nThis table compares 2 PAs.\n\n### Processing Assembly R-50x8\n- wells: 8\n```"
	})
	res, err := transcribeTablePage(bigBytes(1, 4096), cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	out := res.Text
	// Fence stripped, summary + record preserved.
	if strings.Contains(out, "```") || !strings.Contains(out, "### Processing Assembly R-50x8") || !strings.HasPrefix(out, "This table compares") {
		t.Fatalf("unexpected cleaned output: %q", out)
	}
	// The pass now carries provenance: which model produced this page, and whether it was cut off. That
	// is the whole reason visionChat returns a struct — truncation used to be diagnosed by eye.
	if res.Model == "" {
		t.Error("no model recorded on the transcription")
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	if think, ok := req["think"].(bool); !ok || think {
		t.Fatalf("think must be false, got %v", req["think"])
	}
	msg := req["messages"].([]any)[0].(map[string]any)
	if imgs, ok := msg["images"].([]any); !ok || len(imgs) != 1 {
		t.Fatalf("expected one image, got %v", msg["images"])
	}
	if c := msg["content"].(string); !strings.Contains(c, "ITEM TYPE") || !strings.Contains(strings.ToLower(c), "per item") {
		t.Fatalf("records-representation prompt not sent")
	}
	opts := req["options"].(map[string]any)
	if ctx, ok := opts["num_ctx"].(float64); !ok || ctx <= 0 || ctx > 32768 {
		t.Fatalf("num_ctx must be bounded, got %v", opts["num_ctx"])
	}
	if np, ok := opts["num_predict"].(float64); !ok || np < 2048 {
		t.Fatalf("num_predict must be large enough for a records+table page, got %v", opts["num_predict"])
	}
}

func TestTranscribeTablePageEmptyContentIsEmptyNil(t *testing.T) {
	// Broken-vision signature: HTTP 200, empty content -> ("", nil) so the caller refuses to cache it.
	m := newMockOllama(t, func([]byte) string { return "   " })
	res, err := transcribeTablePage(bigBytes(2, 4096), cfgFor(m))
	if err != nil || res.Text != "" {
		t.Fatalf("empty content must yield (empty Text, nil), got (%q,%v)", res.Text, err)
	}
}

func TestTranscribeTablePageEmptyBytesIsError(t *testing.T) {
	m := newMockOllama(t, func([]byte) string { return "x" })
	if _, err := transcribeTablePage(nil, cfgFor(m)); err == nil {
		t.Fatal("empty image bytes must error")
	}
	if m.callCount() != 0 {
		t.Fatal("must not call the model on empty bytes")
	}
}

func TestTriggerPages(t *testing.T) {
	doc := &Document{Images: []ExtractedImage{{Page: 3}, {Page: 1}, {Page: 3}, {Page: 2}, {Page: 0}}}
	got := triggerPages(doc)
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("triggerPages = %v, want [1 2 3] (unique, sorted, page 0 dropped)", got)
	}
	if len(triggerPages(&Document{})) != 0 {
		t.Fatal("no images -> no trigger pages")
	}
}

func TestInjectTranscriptionsIdempotent(t *testing.T) {
	orig := []string{"original body"}
	once := injectTranscriptions(orig, map[int]string{1: "### PA X\n- a: 1"})
	if len(once) != 2 || once[0] != "original body" || !strings.Contains(once[1], "### PA X") {
		t.Fatalf("first inject = %v", once)
	}
	// Re-run with a NEW value for page 1: replaces the marker section, never duplicates it.
	twice := injectTranscriptions(once, map[int]string{1: "### PA X\n- a: 2"})
	markers := 0
	for _, s := range twice {
		if strings.HasPrefix(strings.TrimSpace(s), tablePageMarker) {
			markers++
		}
	}
	if len(twice) != 2 || markers != 1 || !strings.Contains(twice[1], "a: 2") {
		t.Fatalf("re-inject must replace not duplicate: %v", twice)
	}
}

// writePDFSidecar writes a PDF Document sidecar with a source path + images on the given pages.
func writePDFSidecar(t *testing.T, dir, name, sourcePath string, imagePages []int) {
	t.Helper()
	var imgs []ExtractedImage
	for i, p := range imagePages {
		imgs = append(imgs, ExtractedImage{Filename: fmt.Sprintf("i%d.png", i), Page: p})
	}
	doc := &Document{Title: name, DocType: "pdf", SourcePath: sourcePath, Images: imgs,
		Sections: []string{"original body"}, Metadata: map[string]string{}}
	b, _ := json.MarshalIndent(doc.ToDict(), "", "  ")
	if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunTableTranscribePass(t *testing.T) {
	dir := t.TempDir()
	writePDFSidecar(t, dir, "doc", "/fake/doc.pdf", []int{1}) // image on page 1 -> trigger
	orig := pageRenderer
	pageRenderer = func(string, int, time.Duration) ([]byte, error) { return bigBytes(1, 100), nil }
	t.Cleanup(func() { pageRenderer = orig })

	m := newMockOllama(t, func([]byte) string { return "### Processing Assembly R-50x8\n- wells: 8" })
	stats, err := RunTableTranscribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Docs != 1 || stats.Pages != 1 || stats.Transcribed != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	md, _ := os.ReadFile(filepath.Join(dir, "doc.md"))
	if !strings.Contains(string(md), "### Processing Assembly R-50x8") {
		t.Fatal("records not injected into the .md")
	}
	if !strings.Contains(string(md), "original body") {
		t.Fatal("original body must be preserved")
	}
	// Resume: a second pass serves from cache with zero new model calls.
	stats2, err := RunTableTranscribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if m.callCount() != 1 || stats2.Cached != 1 || stats2.Transcribed != 0 {
		t.Fatalf("resume must add no calls: calls=%d %+v", m.callCount(), stats2)
	}
}

func TestRunTableTranscribePassFailsLoudOnEmpty(t *testing.T) {
	dir := t.TempDir()
	writePDFSidecar(t, dir, "doc", "/fake/doc.pdf", []int{1})
	orig := pageRenderer
	pageRenderer = func(string, int, time.Duration) ([]byte, error) { return bigBytes(2, 100), nil }
	t.Cleanup(func() { pageRenderer = orig })
	m := newMockOllama(t, func([]byte) string { return "" }) // non-vision model signature
	if _, err := RunTableTranscribePass(dir, cfgFor(m)); err == nil {
		t.Fatal("empty-only model must be a loud error")
	}
}

func TestRunTableTranscribePassSkipsNonPDFAndNoImages(t *testing.T) {
	dir := t.TempDir()
	// A docx sidecar (not pdf) and a pdf with no images: both skipped, no model calls.
	docx := &Document{Title: "d", DocType: "docx", SourcePath: "/x.docx", Metadata: map[string]string{}}
	b, _ := json.MarshalIndent(docx.ToDict(), "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "d.json"), b, 0o644)
	writePDFSidecar(t, dir, "noimg", "/fake/noimg.pdf", nil)
	m := newMockOllama(t, func([]byte) string { return "should not be called" })
	stats, err := RunTableTranscribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Docs != 0 || m.callCount() != 0 {
		t.Fatalf("non-pdf + no-image pdf must be skipped: calls=%d %+v", m.callCount(), stats)
	}
}

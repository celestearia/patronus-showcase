// Adversarial tests for the vision describe pass. All fixtures are SYNTHETIC and the Ollama endpoint is
// a local httptest mock — no real model, no customer images, safe to run anywhere. These probe the
// degenerate paths the original broken-vision bug hid in: empty replies, dedup, tiny-skip, resume,
// budget, malformed sidecars, and concurrency on the call path.
package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// mockOllama is a fake /api/chat that returns reply(requestBody) as the message content and records how
// many times it was called and the last request body (for asserting think:false, images, caption).
type mockOllama struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  int
	bodies [][]byte
}

func newMockOllama(t *testing.T, reply func(body []byte) string) *mockOllama {
	t.Helper()
	m := &mockOllama{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.calls++
		m.bodies = append(m.bodies, body)
		m.mu.Unlock()
		content := reply(body)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}})
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOllama) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// writeArtifact writes a sidecar JSON (from a Document) plus its asset files into an artifacts-shaped
// tempdir (dir + dir/assets), returning dir. Each asset's bytes are given so callers control size/hash.
func writeArtifact(t *testing.T, name string, images []ExtractedImage, assets map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for fn, data := range assets {
		if err := os.WriteFile(filepath.Join(dir, "assets", fn), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	doc := &Document{Title: name, DocType: "pdf", Images: images, Metadata: map[string]string{}}
	b, _ := json.MarshalIndent(doc.ToDict(), "", "  ")
	if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func bigBytes(seed byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = seed + byte(i%7) // vary so distinct seeds hash differently
	}
	return b
}

func cfgFor(m *mockOllama) VisionConfig {
	return VisionConfig{Model: "test-vlm", OllamaURL: m.server.URL, MinBytes: 3 * 1024}
}

func TestDescribeImageSendsThinkFalseAndImage(t *testing.T) {
	m := newMockOllama(t, func(body []byte) string { return "a wiring diagram" })
	desc, err := describeImage(bigBytes(1, 4096), "caption text", cfgFor(m))
	if err != nil || desc.Text != "a wiring diagram" {
		t.Fatalf("got (%q,%v)", desc, err)
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	if think, ok := req["think"].(bool); !ok || think {
		t.Fatalf("think must be false, got %v", req["think"])
	}
	msgs := req["messages"].([]any)
	msg := msgs[0].(map[string]any)
	if imgs, ok := msg["images"].([]any); !ok || len(imgs) != 1 {
		t.Fatalf("expected exactly one image in payload, got %v", msg["images"])
	}
	if !strings.Contains(msg["content"].(string), "caption text") {
		t.Fatalf("caption not included as context")
	}
}

// Regression: the request MUST cap num_ctx. Without it Ollama loads gemma4 at its 262K default context,
// ballooning the resident runner to ~40GB (~20GB weights + ~20GB KV cache). An absent/oversized num_ctx
// here is the 40GB-memory bug — assert a bounded window (and a bounded output) travel with every call.
func TestDescribeImageBoundsContextWindow(t *testing.T) {
	m := newMockOllama(t, func(body []byte) string { return "ok" })
	if _, err := describeImage(bigBytes(1, 4096), "", cfgFor(m)); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	opts, ok := req["options"].(map[string]any)
	if !ok {
		t.Fatalf("request carries no options — num_ctx unbounded, gemma4 loads at its 262K default (the 40GB balloon)")
	}
	ctx, ok := opts["num_ctx"].(float64)
	if !ok || ctx <= 0 || ctx > 32768 {
		t.Fatalf("num_ctx must be bounded well under the 262K model default, got %v", opts["num_ctx"])
	}
	if np, ok := opts["num_predict"].(float64); !ok || np <= 0 {
		t.Fatalf("num_predict must bound the output, got %v", opts["num_predict"])
	}
}

func TestDescribeImageEmptyBytesIsError(t *testing.T) {
	m := newMockOllama(t, func([]byte) string { return "x" })
	if _, err := describeImage(nil, "", cfgFor(m)); err == nil {
		t.Fatal("empty bytes must error")
	}
	if m.callCount() != 0 {
		t.Fatal("must not call the model on empty bytes")
	}
}

func TestDescribeImageCaptionTruncatedTo400(t *testing.T) {
	m := newMockOllama(t, func([]byte) string { return "ok" })
	long := strings.Repeat("Z", 5000)
	if _, err := describeImage(bigBytes(2, 4096), long, cfgFor(m)); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	_ = json.Unmarshal(m.bodies[0], &req)
	content := req["messages"].([]any)[0].(map[string]any)["content"].(string)
	if n := strings.Count(content, "Z"); n != 400 {
		t.Fatalf("caption must be truncated to 400 chars, got %d", n)
	}
}

func TestDescribeImageEmptyContentReturnsEmptyNil(t *testing.T) {
	// The broken-vision signature: HTTP 200 but empty content. describeImage returns ("", nil), NOT an
	// error — the caller distinguishes and refuses to cache it.
	m := newMockOllama(t, func([]byte) string { return "   " })
	desc, err := describeImage(bigBytes(3, 4096), "", cfgFor(m))
	if err != nil || desc.Text != "" {
		t.Fatalf("empty content must yield (\"\",nil), got (%q,%v)", desc.Text, err)
	}
}

func TestDescribeImageHTTPErrorIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, err := describeImage(bigBytes(4, 4096), "", VisionConfig{Model: "m", OllamaURL: srv.URL, MinBytes: 1})
	if err == nil {
		t.Fatal("HTTP 500 must be an error (transient), not silently empty")
	}
}

func TestRunDescribePassDedupAcrossDocsAndResumes(t *testing.T) {
	// Two docs reference the SAME image bytes (identical hash). The model must be called exactly once;
	// both records get the description; a second pass makes ZERO new calls (cache resume).
	shared := bigBytes(10, 5000)
	dir := writeArtifact(t, "docA",
		[]ExtractedImage{{Filename: "a.png", AssetPath: "a.png"}},
		map[string][]byte{"a.png": shared})
	// Add a second sidecar in the same dir referencing a differently-named file with identical bytes.
	if err := os.WriteFile(filepath.Join(dir, "assets", "b.png"), shared, 0o644); err != nil {
		t.Fatal(err)
	}
	docB := &Document{Title: "docB", DocType: "pdf", Metadata: map[string]string{},
		Images: []ExtractedImage{{Filename: "b.png", AssetPath: "b.png"}}}
	bb, _ := json.MarshalIndent(docB.ToDict(), "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "docB.json"), bb, 0o644)

	m := newMockOllama(t, func([]byte) string { return "the shared figure" })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if m.callCount() != 1 {
		t.Fatalf("identical image must be described once (dedup), got %d calls", m.callCount())
	}
	if stats.Described != 2 || stats.Images != 2 {
		t.Fatalf("both records should carry the description: %+v", stats)
	}
	// Resume: a second pass adds no calls.
	stats2, err := RunDescribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if m.callCount() != 1 {
		t.Fatalf("resume must issue no new calls, total=%d", m.callCount())
	}
	if stats2.Cached != 2 {
		t.Fatalf("second pass should serve both from cache: %+v", stats2)
	}
	// The sidecar JSON and markdown both carry the description.
	raw, _ := os.ReadFile(filepath.Join(dir, "docA.json"))
	if !strings.Contains(string(raw), "the shared figure") {
		t.Fatal("sidecar JSON missing description")
	}
	md, _ := os.ReadFile(filepath.Join(dir, "docA.md"))
	if !strings.Contains(string(md), "the shared figure") {
		t.Fatal("regenerated markdown missing description")
	}
}

func TestRunDescribePassSkipsTinyBelowMinBytes(t *testing.T) {
	dir := writeArtifact(t, "tiny",
		[]ExtractedImage{{Filename: "icon.png", AssetPath: "icon.png"}},
		map[string][]byte{"icon.png": bigBytes(5, 512)}) // 512B < 3KB
	m := newMockOllama(t, func([]byte) string { return "should not happen" })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if m.callCount() != 0 || stats.SkippedTiny != 1 || stats.Described != 0 {
		t.Fatalf("tiny image must be skipped without a call: calls=%d %+v", m.callCount(), stats)
	}
}

func TestRunDescribePassNonTechnicalClearsDescriptionAndCaches(t *testing.T) {
	dir := writeArtifact(t, "logo",
		[]ExtractedImage{{Filename: "logo.png", AssetPath: "logo.png", OllamaAnalysis: "stale"}},
		map[string][]byte{"logo.png": bigBytes(6, 4096)})
	m := newMockOllama(t, func([]byte) string { return nonTechnicalSentinel })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if stats.NonTechnical != 1 || stats.Described != 0 {
		t.Fatalf("expected one non-technical: %+v", stats)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "logo.json"))
	if strings.Contains(string(raw), "stale") || strings.Contains(string(raw), nonTechnicalSentinel) {
		t.Fatal("non-technical image must have an EMPTY stored description (no sentinel, no stale text)")
	}
	// Re-run: cached sentinel means no second call.
	_, _ = RunDescribePass(dir, cfgFor(m))
	if m.callCount() != 1 {
		t.Fatalf("non-technical result must be cached, got %d calls", m.callCount())
	}
}

func TestRunDescribePassFailsLoudOnEmptyModel(t *testing.T) {
	// A non-vision model returns empty content for everything. The pass must NOT cache, must count
	// EmptyReplies, and must return an error (exit non-zero) — the guard that would have caught ornith.
	dir := writeArtifact(t, "broken",
		[]ExtractedImage{{Filename: "f.png", AssetPath: "f.png"}},
		map[string][]byte{"f.png": bigBytes(7, 4096)})
	m := newMockOllama(t, func([]byte) string { return "" })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err == nil {
		t.Fatal("empty-only model must be a loud error")
	}
	if stats.EmptyReplies != 1 || stats.Described != 0 {
		t.Fatalf("expected one empty reply: %+v", stats)
	}
	if _, statErr := os.Stat(filepath.Join(dir, visionCacheName)); statErr == nil {
		if data, _ := os.ReadFile(filepath.Join(dir, visionCacheName)); strings.Contains(string(data), "f.png") {
			t.Fatal("empty reply must never be cached")
		}
	}
}

func TestRunDescribePassSkipsUndecodableFormats(t *testing.T) {
	// pdfimages -all emits CCITT/JBIG2/EMF and its own .params sidecars, which are NOT VLM-decodable.
	// They must be skipped and COUNTED (a visible SkippedFormat), never sent to the model as errors.
	dir := writeArtifact(t, "scanned",
		[]ExtractedImage{
			{Filename: "scan.ccitt", AssetPath: "scan.ccitt"},
			{Filename: "meta.params", AssetPath: "meta.params"},
			{Filename: "vec.emf", AssetPath: "vec.emf"},
			{Filename: "real.png", AssetPath: "real.png"},
		},
		map[string][]byte{
			"scan.ccitt":  bigBytes(50, 4096),
			"meta.params": bigBytes(51, 4096),
			"vec.emf":     bigBytes(52, 4096),
			"real.png":    bigBytes(53, 4096),
		})
	m := newMockOllama(t, func([]byte) string { return "described" })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if stats.SkippedFormat != 3 || stats.Described != 1 || stats.Errors != 0 {
		t.Fatalf("only the PNG should reach the model: %+v", stats)
	}
	if m.callCount() != 1 {
		t.Fatalf("undecodable formats must not be sent, got %d calls", m.callCount())
	}
}

func TestRunDescribePassRespectsBudget(t *testing.T) {
	// Two DISTINCT images, budget of 1 → exactly one call, BudgetHit set.
	dir := writeArtifact(t, "budget",
		[]ExtractedImage{
			{Filename: "x.png", AssetPath: "x.png"},
			{Filename: "y.png", AssetPath: "y.png"},
		},
		map[string][]byte{"x.png": bigBytes(20, 4096), "y.png": bigBytes(40, 4096)})
	m := newMockOllama(t, func([]byte) string { return "desc" })
	cfg := cfgFor(m)
	cfg.Budget = 1
	stats, err := RunDescribePass(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if m.callCount() != 1 || !stats.BudgetHit || stats.Described != 1 {
		t.Fatalf("budget=1 must cap to one call: calls=%d %+v", m.callCount(), stats)
	}
}

func TestRunDescribePassSkipsMalformedSidecarAndMissingAsset(t *testing.T) {
	dir := writeArtifact(t, "good",
		[]ExtractedImage{{Filename: "g.png", AssetPath: "g.png"}},
		map[string][]byte{"g.png": bigBytes(9, 4096)})
	// A non-Document JSON and a report must be skipped, not crash.
	_ = os.WriteFile(filepath.Join(dir, "benchmark_report.json"), []byte(`{"score": 1}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "junk.json"), []byte(`not json at all`), 0o644)
	// A sidecar whose asset file is missing must be counted, not fatal.
	docMissing := &Document{Title: "missing", DocType: "pdf", Metadata: map[string]string{},
		Images: []ExtractedImage{{Filename: "gone.png", AssetPath: "gone.png"}}}
	mb, _ := json.MarshalIndent(docMissing.ToDict(), "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "missing.json"), mb, 0o644)

	m := newMockOllama(t, func([]byte) string { return "fig" })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err != nil {
		t.Fatalf("malformed inputs must not fail the pass: %v", err)
	}
	if stats.Described != 1 || stats.SkippedNoFile != 1 {
		t.Fatalf("expected 1 described + 1 missing-file: %+v", stats)
	}
}

func TestVisionCacheCorruptDegradesToEmpty(t *testing.T) {
	dir := writeArtifact(t, "c",
		[]ExtractedImage{{Filename: "c.png", AssetPath: "c.png"}},
		map[string][]byte{"c.png": bigBytes(11, 4096)})
	if err := os.WriteFile(filepath.Join(dir, visionCacheName), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newMockOllama(t, func([]byte) string { return "recovered" })
	stats, err := RunDescribePass(dir, cfgFor(m))
	if err != nil || stats.Described != 1 {
		t.Fatalf("corrupt cache must degrade to re-describe: %+v %v", stats, err)
	}
}

func TestDescribeImageConcurrentNoRace(t *testing.T) {
	// The call path holds no shared mutable state; hammer it under -race to prove it.
	m := newMockOllama(t, func([]byte) string { return "ok" })
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(seed byte) {
			defer wg.Done()
			if _, err := describeImage(bigBytes(seed, 4096), "cap", cfgFor(m)); err != nil {
				t.Errorf("concurrent describe: %v", err)
			}
		}(byte(i))
	}
	wg.Wait()
	if m.callCount() != 32 {
		t.Fatalf("expected 32 calls, got %d", m.callCount())
	}
}

// --- Regression: the "described table" defect (spike_30 §11) ---------------------------------------
//
// The prompt used to make the model PICK ONE MODE — transcribe a page, or describe a figure. A
// screenshot of a data table is a SCREEN, so the model chose DESCRIBE and emitted "a log table with
// columns for Date, User, Event Type, Severity, and Details": column names kept, every row discarded.
// Corpus-wide that left 18 of 2,778 figure chunks (0.6%) holding a transcribed table, and alert code
// 4060 — printed on a manual page — findable nowhere. These tests pin the properties that fix it.

func TestVisionPromptTranscribesTablesRatherThanDescribingThem(t *testing.T) {
	// The exclusive mode framing is the defect itself: with it, a data-bearing SCREEN can satisfy the
	// prompt by naming its columns. Content and format must be additive, never alternatives.
	if strings.Contains(visionPrompt, "Pick ONE mode") {
		t.Fatal("prompt still forces an exclusive mode — a screenshot of a table will be described, not transcribed")
	}
	for _, want := range []string{
		"EVERY data row",     // no sampling the rows it feels like
		"Markdown table",     // a table must come back as a table, not prose
		"table is a table",   // the screenshot-of-a-table case, stated explicitly
		"exactly as printed", // codes/numbers must not be normalised or rounded
	} {
		if !strings.Contains(visionPrompt, want) {
			t.Errorf("prompt lost the %q instruction — data-fidelity guarantee is gone", want)
		}
	}
	// Format and visual detail are what the OLD prompt got right; the fix must not trade them away.
	for _, want := range []string{"FORMAT:", "CONTENT:", "VISUAL:"} {
		if !strings.Contains(visionPrompt, want) {
			t.Errorf("prompt dropped the %s section", want)
		}
	}
	// The decorative escape hatch must survive, or logos start accreting fabricated text.
	if !strings.Contains(visionPrompt, nonTechnicalSentinel) {
		t.Fatal("prompt lost the NON-TECHNICAL escape hatch — decorative assets will get invented content")
	}
}

func TestVisionNumPredictFitsTheWorstCaseTable(t *testing.T) {
	// The corpus's worst legitimate transcription is spike_30's T4: a 69x4 register page, ~2.5-3.5K
	// tokens of Markdown. A cap below that truncates mid-row — and §9 measured that truncation is
	// SILENT, costing two models a 0.0 that looked like blindness. Guard both sides of the bound.
	const worstCaseTableTokens = 3500
	if visionNumPredict < worstCaseTableTokens {
		t.Fatalf("num_predict %d truncates the worst-case table (~%d tokens) mid-row",
			visionNumPredict, worstCaseTableTokens)
	}
	// Upper side: the reply still has to fit num_ctx alongside the image and prompt.
	if visionNumPredict > 8192 {
		t.Fatalf("num_predict %d cannot fit the 8192 num_ctx budget with the image and prompt",
			visionNumPredict)
	}
}

func TestOCRTierSendsTheLowerBudget(t *testing.T) {
	// The transcriber's budget must be the OCR cap, not the describer's — that gap is the 22s/image cost.
	m := mockOllamaFull(t, "glm-ocr:latest", "x", "stop", func([]byte) string { return "ok" })
	cfg := cfgFor(m)
	cfg.Tier = TierOCR
	if _, err := describeImage(bigBytes(41, 4096), "", cfg); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	opts := req["options"].(map[string]any)
	if np, _ := opts["num_predict"].(float64); int(np) != ocrNumPredict {
		t.Fatalf("OCR tier num_predict = %v, want %d", opts["num_predict"], ocrNumPredict)
	}
	if ocrNumPredict >= visionNumPredict {
		t.Fatal("the OCR cap must be lower than the describer's budget or it saves nothing")
	}
}

func TestDescribeImageSendsTheTranscriptionBudget(t *testing.T) {
	// The constant is only worth anything if it actually reaches Ollama.
	m := newMockOllama(t, func(body []byte) string { return "ok" })
	if _, err := describeImage(bigBytes(1, 4096), "", cfgFor(m)); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	opts := req["options"].(map[string]any)
	if np, _ := opts["num_predict"].(float64); int(np) != visionNumPredict {
		t.Fatalf("num_predict sent = %v, want %d", opts["num_predict"], visionNumPredict)
	}
}

func TestDescribeImageKeepsMultiSectionReplyIntact(t *testing.T) {
	// A FORMAT/CONTENT/VISUAL reply is multi-line with a Markdown table in the middle. Nothing in the
	// path may reflow, split, or truncate it — only outer whitespace is trimmed.
	reply := "FORMAT: screenshot of a data table\n" +
		"CONTENT:\n| Timestamp | Event ID |\n| :--- | :--- |\n| 25-Apr-22 12:24 PM | 4060 |\n" +
		"VISUAL: omitted"
	m := newMockOllama(t, func(body []byte) string { return "  " + reply + "\n" })
	got, err := describeImage(bigBytes(1, 4096), "", cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != reply {
		t.Fatalf("multi-section reply mangled:\n got %q\nwant %q", got, reply)
	}
	if !strings.Contains(got.Text, "4060") {
		t.Fatal("the event code — the whole point of transcribing — did not survive")
	}
}

// --- Regression: provenance + the silent cross-model cache skip ----------------------------------
//
// The cache was keyed by the IMAGE HASH ALONE. Running -describe with a second model therefore served
// the FIRST model's reply and reported "cached" without ever calling the second — measured live: a
// glm-ocr prompt echo was stored as if it were a gemma4 description, and because that echo begins
// "FORMAT: one line naming what the asset is…" it superficially reads like one. Silent, and it survives
// casual inspection. These tests pin the fix.

// mockOllamaFull replies with the full ollama envelope so provenance fields can be asserted.
func mockOllamaFull(t *testing.T, model, createdAt, doneReason string, content func([]byte) string) *mockOllama {
	t.Helper()
	m := &mockOllama{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.calls++
		m.bodies = append(m.bodies, body)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message":     map[string]string{"content": content(body)},
			"model":       model,
			"created_at":  createdAt,
			"done_reason": doneReason,
		})
	}))
	t.Cleanup(m.server.Close)
	return m
}

func TestDescribeImageRecordsModelTimestampAndDoneReason(t *testing.T) {
	m := mockOllamaFull(t, "gemma4:31b", "2026-09-17T14:05:20Z", "stop",
		func([]byte) string { return "a wiring diagram" })
	res, err := describeImage(bigBytes(1, 4096), "", cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "gemma4:31b" || res.CreatedAt != "2026-09-17T14:05:20Z" || res.DoneReason != "stop" {
		t.Fatalf("provenance not captured: %+v", res)
	}
}

func TestDescribeImageTrustsTheServersModelNotTheRequested(t *testing.T) {
	// The server reports what it ACTUALLY ran. Recording the requested name instead would hide a
	// substitution behind provenance that looks authoritative.
	m := mockOllamaFull(t, "something-else:7b", "2026-09-17T00:00:00Z", "stop",
		func([]byte) string { return "x" })
	cfg := cfgFor(m)
	cfg.Model = "gemma4:31b"
	res, err := describeImage(bigBytes(1, 4096), "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "something-else:7b" {
		t.Fatalf("recorded %q, want the model the SERVER reported", res.Model)
	}
}

func TestDescribeImageFallsBackToRequestedModelWhenServerOmitsIt(t *testing.T) {
	m := newMockOllama(t, func([]byte) string { return "x" }) // envelope has no "model" field
	cfg := cfgFor(m)
	cfg.Model = "gemma4:31b"
	res, err := describeImage(bigBytes(1, 4096), "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "gemma4:31b" {
		t.Fatalf("provenance left blank when the server omits model: %+v", res)
	}
}

func TestSecondModelIsNotServedTheFirstModelsCachedReply(t *testing.T) {
	assets := map[string][]byte{"a.png": bigBytes(7, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{Filename: "a.png", AssetPath: "assets/a.png"}}, assets)

	first := mockOllamaFull(t, "model-one", "2026-09-17T10:00:00Z", "stop",
		func([]byte) string { return "FIRST MODEL OUTPUT" })
	c1 := VisionConfig{OllamaURL: first.server.URL, Model: "model-one", MinBytes: 1}
	if _, err := RunDescribePass(dir, c1); err != nil {
		t.Fatal(err)
	}

	second := mockOllamaFull(t, "model-two", "2026-09-17T11:00:00Z", "stop",
		func([]byte) string { return "SECOND MODEL OUTPUT" })
	c2 := VisionConfig{OllamaURL: second.server.URL, Model: "model-two", MinBytes: 1}
	st, err := RunDescribePass(dir, c2)
	if err != nil {
		t.Fatal(err)
	}
	if second.callCount() == 0 {
		t.Fatal("the second model was never called — its run was silently served from the first's cache")
	}
	if st.Cached != 0 {
		t.Errorf("second run reported %d cached; a different model must not hit the first's entries", st.Cached)
	}
	var doc Document
	raw, err := os.ReadFile(filepath.Join(dir, "doc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Images[0].OllamaAnalysis; got != "SECOND MODEL OUTPUT" {
		t.Fatalf("stored %q — the first model's reply survived the second pass", got)
	}
	if got := doc.Images[0].VisionModel; got != "model-two" {
		t.Fatalf("provenance says %q, want model-two", got)
	}
}

func TestSameModelStillResumesFromCache(t *testing.T) {
	// The fix must not break resume: re-running the SAME model must still skip the work.
	assets := map[string][]byte{"a.png": bigBytes(9, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{Filename: "a.png", AssetPath: "assets/a.png"}}, assets)
	mk := func() *mockOllama {
		return mockOllamaFull(t, "model-one", "2026-09-17T10:00:00Z", "stop",
			func([]byte) string { return "OUT" })
	}
	m1 := mk()
	if _, err := RunDescribePass(dir, VisionConfig{OllamaURL: m1.server.URL, Model: "model-one", MinBytes: 1}); err != nil {
		t.Fatal(err)
	}
	m2 := mk()
	st, err := RunDescribePass(dir, VisionConfig{OllamaURL: m2.server.URL, Model: "model-one", MinBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if m2.callCount() != 0 || st.Cached != 1 {
		t.Fatalf("same-model re-run should resume from cache: calls=%d cached=%d", m2.callCount(), st.Cached)
	}
}

func TestTruncatedReplyIsCounted(t *testing.T) {
	// done_reason=="length" means the reply hit num_predict mid-output. Truncation has been this
	// pipeline's most persistent failure and was previously only ever found by hand, after the fact.
	assets := map[string][]byte{"a.png": bigBytes(11, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{Filename: "a.png", AssetPath: "assets/a.png"}}, assets)
	m := mockOllamaFull(t, "m", "2026-09-17T10:00:00Z", "length", func([]byte) string { return "cut off mid-" })
	st, err := RunDescribePass(dir, VisionConfig{OllamaURL: m.server.URL, Model: "m", MinBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if st.Truncated != 1 {
		t.Fatalf("Truncated = %d, want 1", st.Truncated)
	}
}

func TestLegacyFlatCacheIsMigratedNotDiscarded(t *testing.T) {
	// Re-keying blindly would invalidate every cached description and force a ~37 h corpus re-describe.
	assets := map[string][]byte{"a.png": bigBytes(13, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{Filename: "a.png", AssetPath: "assets/a.png"}}, assets)
	h := hashBytes(assets["a.png"])
	legacy, err := json.Marshal(map[string]string{h: "LEGACY DESCRIPTION"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, visionCacheName), legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	m := mockOllamaFull(t, defaultVisionModel, "x", "stop", func([]byte) string { return "FRESH" })
	st, err := RunDescribePass(dir, VisionConfig{OllamaURL: m.server.URL, Model: defaultVisionModel, MinBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if m.callCount() != 0 || st.Cached != 1 {
		t.Fatalf("legacy entry not migrated: calls=%d cached=%d", m.callCount(), st.Cached)
	}
}

// --- The OCR tier: additive, gated, separately cached ---------------------------------------------

func TestOCRTierWritesOcrFieldsAndLeavesTheDescriptionAlone(t *testing.T) {
	// The transcription is ADDITIVE. Overwriting OllamaAnalysis would, on a photograph, replace a useful
	// description with an empty transcription — and an undescribed image is not a retrievable unit, so
	// the figure would vanish from the corpus entirely.
	assets := map[string][]byte{"a.png": bigBytes(21, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{
		Filename: "a.png", AssetPath: "assets/a.png", OllamaAnalysis: "EXISTING DESCRIPTION",
		VisionModel: "gemma4:31b",
	}}, assets)
	m := mockOllamaFull(t, "glm-ocr:latest", "2026-09-17T12:00:00Z", "stop", func([]byte) string {
		return "Date User Event\n04/19 acme 3062\n04/19 acme 3061\n04/19 acme 4060"
	})
	if _, err := RunDescribePass(dir, VisionConfig{
		Tier: TierOCR, OllamaURL: m.server.URL, Model: "glm-ocr:latest", MinBytes: 1}); err != nil {
		t.Fatal(err)
	}
	img := readImage(t, dir, "doc")
	if img.OllamaAnalysis != "EXISTING DESCRIPTION" || img.VisionModel != "gemma4:31b" {
		t.Fatalf("OCR tier overwrote the describer's fields: %+v", img)
	}
	if !strings.Contains(img.OcrText, "4060") {
		t.Fatalf("transcription not stored: %q", img.OcrText)
	}
	if img.OcrModel != "glm-ocr:latest" || img.OcrAt != "2026-09-17T12:00:00Z" || img.OcrDoneReason != "stop" {
		t.Fatalf("OCR provenance not recorded: %+v", img)
	}
}

func TestOCRTierRejectsDegenerateRepliesInsteadOfStoringThem(t *testing.T) {
	// Measured on pictorial assets: 16 of 20 OCR replies are empty, a prompt echo, or a decoder loop.
	for _, tc := range []struct{ name, reply string }{
		{"empty", "   "},
		{"bare fence", "```markdown"},
		{"pure loop", "POLAROID POLAROID POLAROID POLAROID POLAROID POLAROID POLAROID"},
		{"thin label", "Acme GT\nFLOW TRANSFECTION SYSTEM\nDELL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assets := map[string][]byte{"a.png": bigBytes(23, 8192)}
			dir := writeArtifact(t, "doc", []ExtractedImage{{
				Filename: "a.png", AssetPath: "assets/a.png", OllamaAnalysis: "KEEP ME"}}, assets)
			m := mockOllamaFull(t, "glm-ocr:latest", "x", "stop", func([]byte) string { return tc.reply })
			st, err := RunDescribePass(dir, VisionConfig{
				Tier: TierOCR, OllamaURL: m.server.URL, Model: "glm-ocr:latest", MinBytes: 1})
			if err != nil && tc.reply != "   " { // an all-empty run is the fail-loud case, not this one
				t.Fatal(err)
			}
			img := readImage(t, dir, "doc")
			if img.OcrText != "" {
				t.Errorf("degenerate reply was stored: %q", img.OcrText)
			}
			if img.OllamaAnalysis != "KEEP ME" {
				t.Errorf("the description was damaged by a rejected OCR reply: %q", img.OllamaAnalysis)
			}
			if tc.reply != "   " && st.OCRRejected != 1 {
				t.Errorf("OCRRejected = %d, want 1", st.OCRRejected)
			}
		})
	}
}

func TestOCRTierTrimsTheDegenerateTailBeforeStoring(t *testing.T) {
	assets := map[string][]byte{"a.png": bigBytes(25, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{Filename: "a.png", AssetPath: "assets/a.png"}}, assets)
	real := "Date User Event\n04/19 acme 3062\n04/19 acme 4060\nEnd of table"
	m := mockOllamaFull(t, "glm-ocr:latest", "x", "length", func([]byte) string {
		return real + "\n```\n```\n```\n```\n```\n```\n```\n```"
	})
	st, err := RunDescribePass(dir, VisionConfig{
		Tier: TierOCR, OllamaURL: m.server.URL, Model: "glm-ocr:latest", MinBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	img := readImage(t, dir, "doc")
	if !strings.Contains(img.OcrText, "4060") || !strings.Contains(img.OcrText, "End of table") {
		t.Fatalf("the trim cut real content: %q", img.OcrText)
	}
	if strings.Count(img.OcrText, "```") > 1 {
		t.Fatalf("the loop tail survived: %q", img.OcrText)
	}
	if st.Truncated != 1 {
		t.Errorf("done_reason=length not counted: Truncated=%d", st.Truncated)
	}
}

func TestSameModelInTwoTiersDoesNotShareCacheEntries(t *testing.T) {
	// The same model answers two DIFFERENT questions in the two tiers; sharing an entry would serve a
	// description where a transcription was asked for (the cross-model bug, one level down).
	assets := map[string][]byte{"a.png": bigBytes(27, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{Filename: "a.png", AssetPath: "assets/a.png"}}, assets)
	v := mockOllamaFull(t, "same:1b", "x", "stop", func([]byte) string { return "FORMAT: screenshot\nCONTENT: a b c d e f g h" })
	if _, err := RunDescribePass(dir, VisionConfig{
		Tier: TierVision, OllamaURL: v.server.URL, Model: "same:1b", MinBytes: 1}); err != nil {
		t.Fatal(err)
	}
	o := mockOllamaFull(t, "same:1b", "x", "stop", func([]byte) string { return "literal one two three four five six seven" })
	if _, err := RunDescribePass(dir, VisionConfig{
		Tier: TierOCR, OllamaURL: o.server.URL, Model: "same:1b", MinBytes: 1}); err != nil {
		t.Fatal(err)
	}
	if o.callCount() == 0 {
		t.Fatal("the OCR tier was served the vision tier's cached reply for the same model")
	}
	img := readImage(t, dir, "doc")
	if !strings.Contains(img.OcrText, "literal") || !strings.Contains(img.OllamaAnalysis, "FORMAT:") {
		t.Fatalf("tiers crossed: analysis=%q ocr=%q", img.OllamaAnalysis, img.OcrText)
	}
}

func readImage(t *testing.T, dir, stem string) ExtractedImage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, stem+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Images) == 0 {
		t.Fatal("no images in sidecar")
	}
	return doc.Images[0]
}

// TestIncompleteEnvelopeCountsAsCutOff is named for a real measurement: glm-ocr on a dense page at
// num_predict=4096 returns only {created_at, done, message, model} with done=false and NO done_reason,
// while the same model at num_predict=24 reports done_reason="length" normally. Reading an absent
// done_reason as success would mark a visibly cut-off transcription as complete.
func TestIncompleteEnvelopeCountsAsCutOff(t *testing.T) {
	m := &mockOllama{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.calls++
		m.bodies = append(m.bodies, body)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{ // no done_reason, no eval_count, done=false
			"message": map[string]string{"content": "cut off mid-"}, "model": "glm-ocr:latest",
			"created_at": "2026-09-17T15:16:51Z", "done": false,
		})
	}))
	t.Cleanup(m.server.Close)

	res, err := describeImage(bigBytes(31, 4096), "", cfgFor(m))
	if err != nil {
		t.Fatal(err)
	}
	if res.DoneReason != doneReasonIncomplete {
		t.Fatalf("done_reason = %q, want %q for an incomplete envelope", res.DoneReason, doneReasonIncomplete)
	}
	if !isCutOff(res.DoneReason) {
		t.Fatal("an incomplete envelope must count as cut off")
	}
}

// TestLegacyMigrationDoesNotLeaveBothKeyFormats is named for a bug seen on the real cache: Go's json
// decoder records a type error but keeps decoding, so the failed map[string]visionResult attempt left
// every legacy key present as a zero-value entry, and migrating on top of that residue wrote BOTH formats
// — 2,666 junk keys beside 2,666 real ones. Never read, but dead weight that makes the count lie.
func TestLegacyMigrationDoesNotLeaveBothKeyFormats(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]string{"aaa": "one", "bbb": "two", "ccc": "three"}
	blob, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, visionCacheName), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	c := loadVisionCache(dir, TierVision, defaultVisionModel)
	if len(c.m) != len(legacy) {
		t.Fatalf("cache holds %d entries after migrating %d — residue from the failed decode", len(c.m), len(legacy))
	}
	for k := range c.m {
		if !strings.Contains(k, "\x00") {
			t.Errorf("legacy-format key %q survived migration", k)
		}
	}
	if v, ok := c.get("aaa"); !ok || v.Text != "one" {
		t.Errorf("migrated entry not readable under the tier key: %+v", v)
	}
}

// TestOCRTierDoesNotStoreOurOwnPromptBack is named for a measured corpus defect: 361 of 3,239 stored
// transcriptions (11.1%) began with "Nearby page text (context, may be noisy):" — our prompt's framing,
// not the image's content. A search would have answered with our instructions instead of the manual.
func TestOCRTierDoesNotStoreOurOwnPromptBack(t *testing.T) {
	leaked := "Nearby page text (context, may be noisy): System Labeling Front High Voltage Label\n" +
		"Transcribe this image completely and verbatim as plain text.\n" +
		"MODEL: SPRUCE\nSerial 991\nFuses: 4A SB 250V\nAC 100-240V"
	assets := map[string][]byte{"a.png": bigBytes(61, 8192)}
	dir := writeArtifact(t, "doc", []ExtractedImage{{
		Filename: "a.png", AssetPath: "assets/a.png", Caption: "System Labeling Front High Voltage Label"}}, assets)
	m := mockOllamaFull(t, "glm-ocr:latest", "x", "stop", func([]byte) string { return leaked })
	if _, err := RunDescribePass(dir, VisionConfig{
		Tier: TierOCR, OllamaURL: m.server.URL, Model: "glm-ocr:latest", MinBytes: 1}); err != nil {
		t.Fatal(err)
	}
	got := readImage(t, dir, "doc").OcrText
	for _, bad := range []string{"Nearby page text", "Transcribe this image completely"} {
		if strings.Contains(got, bad) {
			t.Errorf("our own prompt was stored as page content: %q", got)
		}
	}
	// Real text on the leaked line and after it must survive — 279 of the 361 leaked records had content.
	for _, want := range []string{"System Labeling Front High Voltage Label", "MODEL: SPRUCE", "4A SB 250V"} {
		if !strings.Contains(got, want) {
			t.Errorf("stripping the leak also removed real content %q from %q", want, got)
		}
	}
}

func TestOCRTierSendsNoPageContext(t *testing.T) {
	// The caption situates a DESCRIBER. A transcriber must read only the image; sending it is what the
	// model echoed back.
	m := mockOllamaFull(t, "glm-ocr:latest", "x", "stop", func([]byte) string { return "ok" })
	cfg := cfgFor(m)
	cfg.Tier = TierOCR
	if _, err := describeImage(bigBytes(63, 4096), "a very distinctive caption string", cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(m.bodies[0]), "a very distinctive caption string") {
		t.Fatal("the OCR tier sent page context; that is what leaks back into the corpus")
	}
	// The describer still gets it.
	m2 := mockOllamaFull(t, "gemma4:31b", "x", "stop", func([]byte) string { return "ok" })
	cfg2 := cfgFor(m2)
	cfg2.Tier = TierVision
	if _, err := describeImage(bigBytes(63, 4096), "a very distinctive caption string", cfg2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(m2.bodies[0]), "a very distinctive caption string") {
		t.Fatal("the describer lost its page context")
	}
}

// The leaks are PARAPHRASES, which is why whole-phrase matching caught almost none of them.
func TestStripPromptLeakCatchesParaphrases(t *testing.T) {
	cases := []struct{ in, mustLose, mustKeep string }{
		{"Transcribe this image completely and verbatim: Step 2 – Tips for chatter posts",
			"Transcribe this image", "Tips for chatter posts"},
		{"Set Read Properties\nRead temperature: 25 OK\nTranscribe this image completely and verbatim as printed — do not round, reformat, summarise or omit anything.",
			"Transcribe this image", "Read temperature: 25 OK"},
		{"Nearby page text (context, may be noisy): System Labeling Front High Voltage Label",
			"Nearby page text", "System Labeling Front High Voltage Label"},
		{"MODEL: SPRUCE\nOutput only the transcription.\nSerial 991",
			"Output only the transcription", "Serial 991"},
	}
	for _, c := range cases {
		got := stripPromptLeak(c.in)
		if strings.Contains(strings.ToLower(got), strings.ToLower(c.mustLose)) {
			t.Errorf("prompt text survived: %q", got)
		}
		if !strings.Contains(got, c.mustKeep) {
			t.Errorf("real content %q was removed from %q", c.mustKeep, got)
		}
	}
}

func TestStripPromptLeakLeavesOrdinaryTextAlone(t *testing.T) {
	// A manual's real text must pass through untouched.
	in := "Date User Event Severity Details\n04/19/22 acme 3062 Audit Anti virus scan completed.\n" +
		"WARNING: Hazardous voltage. MODEL: SPRUCE. Fuses: 4A SB 250V"
	if got := stripPromptLeak(in); got != in {
		t.Fatalf("ordinary page text was altered:\n got %q\nwant %q", got, in)
	}
}

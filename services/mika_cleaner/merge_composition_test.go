package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The merge put two independently-developed vision passes on ONE transport (visionChat) and ONE cache
// type. Both sides' own tests still pass, which proves neither was broken — it does NOT prove they
// compose. These probe the seams the merge created, which is where a merge actually goes wrong.

// SEAM 1: the two passes must never read each other's entries. They are scoped twice over — a different
// FILE and a different TIER — and the tier is the one that matters, because a future pass pointed at the
// same file would otherwise silently serve a describer's prose as a table transcription.
func TestDescribeAndTableCachesCannotSeeEachOther(t *testing.T) {
	dir := t.TempDir()
	const hash = "same-image-hash"

	describe := loadVisionCache(dir, TierVision, "test-vlm")
	if err := describe.put(hash, visionResult{Text: "a photograph of a pump", Model: "test-vlm"}); err != nil {
		t.Fatal(err)
	}
	table := loadNamedCache(dir, tableCacheName, TierTable, "test-vlm")
	if got, ok := table.get(hash); ok {
		t.Errorf("the table pass read the describe pass's entry: %q", got.Text)
	}
	if err := table.put(hash, visionResult{Text: "| a | b |", Model: "test-vlm"}); err != nil {
		t.Fatal(err)
	}
	if got, ok := describe.get(hash); !ok || got.Text != "a photograph of a pump" {
		t.Errorf("the describe entry was clobbered: %q %v", got.Text, ok)
	}

	// Same FILE, different TIER: the file split is a convenience, the tier is the guarantee.
	sameFile := loadNamedCache(dir, tableCacheName, TierOCR, "test-vlm")
	if got, ok := sameFile.get(hash); ok {
		t.Errorf("a different tier read the table entry out of the same file: %q", got.Text)
	}
	// ...and a different MODEL in the same tier and file is a miss too.
	otherModel := loadNamedCache(dir, tableCacheName, TierTable, "other-vlm")
	if got, ok := otherModel.get(hash); ok {
		t.Errorf("a different model read the table entry: %q", got.Text)
	}
}

// SEAM 2: both caches must survive a reload from disk, or a resumed run redoes everything.
func TestBothCachesRoundTripThroughDisk(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ name, file, tier string }{
		{"describe", visionCacheName, TierVision},
		{"table", tableCacheName, TierTable},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := loadNamedCache(dir, c.file, c.tier, "test-vlm")
			if err := w.put("h", visionResult{Text: "x", Model: "test-vlm", DoneReason: "stop"}); err != nil {
				t.Fatal(err)
			}
			r := loadNamedCache(dir, c.file, c.tier, "test-vlm")
			got, ok := r.get("h")
			if !ok || got.Text != "x" || got.Model != "test-vlm" || got.DoneReason != "stop" {
				t.Errorf("reload lost the entry or its provenance: %+v %v", got, ok)
			}
		})
	}
	// The two files are genuinely separate on disk.
	for _, f := range []string{visionCacheName, tableCacheName} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s was not written: %v", f, err)
		}
	}
}

// SEAM 3: the legacy flat-string migration belongs to the DESCRIBE cache only. Running it over the table
// cache would invent TierVision entries in a file that has no legacy ancestor.
func TestLegacyMigrationIsScopedToTheDescribeCache(t *testing.T) {
	dir := t.TempDir()
	flat := map[string]string{"h1": "an old description"}
	b, _ := json.Marshal(flat)
	for _, f := range []string{visionCacheName, tableCacheName} {
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := loadVisionCache(dir, TierVision, defaultVisionModel).get("h1"); !ok || got.Text != "an old description" {
		t.Errorf("the describe cache failed to migrate its legacy entry: %+v %v", got, ok)
	}
	// loadNamedCache does not migrate: a flat file is simply unreadable as results and degrades to empty.
	plain := loadNamedCache(dir, tableCacheName, TierVision, defaultVisionModel)
	if got, ok := plain.get("h1"); ok {
		t.Errorf("loadNamedCache migrated a legacy file it does not own: %q", got.Text)
	}
}

// SEAM 4: tier still drives the output budget through the new indirection. describeImage picks
// num_predict and hands it to visionChat; a refactor that dropped that would be invisible in the reply.
func TestTierStillDrivesNumPredictThroughVisionChat(t *testing.T) {
	for _, c := range []struct {
		tier string
		want float64
	}{{TierVision, visionNumPredict}, {TierOCR, ocrNumPredict}} {
		t.Run(c.tier, func(t *testing.T) {
			m := newMockOllama(t, func([]byte) string { return "text" })
			cfg := cfgFor(m)
			cfg.Tier = c.tier
			if _, err := describeImage(bigBytes(3, 4096), "", cfg); err != nil {
				t.Fatal(err)
			}
			var req map[string]any
			if err := json.Unmarshal(m.bodies[0], &req); err != nil {
				t.Fatal(err)
			}
			opts := req["options"].(map[string]any)
			if np := opts["num_predict"].(float64); np != c.want {
				t.Errorf("tier %q sent num_predict %v, want %v", c.tier, np, c.want)
			}
			if ctx := opts["num_ctx"].(float64); ctx != 8192 {
				t.Errorf("num_ctx must stay bounded at 8192, got %v", ctx)
			}
		})
	}
	// The table pass sets its own, larger budget and must NOT inherit the describe tier's.
	m := newMockOllama(t, func([]byte) string { return "| a |" })
	if _, err := transcribeTablePage(bigBytes(4, 4096), cfgFor(m)); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	if np := req["options"].(map[string]any)["num_predict"].(float64); np != 3072 {
		t.Errorf("the table pass sent num_predict %v, want its own 3072", np)
	}
}

// SEAM 5: the OCR tier's context suppression must survive the extraction. A transcriber handed page text
// echoes it back — measured at 361 of 3,239 replies — so the caption must reach the describer and only
// the describer, even though both now go through one transport.
func TestCaptionReachesTheDescriberAndNotTheTranscriber(t *testing.T) {
	const caption = "UNIQUE-CAPTION-MARKER"
	for _, c := range []struct {
		tier string
		want bool
	}{{TierVision, true}, {TierOCR, false}} {
		m := newMockOllama(t, func([]byte) string { return "text" })
		cfg := cfgFor(m)
		cfg.Tier = c.tier
		if _, err := describeImage(bigBytes(5, 4096), caption, cfg); err != nil {
			t.Fatal(err)
		}
		var req map[string]any
		if err := json.Unmarshal(m.bodies[0], &req); err != nil {
			t.Fatal(err)
		}
		content := req["messages"].([]any)[0].(map[string]any)["content"].(string)
		if got := strings.Contains(content, caption); got != c.want {
			t.Errorf("tier %q: caption present = %v, want %v", c.tier, got, c.want)
		}
	}
	// The table prompt is its own and never carries a caption either.
	m := newMockOllama(t, func([]byte) string { return "| a |" })
	if _, err := transcribeTablePage(bigBytes(6, 4096), cfgFor(m)); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(m.bodies[0], &req); err != nil {
		t.Fatal(err)
	}
	if c := req["messages"].([]any)[0].(map[string]any)["content"].(string); strings.Contains(c, "Nearby page text") {
		t.Error("the table prompt picked up the describer's caption framing")
	}
}

// SEAM 6: streaming is conditional on the watchdog, for EVERY caller. A pass that streamed unconditionally
// after the merge would change the wire format for the table pass, which never asked for it.
func TestStreamingIsArmedOnlyByTheWatchdog(t *testing.T) {
	check := func(name string, call func(VisionConfig) error, cfg VisionConfig, want bool) {
		m := newMockOllama(t, func([]byte) string { return "text" })
		cfg.Model, cfg.OllamaURL, cfg.MinBytes = "test-vlm", m.server.URL, 3*1024
		if err := call(cfg); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var req map[string]any
		if err := json.Unmarshal(m.bodies[0], &req); err != nil {
			t.Fatal(err)
		}
		if got, _ := req["stream"].(bool); got != want {
			t.Errorf("%s: stream = %v, want %v", name, got, want)
		}
		if think, ok := req["think"].(bool); !ok || think {
			t.Errorf("%s: think must be false — a reasoning VLM returns empty content otherwise", name)
		}
	}
	describe := func(cfg VisionConfig) error { _, err := describeImage(bigBytes(7, 4096), "", cfg); return err }
	table := func(cfg VisionConfig) error { _, err := transcribeTablePage(bigBytes(8, 4096), cfg); return err }

	check("describe, watchdog off", describe, VisionConfig{Tier: TierVision}, false)
	check("table, watchdog off", table, VisionConfig{}, false)
	check("describe, watchdog on", describe, VisionConfig{Tier: TierOCR, Watchdog: true}, true)
	// The table pass INHERITS the watchdog if it is armed — it goes through the same transport, and a
	// looping table transcription is exactly as expensive as a looping OCR one.
	check("table, watchdog on", table, VisionConfig{Watchdog: true}, true)
}

// SEAM 7: an empty image is an error from every entry point, not a silent empty result that gets cached.
func TestEmptyImageIsAnErrorEverywhere(t *testing.T) {
	m := newMockOllama(t, func([]byte) string { return "text" })
	if _, err := describeImage(nil, "", cfgFor(m)); err == nil {
		t.Error("describeImage accepted empty bytes")
	}
	if _, err := transcribeTablePage(nil, cfgFor(m)); err == nil {
		t.Error("transcribeTablePage accepted empty bytes")
	}
	if _, err := visionChat("p", nil, map[string]any{}, cfgFor(m)); err == nil {
		t.Error("visionChat accepted empty bytes")
	}
	if n := m.callCount(); n != 0 {
		t.Errorf("an empty image must never reach the model, got %d calls", n)
	}
}

// SEAM 8: the pass-level wiring of seam 1. The cache-API test above proves the two caches CANNOT see each
// other; this proves RunTableTranscribePass actually uses the table one. A mutation pointing it at the
// describe cache survived every existing test — the stats and the sidecar came out identical, because
// nothing asserted WHERE the entries landed. That is the hole this closes: the isolation guarantee is in
// a comment, and a comment is not enforcement.
func TestTableTranscribePassWritesOnlyItsOwnCache(t *testing.T) {
	dir := t.TempDir()
	writePDFSidecar(t, dir, "doc", "/fake/doc.pdf", []int{1})
	orig := pageRenderer
	pageRenderer = func(string, int, time.Duration) ([]byte, error) { return bigBytes(9, 100), nil }
	t.Cleanup(func() { pageRenderer = orig })

	m := newMockOllama(t, func([]byte) string { return "### Pump Assembly\n- wells: 8" })
	if _, err := RunTableTranscribePass(dir, cfgFor(m)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, tableCacheName)); err != nil {
		t.Errorf("the table pass did not write %s: %v", tableCacheName, err)
	}
	if _, err := os.Stat(filepath.Join(dir, visionCacheName)); err == nil {
		t.Errorf("the table pass wrote into the DESCRIBE cache (%s) — the tiers are mixing", visionCacheName)
	}
	// Every key it wrote is scoped to the table tier, so no describe run can ever read one.
	raw, err := os.ReadFile(filepath.Join(dir, tableCacheName))
	if err != nil {
		t.Fatal(err)
	}
	var m2 map[string]visionResult
	if err := json.Unmarshal(raw, &m2); err != nil {
		t.Fatalf("the table cache is not a result cache: %v", err)
	}
	if len(m2) == 0 {
		t.Fatal("nothing was cached, so this asserts nothing")
	}
	for k, v := range m2 {
		if !strings.HasPrefix(k, TierTable+"\x00") {
			t.Errorf("cache key %q is not scoped to the table tier", k)
		}
		if v.Model == "" {
			t.Errorf("entry %q carries no model provenance", k)
		}
	}
}

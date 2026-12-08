// Vision description pass: give every extracted image a searchable text description with a real VLM.
//
// BUSINESS PURPOSE: the cleaner EXTRACTS images (provenance + caption) but does not DESCRIBE them — the
// old inline path called ornith:latest, which is NOT vision-capable, so 6,201/6,201 descriptions were
// empty and the visual half of the diagram-heavy Level IV manuals was invisible to retrieval. This pass
// runs a genuine vision model (default gemma4:31b) over the already-extracted images and writes an
// indexable record onto each sidecar image — its FORMAT, a full TRANSCRIPTION of the text and tables it
// contains, and a short VISUAL note for what text cannot carry — so the figure becomes findable AND its
// data becomes answerable. Description alone was NOT enough: see visionPrompt for the measured defect
// (only 0.6% of figure chunks held a transcribed table) that drove this shape.
//
// It is a SEPARATE pass (not inline in extraction) on purpose, so it can:
//   - DEDUP by content hash across the whole corpus — a logo repeated on every page is described once
//     (measured: ~30% of extracted files are exact duplicates);
//   - FILTER out non-content assets cheaply — tiny files (rules/icons/fills, ~31% are <3KB) are skipped
//     before the VLM, and the model self-classifies decorative images as NON-TECHNICAL;
//   - RESUME — the hash→description cache persists after every call, so a multi-hour batch survives a
//     crash and re-runs describe nothing already done;
//   - BUDGET — a cap on new calls bounds a single run;
//   - FAIL LOUD — an empty model reply is the exact signature of the original broken-vision bug, so it is
//     surfaced as an error, never silently swallowed (the fail-open is what hid the bug for so long).
//
// CRITICALITY: MED. Ollama /api/chat (vision model), think:false (gemma4 is a reasoning model — without
// it the reply is a thinking trace with empty content, the same lesson as ornith in enrich.py).
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"patronus/pkg/deployment"
)

const (
	// defaultVisionModel is the local vision-capable model. gemma4:31b measured ~8s/figure warm and
	// describes Acme figures accurately (7/13 ground-truth tokens on a UI dialog, zero hallucinated
	// components). Overridable via --vision-model when a faster/lighter VLM is pulled.
	defaultVisionModel = "gemma4:31b"
	// defaultMinImageBytes drops rules/icons/solid-fill assets before the VLM. Byte size (not pixel dims)
	// is the reliable filter here: pdfimages records often carry width/height 0, but file size is always
	// present, and the corpus's sub-3KB files are overwhelmingly non-content.
	defaultMinImageBytes = int64(3 * 1024)
	// nonTechnicalSentinel: the model's self-classification for a decorative/empty image. Stored in the
	// cache (so the same asset is never re-sent) but written to the record as an empty description — a
	// logo is not corpus content. Distinct from an empty reply, which is a FAILURE, not a classification.
	nonTechnicalSentinel = "NON-TECHNICAL"
	// doneReasonLength / doneReasonIncomplete are the two shapes a cut-off reply arrives in.
	doneReasonLength     = "length"
	doneReasonIncomplete = "incomplete"
	// doneReasonLoopAborted: the watchdog ended the stream because the model had stopped making progress.
	doneReasonLoopAborted = "loop_aborted"
	visionCacheName       = ".vision_cache.json"
	defaultVisionTimeout  = 240 * time.Second
)

// decodableImageExt is the allowlist of raster formats a VLM (Ollama) can actually decode. pdfimages
// `-all` preserves the PDF's native encoding, so it also emits formats no image model reads: raw CCITT
// fax bitstreams (`.ccitt`, headerless), JBIG2 (`.jb2g`/`.jb2e`), Windows metafiles (`.emf`, vector), and
// its own `.params` sidecars (pure metadata the cleaner currently over-registers as images). Sending any
// of these produces an HTTP 400 that is NOT a model failure — so they are skipped and COUNTED (visibly,
// per no-silent-truncation), never fed to the model. Recovering the real CCITT scans needs a transcode at
// extraction (tracked follow-up), not a describe-time hack.
var decodableImageExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true,
}

// visionPrompt is the caption-aware indexing instruction. It asks for THREE things about every asset —
// what format it is, what it SAYS, and what it SHOWS — deliberately replacing an earlier "pick ONE mode"
// prompt (TRANSCRIBE a page / DESCRIBE a figure) that was the direct cause of a measured corpus defect.
//
// WHY THE EXCLUSIVE MODE WAS THE BUG (spike_30 §11): a screenshot of a data table is a SCREEN, so the
// model dutifully picked DESCRIBE and wrote "a log table with columns for Date, User, Event Type,
// Severity, and Details" — naming the columns while discarding every row. Measured corpus-wide, only
// 18 of 2,778 figure chunks (0.6%) held a transcribed table; alert code 4060, printed on a manual page,
// was findable nowhere. The models were never the limit — every VLM in the §5 bake-off transcribes
// tables at 0.9–1.0 — they were simply asked for a description and gave one.
//
// So format/content/visual are ADDITIVE, not alternatives: FORMAT keeps the asset's kind searchable,
// CONTENT preserves the data an engineer actually looks up, and VISUAL carries only what text cannot.
// The NON-TECHNICAL escape hatch still keeps decorative assets from getting fabricated text.
//
// The opening names the deployment's organisation and engineer (pkg/deployment); its bytes are frozen per
// deployment in testdata/prompt_golden{,.local}/vision.txt.
var visionPrompt = "You are indexing an image from " + deployment.Default.Organisation.WithArticle() +
	" instrument manual or SOP for a " + deployment.Default.EngineerRole.TitleCase() +
	"'s search index. The engineer searches this text to find a specific value, part, " +
	"code, or step — so PRESERVE DATA; never summarise it away.\n" +
	"Reply with these labelled sections:\n" +
	"FORMAT: one line naming what the asset is — scanned page, screenshot, data table, form, report, " +
	"schematic, wiring diagram, photograph, chart, or label.\n" +
	"CONTENT: transcribe EVERY piece of text in the image, faithfully and in reading order — headings, " +
	"numbered steps, labels, field names AND their values, part/error/event codes, serial and lot " +
	"numbers, versions, units, button text, and captions. Render any table as a Markdown table with its " +
	"real header row and EVERY data row; never truncate, sample, or write \"etc\". A screenshot OF a " +
	"table is a table — transcribe it, do not describe it. Copy codes and numbers exactly as printed.\n" +
	"VISUAL: only what the text cannot carry — name the instrument parts, connectors, ports, indicators " +
	"and how they are arranged (2-4 sentences). Omit this section entirely for a purely textual asset.\n" +
	"If the image is a decorative logo, page rule, border, or has no technical content, reply exactly: " +
	nonTechnicalSentinel + ".\n" +
	"Output only those sections."

// visionNumPredict bounds the reply. It must fit the LONGEST legitimate transcription, not a typical one:
// the corpus's worst case is a 69-row x 4-column register page (spike_30 T4), ~2.5-3.5K tokens as
// Markdown. The previous 1536 was sized for a 2-4 sentence description and would silently cut such a
// table mid-row — the exact failure mode §9 measured, where truncation cost two models a 0.0 that looked
// like blindness. 4096 leaves headroom above T4 while still fitting num_ctx alongside the image.
const visionNumPredict = 4096

// ocrNumPredict caps the TRANSCRIPTION tier far lower than the describer, because a transcriber that
// cannot stop burns the whole budget on a loop that is then thrown away. Measured over 634 real replies:
// the raw reply has a median of 5,436 chars and a p90 of 16,334, while the REAL content left after
// trimming has a median of 333 and a p90 of 1,202 — so most of the generation is waste, and it was
// costing 22 s/image.
//
// 2048 tokens is ~7,200 chars, roughly 3.4x the 99th percentile of real content. Every reply exceeding it
// in the measured set was a decoder loop, and all of them were already refused by the degeneracy gate —
// NOT ONE reply in 634 held genuine content beyond this cap. A reply that is cut is also flagged
// (done_reason "length" or "incomplete"), so a future exception is visible rather than silent.
const ocrNumPredict = 2048

// Tiers. A tier selects the prompt, the sidecar fields written, and the cache namespace — the last
// matters because the SAME model in two tiers answers two different questions and must not share entries.
const (
	TierVision = "vision" // describer: FORMAT + CONTENT + VISUAL
	TierOCR    = "ocr"    // transcriber: literal text only, trimmed and gated
	TierTable  = "table"  // table-page transcriber: records + a compact Markdown table (table_vision.go)
)

// ocrPrompt is the register a transcription model is built for: one instruction, no output contract to
// obey. Asking an OCR model for a multi-section structured reply makes it echo the prompt verbatim
// (measured: 21 of 23 replies), which is a property of the contract, not of the model.
const ocrPrompt = "Transcribe this image completely and verbatim as plain text.\n" +
	"Copy every number, code, identifier and unit EXACTLY as printed — do not round, reformat, " +
	"summarise, or omit anything. Preserve the reading order and keep table rows on their own lines.\n" +
	"Output only the transcription."

// VisionConfig parameterises a describe pass.
type VisionConfig struct {
	Tier      string // TierVision (default) or TierOCR
	Watchdog  bool   // stream the reply and abandon it once the model starts repeating
	Model     string
	OllamaURL string
	MinBytes  int64         // skip images smaller than this (rules/icons/fills)
	Budget    int           // max NEW VLM calls this run; 0 = unlimited. Bounds cost, enables resume.
	Timeout   time.Duration // per-image call timeout (cold model load on the first call is slow)
}

// withDefaults fills unset fields so a zero-value config still runs sensibly.
func (c VisionConfig) withDefaults() VisionConfig {
	if c.Tier == "" {
		c.Tier = TierVision
	}
	if c.Model == "" {
		c.Model = defaultVisionModel
	}
	if c.OllamaURL == "" {
		c.OllamaURL = "http://localhost:11434"
	}
	if c.MinBytes == 0 {
		c.MinBytes = defaultMinImageBytes
	}
	if c.Timeout == 0 {
		c.Timeout = defaultVisionTimeout
	}
	return c
}

// visionMessage / visionRequest / visionResponse are the Ollama /api/chat payloads for a vision call.
type visionMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
}

type visionRequest struct {
	Model    string          `json:"model"`
	Messages []visionMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Think    bool            `json:"think"`   // MUST be false for reasoning VLMs (gemma4) or content is empty
	Options  map[string]any  `json:"options"` // num_ctx/num_predict — bound the KV cache (see describeImage)
}

type visionResponse struct {
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
	Model      string `json:"model"`       // the model the SERVER actually ran
	CreatedAt  string `json:"created_at"`  // RFC3339, microsecond precision
	Done       bool   `json:"done"`        // false => the generation did not complete
	DoneReason string `json:"done_reason"` // "stop" = finished; "length" = hit num_predict, TRUNCATED
}

// readStreamWatched consumes ollama's NDJSON stream, accumulating content and abandoning the response as
// soon as the model is clearly looping. Returns the assembled reply and whether it was cut short.
//
// Closing the body is what actually stops the generation: ollama cancels the request when the client
// disconnects. The partial content is KEPT — the model read the page correctly before it started
// repeating, so the prefix is the useful part and Detrim tidies whatever of the loop already arrived.
func readStreamWatched(body io.Reader) (visionResponse, bool, error) {
	var out visionResponse
	var sb strings.Builder
	dec := json.NewDecoder(body)
	checkedAt := 0
	for {
		var chunk visionResponse
		if err := dec.Decode(&chunk); err != nil {
			if err == io.EOF {
				break
			}
			// A truncated stream still carries everything received so far; surface it rather than
			// discarding a good prefix over a broken tail.
			if sb.Len() > 0 {
				break
			}
			return out, false, err
		}
		if chunk.Model != "" {
			out.Model = chunk.Model
		}
		if chunk.CreatedAt != "" {
			out.CreatedAt = chunk.CreatedAt
		}
		if chunk.DoneReason != "" {
			out.DoneReason = chunk.DoneReason
		}
		out.Done = out.Done || chunk.Done
		sb.WriteString(chunk.Message.Content)
		if chunk.Done {
			break
		}
		// Re-checking on every token would dominate the cost of streaming; every few hundred chars is
		// frequent enough to stop a loop early and cheap enough to be free.
		if sb.Len()-checkedAt >= watchdogCheckEvery {
			checkedAt = sb.Len()
			if looksLooping(sb.String()) {
				out.Message.Content = sb.String()
				return out, true, nil
			}
		}
	}
	out.Message.Content = sb.String()
	return out, false, nil
}

// watchdogCheckEvery is how much new text accumulates between loop checks.
const watchdogCheckEvery = 400

// numPredictFor selects the output budget for a tier.
func numPredictFor(tier string) int {
	if tier == TierOCR {
		return ocrNumPredict
	}
	return visionNumPredict
}

// visionResult is one description plus the provenance ollama reports alongside it. DoneReason is the
// reason this is a struct rather than a string: truncation has been the single most persistent failure
// mode across the vision work (runaway SVG, a transcription cut mid-row, a nameplate ending "AC 100-2"),
// and every one of them was diagnosed by hand when the server was reporting it directly all along.
type visionResult struct {
	Text       string
	Model      string
	CreatedAt  string
	DoneReason string
}

// describeImage sends one image (+ its optional caption as soft context) to the vision model and returns
// the description with its provenance. It owns the TIER decision — which prompt, and how large an output
// budget — and delegates the transport to visionChat. Contract, so the caller can distinguish outcomes:
//   - (result with Text, nil)              — a real description;
//   - (result with nonTechnicalSentinel)   — the model classified the image as decorative/empty;
//   - (result with empty Text, nil)        — the model returned EMPTY content: the broken-vision
//     signature. NOT an error type (the HTTP call succeeded) but the caller treats it as a hard failure
//     and never caches it, so a model swap fixes it on re-run;
//   - (zero result, err)                   — a transport/timeout/decode failure (transient).
func describeImage(imgBytes []byte, caption string, cfg VisionConfig) (visionResult, error) {
	cfg = cfg.withDefaults()
	content := visionPrompt
	if cfg.Tier == TierOCR {
		content = ocrPrompt
	}
	// The OCR tier gets NO page context. The caption exists to situate a DESCRIBER; a transcriber is meant
	// to read only what is in the image, and measured on the corpus it echoed the context back instead —
	// 361 of 3,239 stored transcriptions (11.1%) began with the prompt's own "Nearby page text" framing.
	if cap := strings.TrimSpace(caption); cap != "" && cfg.Tier != TierOCR {
		if len(cap) > 400 {
			cap = cap[:400]
		}
		content += "\n\nNearby page text (context, may be noisy): " + cap
	}
	// Bound the KV cache. Left unset, Ollama loads gemma4 at its 262K-token default context, which
	// balloons the resident runner to ~40GB (~20GB weights + ~20GB KV cache). 8K still holds the whole
	// call — image (~1K) + prompt (~0.4K) + a full-page transcription — so the ~32x KV cut survives the
	// larger per-tier output budget.
	return visionChat(content, imgBytes, map[string]any{
		"num_ctx": 8192, "num_predict": numPredictFor(cfg.Tier),
	}, cfg)
}

// visionChat is the shared single-image Ollama /api/chat core for every vision pass — image description,
// literal OCR, and table-page transcription. It sends one prompt + one image and returns the trimmed
// content with the provenance ollama reports alongside it. Contract:
//   - (result with Text, nil)       — content;
//   - (result with empty Text, nil) — HTTP 200 but EMPTY content (the broken-vision signature; the caller
//     must not cache it);
//   - (zero result, err)            — empty image, or a transport/HTTP/decode failure (transient).
//
// think:false is mandatory (reasoning VLMs emit a thinking trace with empty content otherwise); opts
// bounds num_ctx/num_predict so the KV cache stays small.
//
// STREAMING IS CONDITIONAL, not a mode: the request streams only when the watchdog is armed, because the
// watchdog is the sole reason to read a reply incrementally. Every other pass gets the simpler single
// decode, which is what it had before.
func visionChat(prompt string, imgBytes []byte, opts map[string]any, cfg VisionConfig) (visionResult, error) {
	cfg = cfg.withDefaults()
	if len(imgBytes) == 0 {
		return visionResult{}, fmt.Errorf("empty image bytes")
	}
	reqBody, err := json.Marshal(visionRequest{
		Model:   cfg.Model,
		Stream:  cfg.Watchdog, // streaming is only needed so the reply can be watched as it arrives
		Think:   false,
		Options: opts,
		Messages: []visionMessage{{
			Role:    "user",
			Content: prompt,
			Images:  []string{base64.StdEncoding.EncodeToString(imgBytes)},
		}},
	})
	if err != nil {
		return visionResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(cfg.OllamaURL, "/")+"/api/chat", bytes.NewReader(reqBody))
	if err != nil {
		return visionResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return visionResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return visionResult{}, fmt.Errorf("vision model %q returned HTTP %d", cfg.Model, resp.StatusCode)
	}
	var vr visionResponse
	if cfg.Watchdog {
		var aborted bool
		vr, aborted, err = readStreamWatched(resp.Body)
		if err != nil {
			return visionResult{}, err
		}
		if aborted {
			vr.DoneReason = doneReasonLoopAborted
		}
	} else if err := json.NewDecoder(resp.Body).Decode(&vr); err != nil {
		return visionResult{}, err
	}
	model := vr.Model
	if model == "" {
		model = cfg.Model // older ollama builds may omit it; never leave provenance blank
	}
	// TRUNCATION IS REPORTED TWO DIFFERENT WAYS, and relying on either alone misses real cases.
	// A well-behaved model returns done=true with done_reason "stop" or "length". An unstable one can
	// return an INCOMPLETE ENVELOPE instead — measured: glm-ocr on a dense page at num_predict=4096 comes
	// back with only {created_at, done, message, model}, done=false and NO done_reason, while the same
	// model at num_predict=24 reports done_reason="length" normally. So an absent done_reason with
	// done=false is normalised to "incomplete" rather than silently read as success.
	reason := vr.DoneReason
	if reason == "" && !vr.Done {
		reason = doneReasonIncomplete
	}
	return visionResult{
		Text:       strings.TrimSpace(vr.Message.Content),
		Model:      model,
		CreatedAt:  vr.CreatedAt,
		DoneReason: reason,
	}, nil
}

// visionCache maps a content hash to its description (including the NON-TECHNICAL sentinel). It persists
// to <dir>/.vision_cache.json so a describe pass is dedup'd (same image → one call) and resumable (a
// crashed multi-hour run continues). Empty replies are deliberately NEVER cached, so fixing the model and
// re-running retries them.
type visionCache struct {
	path        string
	m           map[string]visionResult
	tier, model string // the tier+model this run is caching under
}

// cacheKey scopes an entry to the model that produced it. WITHOUT THIS the pass is silently wrong:
// the key was the image hash ALONE, so running -describe with a second model served the FIRST model's
// reply and reported "cached" without ever calling the second. Measured: a glm-ocr prompt-echo was
// stored as if it were a gemma4 description, and it superficially reads like one.
func cacheKey(tier, model, hash string) string { return tier + "\x00" + model + "\x00" + hash }

// loadNamedCache loads a tier+model-scoped result cache from dir/name. The describe pass and the
// table-transcribe pass each own a FILE (visionCacheName / tableCacheName) and a TIER, so neither can read
// the other's entries even for the same image hash. A corrupt file degrades to empty (the work is redone),
// never fatal.
func loadNamedCache(dir, name, tier, model string) *visionCache {
	c := &visionCache{path: filepath.Join(dir, name), m: map[string]visionResult{},
		tier: tier, model: model}
	if data, err := os.ReadFile(c.path); err == nil {
		_ = json.Unmarshal(data, &c.m)
	}
	return c
}

// loadVisionCache is the DESCRIBE pass's cache, and the only one carrying the legacy migration below —
// the table pass's file is new and has no flat-string ancestor to migrate.
func loadVisionCache(dir, tier, model string) *visionCache {
	c := &visionCache{path: filepath.Join(dir, visionCacheName), m: map[string]visionResult{},
		tier: tier, model: model}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return c
	}
	if err := json.Unmarshal(data, &c.m); err == nil {
		return c
	}
	// LEGACY MIGRATION: the old cache was a flat hash -> description string. Re-keying it blindly would
	// invalidate every entry and force a full corpus re-describe (~37 h). Those entries were produced by
	// the default vision model, so they are migrated under defaultVisionModel rather than discarded — an
	// ASSUMPTION, recorded as such: the migrated entries carry no timestamp or done_reason, which is what
	// marks them as legacy rather than freshly attributed.
	// RESET FIRST. Go's json decoder records a type error but KEEPS DECODING, so the failed attempt above
	// leaves c.m populated with every legacy key mapped to a zero-value result. Migrating on top of that
	// residue leaves both key formats in the file — measured: 2,666 junk entries alongside 2,666 real
	// ones, doubling the cache. The stale flat keys are never read (get uses the tier key), but they are
	// dead weight and they make the entry count lie about how much is cached.
	c.m = map[string]visionResult{}
	var flat map[string]string
	if err := json.Unmarshal(data, &flat); err != nil {
		return c // corrupt cache degrades to empty (re-describes), never fatal
	}
	for hash, desc := range flat {
		c.m[cacheKey(TierVision, defaultVisionModel, hash)] = visionResult{Text: desc, Model: defaultVisionModel}
	}
	if len(flat) > 0 {
		fmt.Fprintf(os.Stderr, "  note: migrated %d legacy cache entries to model %q (no timestamp recorded)\n",
			len(flat), defaultVisionModel)
	}
	return c
}

func (c *visionCache) get(hash string) (visionResult, bool) {
	v, ok := c.m[cacheKey(c.tier, c.model, hash)]
	return v, ok
}

// put records a result and flushes immediately, so a crash after any single VLM call loses nothing.
func (c *visionCache) put(hash string, res visionResult) error {
	c.m[cacheKey(c.tier, c.model, hash)] = res
	data, err := json.Marshal(c.m)
	if err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0644)
}

// DescribeStats is the content-free report of a describe pass (counts only, no descriptions).
type DescribeStats struct {
	Docs          int  `json:"docs"`
	Images        int  `json:"images"`         // total image records seen
	Described     int  `json:"described"`      // got a real description this run OR from cache
	Cached        int  `json:"cached"`         // served from cache (subset of Described + NonTechnical)
	SkippedTiny   int  `json:"skipped_tiny"`   // below MinBytes
	SkippedFormat int  `json:"skipped_format"` // undecodable format (.ccitt/.jb2*/.emf/.params) — not sent
	SkippedNoFile int  `json:"skipped_nofile"` // asset file missing/unreadable
	NonTechnical  int  `json:"non_technical"`  // model classified as decorative/empty
	OCRRejected   int  `json:"ocr_rejected"`   // OCR tier: empty / prompt-echo / loop — refused, not stored
	Truncated     int  `json:"truncated"`      // done_reason=="length": the reply hit num_predict mid-output
	EmptyReplies  int  `json:"empty_replies"`  // broken-vision signature: succeeded but empty content
	Errors        int  `json:"errors"`         // transport/timeout failures
	BudgetHit     bool `json:"budget_hit"`     // stopped issuing new calls at the budget cap
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RunDescribePass describes every qualifying image across the sidecar JSONs under dir, writing the
// descriptions back onto each sidecar and regenerating its .md. Deduped, size-filtered, budget-bounded,
// resumable, and fail-loud (see package doc). Returns a non-nil error when the vision model produced
// ONLY empty replies (attempted calls but described nothing and classified nothing) — the precise
// signature of a non-vision model — so a misconfigured run exits non-zero instead of silently no-op'ing.
func RunDescribePass(dir string, cfg VisionConfig) (DescribeStats, error) {
	cfg = cfg.withDefaults()
	var stats DescribeStats
	cache := loadVisionCache(dir, cfg.Tier, cfg.Model)

	sidecars, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return stats, err
	}
	slices.Sort(sidecars)
	newCalls := 0
	for _, sc := range sidecars {
		base := filepath.Base(sc)
		if strings.HasPrefix(base, ".") || base == "benchmark_report.json" {
			continue // skip the cache itself and machine reports
		}
		data, err := os.ReadFile(sc)
		if err != nil {
			continue
		}
		var doc Document
		if err := json.Unmarshal(data, &doc); err != nil {
			continue // a non-Document JSON (e.g. a report) is not a sidecar
		}
		if len(doc.Images) == 0 {
			continue
		}
		stats.Docs++
		changed := false
		for i := range doc.Images {
			img := &doc.Images[i]
			stats.Images++
			assetPath := filepath.Join(dir, "assets", filepath.Base(img.AssetPath))
			if !decodableImageExt[strings.ToLower(filepath.Ext(assetPath))] {
				stats.SkippedFormat++ // undecodable (CCITT/JBIG2/EMF/.params) — never sent to the model
				continue
			}
			imgBytes, err := os.ReadFile(assetPath)
			if err != nil {
				stats.SkippedNoFile++
				continue
			}
			if int64(len(imgBytes)) < cfg.MinBytes {
				stats.SkippedTiny++
				continue
			}
			h := hashBytes(imgBytes)
			if cached, ok := cache.get(h); ok {
				stats.Cached++
				changed = applyResult(img, cached, cfg.Tier, &stats) || changed
				continue
			}
			if cfg.Budget > 0 && newCalls >= cfg.Budget {
				stats.BudgetHit = true
				continue
			}
			desc, err := describeImage(imgBytes, img.Caption, cfg)
			newCalls++
			if err != nil {
				stats.Errors++
				fmt.Fprintf(os.Stderr, "  vision ERROR (%s): %v\n", filepath.Base(assetPath), err)
				continue
			}
			if desc.Text == "" {
				// Broken-vision signature: a successful call with empty content. Do NOT cache — a model
				// swap must be able to retry. Loud, per the fail-loud post-condition.
				stats.EmptyReplies++
				fmt.Fprintf(os.Stderr, "  vision EMPTY reply (%s) — is %q vision-capable?\n",
					filepath.Base(assetPath), cfg.Model)
				continue
			}
			if err := cache.put(h, desc); err != nil {
				return stats, fmt.Errorf("persist vision cache: %w", err)
			}
			changed = applyResult(img, desc, cfg.Tier, &stats) || changed
		}
		if changed {
			if err := rewriteSidecar(dir, sc, &doc); err != nil {
				return stats, err
			}
		}
	}
	if stats.OCRRejected > 0 {
		fmt.Fprintf(os.Stderr, "  note: %d OCR replies rejected as degenerate (empty/echo/loop) — not stored\n",
			stats.OCRRejected)
	}
	if stats.Truncated > 0 {
		// Visible, not silent: ollama told us these replies hit num_predict mid-output. Truncation has
		// been the most persistent failure mode in this pipeline and was previously only ever detected
		// by hand, after the fact.
		fmt.Fprintf(os.Stderr, "  note: %d/%d replies were CUT OFF (done_reason=length, or an incomplete envelope) — raise num_predict or expect cut content\n",
			stats.Truncated, stats.Described)
	}
	if stats.SkippedFormat > 0 {
		// Visible, not silent: these are real images (mostly CCITT scans) the corpus still lacks a
		// describable form of. Recovering them needs a transcode at extraction (tracked follow-up).
		fmt.Fprintf(os.Stderr, "  note: skipped %d undecodable-format assets (CCITT/JBIG2/EMF/.params) — not described\n",
			stats.SkippedFormat)
	}
	// Fail-loud post-condition: if the model was called but never produced a usable result (no real
	// descriptions AND no NON-TECHNICAL classifications) yet returned empty content, it is not a vision
	// model. Surface it so the run exits non-zero.
	if stats.EmptyReplies > 0 && stats.Described == 0 && stats.NonTechnical == 0 {
		return stats, fmt.Errorf("vision model %q returned only empty content (%d images) — not vision-capable? set --vision-model",
			cfg.Model, stats.EmptyReplies)
	}
	return stats, nil
}

// applyResult writes a model result onto the image record for its TIER and updates counts. The
// NON-TECHNICAL sentinel clears that tier's fields (a decorative image carries no corpus text) but still
// counts as handled. Returns whether the record changed.
//
// The OCR tier is GATED: a transcription that is empty, a prompt echo, or a decoder loop must never be
// stored. Measured on pictorial assets, 16 of 20 OCR replies are exactly that — and storing one would
// either bury a real description under garbage or, if it replaced one, make the figure vanish from
// retrieval entirely because an undescribed image is not a retrievable unit.
func applyResult(img *ExtractedImage, res visionResult, tier string, stats *DescribeStats) bool {
	if tier == TierOCR {
		return applyOCR(img, res, stats)
	}
	if res.Text == nonTechnicalSentinel {
		stats.NonTechnical++
		if img.OllamaAnalysis == "" {
			return false
		}
		img.OllamaAnalysis, img.VisionModel, img.VisionAt, img.VisionDoneReason = "", "", "", ""
		return true
	}
	stats.Described++
	if isCutOff(res.DoneReason) {
		stats.Truncated++
	}
	if img.OllamaAnalysis == res.Text && img.VisionModel == res.Model &&
		img.VisionAt == res.CreatedAt && img.VisionDoneReason == res.DoneReason {
		return false
	}
	img.OllamaAnalysis = res.Text
	img.VisionModel, img.VisionAt, img.VisionDoneReason = res.Model, res.CreatedAt, res.DoneReason
	return true
}

// isCutOff reports whether a reply was cut short, by either signal.
func isCutOff(doneReason string) bool {
	return doneReason == doneReasonLength || doneReason == doneReasonIncomplete
}

// applyOCR trims the degenerate tail, rejects what is left if it is loop or filler, and writes the
// surviving transcription to the OCR fields only — OllamaAnalysis is never touched.
// promptLeakStems are distinctive fragments of OUR OWN prompt that a transcriber sometimes emits as if
// they were page content. They must never reach the corpus: they are not in the image, and a search would
// be answered with our instructions instead of the manual's text.
//
// STEMS, NOT WHOLE PHRASES. The model PARAPHRASES the instruction rather than quoting it — measured, the
// stored leaks included "Transcribe this image completely and verbatim: Step 2 – Tips for…" and
// "…and verbatim as printed — do not round, reformat, summarise or omit anything", neither of which
// matches the prompt exactly. Matching a short distinctive stem catches the family; matching the full
// sentence caught almost none of it. No Acme manual contains these phrases, so the risk of a false
// strip is negligible, and only the leaked SENTENCE is removed, never the whole line.
var promptLeakStems = []string{
	"transcribe this image",
	"nearby page text",
	"output only the transcription",
	"do not round, reformat",
}

// sentenceEnd finds where a leaked sentence stops, so real page text that follows on the same line is
// kept. Measured: 279 of 361 leaked records carried genuine content after the leak.
func sentenceEnd(s string) int {
	best := -1
	for _, mark := range []string{". ", "— ", "– ", ": ", ".\t"} {
		if i := strings.Index(s, mark); i >= 0 && (best < 0 || i < best) {
			best = i + len(mark)
		}
	}
	return best
}

// stripPromptLeak removes our own prompt's wording from a reply, keeping the real transcription around it.
// Applied to CACHED replies too, so existing records are cleaned without re-calling any model.
func stripPromptLeak(text string) string {
	out := make([]string, 0, 16)
	for _, line := range strings.Split(text, "\n") {
		cleaned := line
		for _, stem := range promptLeakStems {
			idx := strings.Index(strings.ToLower(cleaned), stem)
			if idx < 0 {
				continue
			}
			before := cleaned[:idx]
			rest := cleaned[idx:]
			after := ""
			if e := sentenceEnd(rest); e >= 0 {
				after = rest[e:]
			}
			cleaned = strings.TrimSpace(before + " " + after)
		}
		if strings.TrimSpace(cleaned) != "" || strings.TrimSpace(line) == "" {
			out = append(out, cleaned)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func applyOCR(img *ExtractedImage, res visionResult, stats *DescribeStats) bool {
	text := Detrim(stripPromptLeak(res.Text))
	if text == nonTechnicalSentinel || IsDegenerate(stripPromptLeak(res.Text)) {
		stats.OCRRejected++
		if img.OcrText == "" {
			return false
		}
		img.OcrText, img.OcrModel, img.OcrAt, img.OcrDoneReason = "", "", "", ""
		return true
	}
	stats.Described++
	if isCutOff(res.DoneReason) {
		stats.Truncated++
	}
	if img.OcrText == text && img.OcrModel == res.Model &&
		img.OcrAt == res.CreatedAt && img.OcrDoneReason == res.DoneReason {
		return false
	}
	img.OcrText = text
	img.OcrModel, img.OcrAt, img.OcrDoneReason = res.Model, res.CreatedAt, res.DoneReason
	return true
}

// rewriteSidecar writes the updated image descriptions back to BOTH the sidecar JSON (via ToDict, the
// canonical shape ingest reads) and the regenerated .md, keeping the two in lockstep.
func rewriteSidecar(dir, sidecarPath string, doc *Document) error {
	jsonBytes, err := json.MarshalIndent(doc.ToDict(), "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(sidecarPath, jsonBytes, 0644); err != nil {
		return err
	}
	mdPath := strings.TrimSuffix(sidecarPath, ".json") + ".md"
	return os.WriteFile(mdPath, []byte(doc.ToMarkdown()), 0644)
}

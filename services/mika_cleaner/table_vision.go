// Table/figure PAGE transcription: turn a rendered PDF page that carries a TABLE into a retrieval-friendly
// representation, not a positional grid.
//
// BUSINESS PURPOSE: spike_27 proved that a raw Markdown grid does not retrieve (a cell's meaning is
// positional — chunking orphans it from its headers, and similarity search cannot do "the row where wells=8").
// The retrieval-friendly form is PER-ENTITY RECORDS, each self-describing (item type + name + labelled
// attributes), which survive chunking and match natural queries. This pass renders a table/figure page and
// asks the vision model for: (1) records for retrieval, (2) a COMPACT table for the right-panel Canvas
// display, (3) figures in a separate section. All grounded in the source page; nothing invented.
//
// CRITICALITY: MED — feeds the RAG index and the Canvas; a wrong value would mislead, so the model transcribes
// verbatim and the output is post-processed (fences/chatter stripped), never reformatted.
// DEPENDS ON: visionChat (vision.go, the shared Ollama /api/chat client). Consumed by the PDF cleaning path,
// which injects the result as a Document Section (→ "## Content & Text Body").
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// tableRecordsPrompt asks for the spike_27 three-part representation. Wide comparison matrices become
// per-item records (retrieval) PLUS a compact table (Canvas); narrow tables stay tables; figures are
// separated so they never bloat a data table (bloat is what fragmented the table across chunks in spike_27).
const tableRecordsPrompt = "You are transcribing a scanned document page for a Field Service Engineer's " +
	"search index. Output GitHub-flavored Markdown, faithful to the page, with EXACT values (numbers, dates, " +
	"catalog numbers, versions) — never summarize or invent.\n" +
	"REPRESENTATION RULES:\n" +
	"- If a table COMPARES multiple items across many attributes (a wide comparison matrix, e.g. one column " +
	"per product), output BOTH: first a one-sentence summary naming the table subject, the ITEM TYPE, and " +
	"every item name; then one section PER ITEM with heading '### <ITEM TYPE> <item name>' (infer the type " +
	"from the table subject) followed by 'Attribute: value' bullets covering every attribute; then a compact " +
	"Markdown table of the same data under a '### Table' heading for display. Each record must be " +
	"self-contained.\n" +
	"- If a table is narrow (2-4 columns), output it as a Markdown table.\n" +
	"- Put any figure/photo/diagram descriptions in a separate '## Figures' section, never inside a table or " +
	"record.\n" +
	"Output only Markdown."

var (
	// visionFenceLine matches a lone code-fence line (``` or ```markdown) the model sometimes wraps output in.
	visionFenceLine = regexp.MustCompile("(?m)^\\s*```(?:markdown|md)?\\s*$")
	// visionChatterLine matches a leading conversational preamble that refers to the ACT of transcribing
	// ("I'll transcribe…", "Here's the markdown:") — NOT content. It deliberately does NOT match a summary
	// sentence like "This table compares 14 processing assemblies…", which is the retrieval context we keep.
	visionChatterLine = regexp.MustCompile(`(?i)^(I'?ll transcribe|I will transcribe|Here'?s the (transcription|markdown|table|content)|Here is the (transcription|markdown|table|content)|Sure[,.:]|Certainly[,.:]|Okay[,.:]|Below is the)`)
)

// cleanVisionMarkdown strips the code-fence wrapper and any leading conversational chatter the VLM adds,
// keeping the transcription from the first real Markdown line (heading, table, list, or prose). Pure +
// deterministic — the cells themselves are never touched.
func cleanVisionMarkdown(raw string) string {
	t := visionFenceLine.ReplaceAllString(strings.TrimSpace(raw), "")
	lines := strings.Split(t, "\n")
	start := 0
	for i, l := range lines {
		ls := strings.TrimSpace(l)
		if ls == "" {
			start = i + 1
			continue
		}
		if visionChatterLine.MatchString(ls) {
			start = i + 1
			continue
		}
		break
	}
	return strings.TrimSpace(strings.Join(lines[start:], "\n"))
}

// transcribeTablePage renders-page bytes → the records+table Markdown, post-processed. Returns:
//   - (result with Text, nil)       — a usable transcription;
//   - (result with empty Text, nil) — the model returned empty content (broken-vision signature; the
//     caller must not cache it);
//   - (zero result, err)            — empty image or a transport/HTTP failure.
//
// The provenance ollama reports (model, created_at, done_reason) rides along, so a transcription cut off
// mid-table is visible as done_reason "length" rather than having to be spotted by eye.
//
// num_predict is larger than the describe pass (3072) because a full records+table page is long.
func transcribeTablePage(imgBytes []byte, cfg VisionConfig) (visionResult, error) {
	res, err := visionChat(tableRecordsPrompt, imgBytes, map[string]any{"num_ctx": 8192, "num_predict": 3072}, cfg)
	if err != nil {
		return visionResult{}, err
	}
	res.Text = cleanVisionMarkdown(res.Text)
	return res, nil
}

const (
	tableCacheName   = ".table_transcribe_cache.json"
	defaultRenderDPI = 150
	// defaultTableModel is the validated table/figure page transcriber (spike_27 audit): the 35B MoE is
	// both faster and more accurate than the 9B, and is already the live answer model.
	defaultTableModel = "ornith-1.5:35b"
	// tablePageMarker prefixes each injected transcription Section so a re-run REPLACES it (idempotent),
	// never appends a duplicate. It is an HTML comment, so it is invisible in rendered Markdown.
	tablePageMarker = "<!-- vision-table page:"
)

// pageRenderer renders one 1-based PDF page to PNG bytes. A package var so tests can stub it — pdftoppm and a
// real PDF are integration-only.
var pageRenderer = renderPDFPage

// renderPDFPage renders one page of a PDF to PNG bytes via poppler's pdftoppm, bounded by timeout. The page
// image (not the extracted sub-images) is what the VLM transcribes.
func renderPDFPage(pdfPath string, page int, timeout time.Duration) ([]byte, error) {
	bin, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, fmt.Errorf("pdftoppm (poppler) not installed")
	}
	safe, err := safeExecPath(pdfPath)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "vtp")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	prefix := filepath.Join(tmp, "p")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ps := fmt.Sprintf("%d", page)
	if err := exec.CommandContext(ctx, bin, "-png", "-r", fmt.Sprintf("%d", defaultRenderDPI),
		"-f", ps, "-l", ps, safe, prefix).Run(); err != nil {
		return nil, fmt.Errorf("pdftoppm page %d: %w", page, err)
	}
	matches, _ := filepath.Glob(prefix + "*")
	if len(matches) == 0 {
		return nil, fmt.Errorf("pdftoppm produced no output for page %d", page)
	}
	return os.ReadFile(matches[0])
}

// triggerPages returns the sorted, unique 1-based pages that carry content images — the first-slice router
// (figure/mixed pages). NOTE: a pure-text table page with NO images is not detected yet (a text-layout table
// detector is the tracked follow-up), so such pages are skipped.
func triggerPages(doc *Document) []int {
	seen := map[int]bool{}
	var pages []int
	for _, img := range doc.Images {
		if img.Page >= 1 && !seen[img.Page] {
			seen[img.Page] = true
			pages = append(pages, img.Page)
		}
	}
	slices.Sort(pages)
	return pages
}

// injectTranscriptions returns sections with any prior vision-table sections removed (idempotent, by marker)
// and the current ones appended in page order — so re-running the pass never duplicates them.
func injectTranscriptions(sections []string, byPage map[int]string) []string {
	var kept []string
	for _, s := range sections {
		if !strings.HasPrefix(strings.TrimSpace(s), tablePageMarker) {
			kept = append(kept, s)
		}
	}
	pages := make([]int, 0, len(byPage))
	for p := range byPage {
		pages = append(pages, p)
	}
	slices.Sort(pages)
	for _, p := range pages {
		kept = append(kept, fmt.Sprintf("%s%d -->\n\n%s", tablePageMarker, p, byPage[p]))
	}
	return kept
}

// TableTranscribeStats is the content-free report of a table-transcribe pass (counts only).
type TableTranscribeStats struct {
	Docs         int  `json:"docs"`
	Pages        int  `json:"pages"`         // trigger-pages considered
	Transcribed  int  `json:"transcribed"`   // got a real transcription this run
	Cached       int  `json:"cached"`        // served from the resume cache
	EmptyReplies int  `json:"empty_replies"` // broken-vision signature: succeeded but empty content
	Errors       int  `json:"errors"`        // render or transport failures
	BudgetHit    bool `json:"budget_hit"`
}

// RunTableTranscribePass renders each PDF sidecar's trigger-pages, transcribes them to the records+table
// representation, and injects the result as Document Sections (→ "## Content & Text Body"), rewriting the
// sidecar + .md. Deduped/resumable (source|page|model cache), budget-bounded, and FAIL-LOUD: if the model
// only ever returns empty content, the pass errors (the not-a-vision-model guard, same as RunDescribePass).
//
// BUSINESS PURPOSE: make a table/figure PDF page retrievable as self-describing records + a Canvas table.
// CRITICALITY: MED. DEPENDS ON: transcribeTablePage, pageRenderer (pdftoppm), rewriteSidecar, loadNamedCache.
func RunTableTranscribePass(dir string, cfg VisionConfig) (TableTranscribeStats, error) {
	cfg = cfg.withDefaults()
	var stats TableTranscribeStats
	cache := loadNamedCache(dir, tableCacheName, TierTable, cfg.Model)
	sidecars, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return stats, err
	}
	slices.Sort(sidecars)
	newCalls := 0
	for _, sc := range sidecars {
		base := filepath.Base(sc)
		if strings.HasPrefix(base, ".") || base == "benchmark_report.json" {
			continue
		}
		data, err := os.ReadFile(sc)
		if err != nil {
			continue
		}
		var doc Document
		if err := json.Unmarshal(data, &doc); err != nil {
			continue // not a Document sidecar (e.g. a report)
		}
		if !strings.EqualFold(doc.DocType, "pdf") || strings.TrimSpace(doc.SourcePath) == "" {
			continue
		}
		pages := triggerPages(&doc)
		if len(pages) == 0 {
			continue
		}
		stats.Docs++
		byPage := map[int]string{}
		for _, pg := range pages {
			stats.Pages++
			// The model is NOT in this key any more: loadNamedCache scopes every entry by tier+model
			// (cacheKey), so folding it in here a second time would only make the key longer.
			key := hashBytes([]byte(fmt.Sprintf("%s|%d", doc.SourcePath, pg)))
			if cached, ok := cache.get(key); ok {
				stats.Cached++
				byPage[pg] = cached.Text
				continue
			}
			if cfg.Budget > 0 && newCalls >= cfg.Budget {
				stats.BudgetHit = true
				continue
			}
			imgBytes, err := pageRenderer(doc.SourcePath, pg, cfg.Timeout)
			if err != nil {
				stats.Errors++
				fmt.Fprintf(os.Stderr, "  render ERROR (%s p%d): %v\n", base, pg, err)
				continue
			}
			res, err := transcribeTablePage(imgBytes, cfg)
			newCalls++
			if err != nil {
				stats.Errors++
				fmt.Fprintf(os.Stderr, "  transcribe ERROR (%s p%d): %v\n", base, pg, err)
				continue
			}
			md := res.Text
			if md == "" {
				// Broken-vision signature (see RunDescribePass): never cache — a model swap must retry.
				stats.EmptyReplies++
				fmt.Fprintf(os.Stderr, "  transcribe EMPTY (%s p%d) — is %q vision-capable?\n", base, pg, cfg.Model)
				continue
			}
			if isCutOff(res.DoneReason) {
				// Surfaced, not swallowed: a page transcribed up to the token ceiling is a partial table,
				// and the describe pass learned the hard way that truncation is invisible unless it is
				// printed. The partial IS kept — half a register beats none — but the run says so.
				fmt.Fprintf(os.Stderr, "  transcribe TRUNCATED (%s p%d, done_reason=%q) — raise -table num_predict\n",
					base, pg, res.DoneReason)
			}
			if err := cache.put(key, res); err != nil {
				return stats, fmt.Errorf("persist table cache: %w", err)
			}
			byPage[pg] = md
			stats.Transcribed++
		}
		if len(byPage) == 0 {
			continue
		}
		doc.Sections = injectTranscriptions(doc.Sections, byPage)
		if err := rewriteSidecar(dir, sc, &doc); err != nil {
			return stats, err
		}
	}
	if stats.EmptyReplies > 0 && stats.Transcribed == 0 && stats.Cached == 0 {
		return stats, fmt.Errorf("table transcribe: model %q returned only empty content (%d pages) — not vision-capable? set --vision-model",
			cfg.Model, stats.EmptyReplies)
	}
	return stats, nil
}

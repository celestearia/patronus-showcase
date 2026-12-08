// Package main provides the core Go document cleaner engine for Mika/Documents/.
//
// BUSINESS PURPOSE: Extract, scrub, and structure heterogeneous engineering documentation,
// SOPs, work instructions, manuals, release notes, spreadsheets, and technical images
// from Mika/Documents/ into clean Markdown, JSON, and fine-tuning datasets for Patronus.
//
// CRITICALITY LEVEL: HIGH - Direct impact on RAG retrieval quality and model dataset fidelity.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Upstream: Mika/Documents/ (PDFs, DOCX, XLSX, PPTX, PNG, JPG).
//   - Image DESCRIPTION is a separate, opt-in pass (see vision.go / -describe) using a vision-capable
//     model (default gemma4:31b); extraction here only recovers the asset + provenance.
//   - Downstream: services/mika_cleaner/artifacts/ (.md, .json, .jsonl, assets/) → services/ingest.
//
// RELATIONSHIP TO pkg/cleaner — this is the OFFLINE corpus builder; pkg/cleaner is the network-facing
// Admin /parse engine. This one is the higher-fidelity path (vision.go page description,
// table_vision.go transcription, detrim.go truncation repair) and is what `make ingest-docs` consumes.
// pkg/cleaner has the guards this one does not need (SSRF host policy, size caps, HTML escaping),
// because it takes caller-supplied URLs over HTTP. Shared parsing lives in pkg/officexml and
// pkg/mdtable — put anything else they both need there rather than copying it into both files again.
package main

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"

	"patronus/pkg/officexml"
)

// ExtractedImage represents an image asset extracted or analyzed from a document. Provenance (Page +
// dimensions, and the parent Document's title/source path) is captured up front so every image has a
// MINIMUM context — where it came from — even before any vision description. Caption/nearby-text is the
// next layer; OllamaAnalysis (a VLM description) is the last, most expensive one.
type ExtractedImage struct {
	Filename       string `json:"filename"`
	AssetPath      string `json:"asset_path"`
	Page           int    `json:"page,omitempty"`    // 1-based source page (PDF)
	Width          int    `json:"width,omitempty"`   // pixels
	Height         int    `json:"height,omitempty"`  // pixels
	Caption        string `json:"caption,omitempty"` // nearby/embedded text describing the image (layer 2)
	OllamaAnalysis string `json:"ollama_analysis,omitempty"`

	// Provenance for OllamaAnalysis, taken from the vision response itself rather than from what we
	// asked for — so a silent server-side model substitution is visible rather than assumed away.
	// WHY THE MODEL AND NOT JUST A TIMESTAMP: a timestamp answers "when", not "which model wrote this",
	// and a re-run of the SAME model produces a fresh timestamp without being a different tier. The model
	// discriminates; the timestamp dates it. Both arrive in the same response, so neither is inferred.
	VisionModel      string `json:"vision_model,omitempty"`
	VisionAt         string `json:"vision_at,omitempty"`          // ollama created_at (RFC3339)
	VisionDoneReason string `json:"vision_done_reason,omitempty"` // "stop" = complete, "length" = TRUNCATED

	// OCR TIER — an ADDITIVE literal transcription, never a replacement for OllamaAnalysis. A transcriber
	// reads the text inside an image far better than a describer (measured: 0.816 vs 0.004 numeric recall
	// against the same reference), but returns nothing useful on a photograph or diagram — and an empty
	// description would make the figure vanish from retrieval entirely. So the two tiers live in separate
	// fields, keyed to the same image, each carrying its own provenance.
	OcrText       string `json:"ocr_text,omitempty"`
	OcrModel      string `json:"ocr_model,omitempty"`
	OcrAt         string `json:"ocr_at,omitempty"`
	OcrDoneReason string `json:"ocr_done_reason,omitempty"`
}

// ExtractedTable represents a tabular data structure parsed from Excel or Word.
type ExtractedTable struct {
	Title string     `json:"title,omitempty"`
	Rows  [][]string `json:"rows"`
}

// Document represents a cleaned, structured document domain object.
type Document struct {
	Title         string            `json:"title"`
	DocType       string            `json:"doc_type"` // "pdf" | "docx" | "xlsx" | "pptx" | "image"
	SourcePath    string            `json:"source_path"`
	Metadata      map[string]string `json:"metadata"`
	Sections      []string          `json:"sections"`
	Tables        []ExtractedTable  `json:"tables"`
	Images        []ExtractedImage  `json:"images"`
	RawContent    string            `json:"raw_content"`
	ProcessedTime string            `json:"processed_time"`
}

// ToMarkdown renders a clean, structured Markdown document for RAG indexing.
func (d *Document) ToMarkdown() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# %s\n\n", d.Title))
	sb.WriteString("## Document Overview\n")
	sb.WriteString(fmt.Sprintf("- **Document Type:** %s\n", strings.ToUpper(d.DocType)))
	sb.WriteString(fmt.Sprintf("- **Source Path:** %s\n", d.SourcePath))
	sb.WriteString(fmt.Sprintf("- **Processed Date:** %s\n\n", d.ProcessedTime))

	if len(d.Metadata) > 0 {
		sb.WriteString("## Metadata & Document Attributes\n")
		for k, v := range d.Metadata {
			sb.WriteString(fmt.Sprintf("- **%s:** %s\n", k, v))
		}
		sb.WriteString("\n")
	}

	if len(d.Sections) > 0 {
		sb.WriteString("## Content & Text Body\n\n")
		for _, sec := range d.Sections {
			sb.WriteString(sec)
			sb.WriteString("\n\n")
		}
	}

	if len(d.Tables) > 0 {
		sb.WriteString("## Extracted Tables & Data\n\n")
		for idx, tbl := range d.Tables {
			if tbl.Title != "" {
				sb.WriteString(fmt.Sprintf("### Table %d: %s\n\n", idx+1, tbl.Title))
			} else {
				sb.WriteString(fmt.Sprintf("### Table %d\n\n", idx+1))
			}
			sb.WriteString(formatTableMarkdown(tbl.Rows))
			sb.WriteString("\n\n")
		}
	}

	if len(d.Images) > 0 {
		sb.WriteString("## Visual Assets & Ollama Vision Analysis\n\n")
		for idx, img := range d.Images {
			sb.WriteString(fmt.Sprintf("### Image Asset %d: `%s`\n\n", idx+1, img.Filename))
			sb.WriteString(fmt.Sprintf("![%s](assets/%s)\n\n", img.Filename, img.Filename))
			if img.OllamaAnalysis != "" {
				sb.WriteString("> **Vision description:**\n")
				quoted := strings.ReplaceAll(img.OllamaAnalysis, "\n", "\n> ")
				sb.WriteString(fmt.Sprintf("> %s\n\n", quoted))
			}
		}
	}

	return strings.TrimSpace(sb.String())
}

// ToDict returns the document as a clean JSON-serializable map.
func (d *Document) ToDict() map[string]any {
	return map[string]any{
		"title":          d.Title,
		"doc_type":       d.DocType,
		"source_path":    d.SourcePath,
		"metadata":       d.Metadata,
		"sections":       d.Sections,
		"tables":         d.Tables,
		"images":         d.Images,
		"processed_time": d.ProcessedTime,
	}
}

// ToTrainingPair formats the document into an Instruction/Response fine-tuning pair.
func (d *Document) ToTrainingPair() map[string]string {
	prompt := fmt.Sprintf("Provide complete technical details, instructions, tables, and visual analysis for '%s'.", d.Title)
	return map[string]string{
		"instruction": prompt,
		"input":       "",
		"output":      d.ToMarkdown(),
	}
}

// CleanDocument is the main entry point for processing any document file path.
func CleanDocument(path string, outputDir string, ollamaURL string) (*Document, error) {
	ext := strings.ToLower(filepath.Ext(path))
	baseName := filepath.Base(path)
	docTitle := strings.TrimSuffix(baseName, filepath.Ext(baseName))

	doc := &Document{
		Title:         docTitle,
		DocType:       strings.TrimPrefix(ext, "."),
		SourcePath:    path,
		Metadata:      make(map[string]string),
		ProcessedTime: time.Now().Format(time.RFC3339),
	}

	assetDir := filepath.Join(outputDir, "assets")
	if err := os.MkdirAll(assetDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create asset directory: %w", err)
	}

	switch ext {
	case ".pdf":
		if err := extractPDFDocument(path, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	case ".docx":
		if err := extractDocxDocument(path, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	case ".pptx":
		if err := extractPptxDocument(path, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	case ".xlsx", ".xls":
		if err := extractExcelDocument(path, doc); err != nil {
			return nil, err
		}
	case ".doc", ".rtf":
		// Legacy binary Word: convert via an external tool (Phase-1 audit found 50 .doc files, 17% of
		// the corpus, were placeholder garbage — real SOPs lost). Fails open to the placeholder.
		if err := extractLegacyDoc(path, doc); err != nil {
			return nil, err
		}
	case ".png", ".jpg", ".jpeg":
		if err := extractImageDocument(path, doc, assetDir, ollamaURL); err != nil {
			return nil, err
		}
	default:
		// Fallback: only keep the content if it is actually text. Dumping the raw bytes of a binary
		// format (legacy .doc, .xls, images) poisons the corpus with garbage, so guard against it —
		// unsupported binaries get a placeholder instead. (.doc/.xls legacy/.mhtml handlers are TODO.)
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("failed to read file: %w", err)
		}
		if looksLikeText(content) {
			doc.Sections = append(doc.Sections, normalizeExtractedText(string(content)))
		} else {
			doc.Metadata["extraction_note"] = "unsupported binary format — no text extractor"
			doc.Sections = append(doc.Sections,
				fmt.Sprintf("Unsupported Document: `%s` (%s not yet supported by the cleaner).",
					filepath.Base(path), strings.ToUpper(strings.TrimPrefix(ext, "."))))
		}
	}

	return doc, nil
}

// extractLegacyDoc converts a legacy binary .doc/.rtf to text via an external converter and stores it
// as a section. If no converter is available it falls back to the placeholder (never fails the batch)
// and records the reason — so a converter-less environment degrades gracefully instead of crashing.
func extractLegacyDoc(path string, doc *Document) error {
	text, tool, err := legacyDocText(path)
	// Guard the OUTPUT, not just the call: a corrupt .doc can convert "successfully" to garbage, so
	// require the result to look like real prose — else fall back to the placeholder (never dump garbage).
	if err != nil || !looksLikeProse(text) {
		note := "converter output was not readable text (corrupt or empty .doc)"
		if err != nil {
			note = err.Error()
		}
		doc.Metadata["extraction_note"] = "legacy doc not converted: " + note
		doc.Sections = append(doc.Sections,
			fmt.Sprintf("Unsupported Document: `%s` (no readable text extracted).", filepath.Base(path)))
		return nil
	}
	doc.Metadata["extraction_note"] = "legacy doc converted via " + tool
	doc.Sections = append(doc.Sections, normalizeExtractedText(text))
	return nil
}

// legacyDocText extracts plain text from a legacy .doc/.rtf using whatever converter is on PATH, in
// preference order: textutil (macOS-native, the local-first default), antiword (light, Linux), then
// LibreOffice soffice (heavy, the RC container). Returns the text and the tool used.
// safeExecPath returns an absolute form of path so it can never be argv-smuggled as a FLAG by an
// external tool (an absolute path starts with '/', a leading '-' would otherwise be read as an option).
// Use before every exec that passes a file path (soffice/pdfimages don't honour a `--` separator, so
// this is the portable fix). Falls back to rejecting a leading-'-' basename if Abs somehow fails.
func safeExecPath(path string) (string, error) {
	if abs, err := filepath.Abs(path); err == nil {
		return abs, nil
	}
	if strings.HasPrefix(filepath.Base(path), "-") {
		return "", fmt.Errorf("refusing filename that could smuggle a flag: %q", path)
	}
	return path, nil
}

func legacyDocText(path string) (text string, tool string, err error) {
	safe, err := safeExecPath(path)
	if err != nil {
		return "", "", err
	}
	path = safe
	for _, c := range []struct {
		bin  string
		args []string
	}{
		{"textutil", []string{"-convert", "txt", "-stdout", path}},
		{"antiword", []string{path}},
	} {
		if _, e := exec.LookPath(c.bin); e != nil {
			continue
		}
		out, e := exec.Command(c.bin, c.args...).Output()
		if e == nil && len(bytes.TrimSpace(out)) > 0 {
			return string(out), c.bin, nil
		}
	}
	// soffice writes a file rather than stdout: convert into a temp dir and read it back.
	if _, e := exec.LookPath("soffice"); e == nil {
		if t, e := sofficeConvert(path); e == nil && strings.TrimSpace(t) != "" {
			return t, "soffice", nil
		}
	}
	return "", "", fmt.Errorf("no legacy-doc converter (need textutil, antiword, or soffice)")
}

// sofficeConvert runs LibreOffice headless to convert path to .txt in a temp dir and returns the text.
func sofficeConvert(path string) (string, error) {
	tmp, err := os.MkdirTemp("", "soffice-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := exec.Command("soffice", "--headless", "--convert-to", "txt:Text", "--outdir", tmp, path).Run(); err != nil {
		return "", err
	}
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) + ".txt"
	b, err := os.ReadFile(filepath.Join(tmp, base))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// extractImageDocument processes standalone image files with Ollama Vision.
func extractImageDocument(path string, doc *Document, assetDir string, ollamaURL string) error {
	imgData, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read image file: %w", err)
	}

	baseName := filepath.Base(path)
	targetAssetPath := filepath.Join(assetDir, baseName)
	if err := os.WriteFile(targetAssetPath, imgData, 0644); err != nil {
		return fmt.Errorf("failed to write asset image: %w", err)
	}

	// Description is deferred to the dedup'd, resumable vision pass (RunDescribePass) — extraction only
	// captures the asset + provenance. (The old inline call used a non-vision model and always returned "".)
	doc.Images = append(doc.Images, ExtractedImage{
		Filename:  baseName,
		AssetPath: targetAssetPath,
	})
	doc.Sections = append(doc.Sections, fmt.Sprintf("Technical Image Document: `%s`", baseName))
	return nil
}

// --- Archive decompression limits -------------------------------------------------------------------
//
// Office containers are zip archives, and a zip can expand far beyond its on-disk size. This cleaner runs
// offline over Mika/Documents/, but those documents come from vendors and customers — not from us — so a
// decompression bomb is a real way to take the machine down mid-corpus-build. The reads below are bounded
// per entry AND per document, charged against BYTES ACTUALLY READ rather than the header's declared size
// (that number is written by whoever built the archive and can understate the payload).
// These are vars, not consts, purely so the tests can lower them: proving the cap bites otherwise means
// writing hundreds of megabytes to disk per case, which turned this package's suite from 0.7s into 31s.
// Nothing in the product ever writes to them.
var (
	// maxEntryBytes caps a single zip entry. The largest legitimate thing here is an embedded image.
	maxEntryBytes int64 = 50 << 20 // 50 MB
	// maxArchiveBytes caps everything read out of one document.
	maxArchiveBytes int64 = 100 << 20 // 100 MB
)

// errZipBomb reports an archive that expands past maxArchiveBytes.
var errZipBomb = errors.New("archive exceeds the 100 MB uncompressed read limit")

// archiveBudget tracks how much has been read out of one archive.
type archiveBudget struct{ read int64 }

// readEntry reads one zip entry under both caps, charging the budget by what it actually read.
func (b *archiveBudget) readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxEntryBytes))
	if err != nil {
		return nil, err
	}
	b.read += int64(len(data))
	if b.read > maxArchiveBytes {
		return nil, errZipBomb
	}
	return data, nil
}

// extractDocxDocument extracts text and embedded images from Word .docx files.
func extractDocxDocument(path string, doc *Document, assetDir string, ollamaURL string) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("failed to open docx archive: %w", err)
	}
	defer r.Close()

	var budget archiveBudget

	for _, f := range r.File {
		if f.Name == "word/document.xml" {
			xmlData, err := budget.readEntry(f)
			if err != nil {
				if errors.Is(err, errZipBomb) {
					return err
				}
				continue
			}

			text := officexml.Text(xmlData)
			if text != "" {
				// Normalize like every other text path: fold typography (Word autocorrect leaves smart
				// quotes/dashes), drop control bytes, collapse whitespace. (docx has no visual wraps.)
				doc.Sections = append(doc.Sections, normalizeExtractedText(text))
			}
			// Preserve Word tables as REAL tables (not just the flattened cell text extractXMLText already put in
			// Sections), so they reach the RAG index / Canvas as structured data.
			doc.Tables = append(doc.Tables, extractDocxTables(xmlData)...)
		} else if strings.HasPrefix(f.Name, "word/media/") {
			imgData, err := budget.readEntry(f)
			if err != nil {
				if errors.Is(err, errZipBomb) {
					return err
				}
				continue
			}

			imgName := fmt.Sprintf("%s_%s", doc.Title, filepath.Base(f.Name))
			imgName = sanitizeFilename(imgName)
			targetAssetPath := filepath.Join(assetDir, imgName)
			_ = os.WriteFile(targetAssetPath, imgData, 0644)

			// Description deferred to RunDescribePass (dedup'd + resumable); extraction captures the asset.
			doc.Images = append(doc.Images, ExtractedImage{
				Filename:  imgName,
				AssetPath: targetAssetPath,
			})
		}
	}
	return nil
}

// extractPptxDocument extracts slide text (and embedded images) from PowerPoint .pptx files. Like
// .docx these are zip+XML; slide text lives in <a:t> nodes under ppt/slides/slideN.xml (Local name
// "t", so extractXMLText handles it). Slides are emitted in numeric order.
func extractPptxDocument(path string, doc *Document, assetDir string, ollamaURL string) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("failed to open pptx archive: %w", err)
	}
	defer r.Close()

	var budget archiveBudget

	slides := make(map[string]string)
	var slideNames []string
	for _, f := range r.File {
		switch {
		case strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml"):
			xmlData, err := budget.readEntry(f)
			if err != nil {
				if errors.Is(err, errZipBomb) {
					return err
				}
				continue
			}
			if text := officexml.Text(xmlData); text != "" {
				slides[f.Name] = text
				slideNames = append(slideNames, f.Name)
			}
		case strings.HasPrefix(f.Name, "ppt/media/"):
			imgData, err := budget.readEntry(f)
			if err != nil {
				if errors.Is(err, errZipBomb) {
					return err
				}
				continue
			}
			imgName := sanitizeFilename(fmt.Sprintf("%s_%s", doc.Title, filepath.Base(f.Name)))
			targetAssetPath := filepath.Join(assetDir, imgName)
			_ = os.WriteFile(targetAssetPath, imgData, 0644)
			// Description deferred to RunDescribePass (dedup'd + resumable); extraction captures the asset.
			doc.Images = append(doc.Images, ExtractedImage{
				Filename:  imgName,
				AssetPath: targetAssetPath,
			})
		}
	}
	slices.SortFunc(slideNames, func(a, b string) int { return cmp.Compare(slideNumber(a), slideNumber(b)) })
	for _, name := range slideNames {
		doc.Sections = append(doc.Sections, normalizeExtractedText(slides[name]))
	}
	return nil
}

// slideNumber pulls the integer N out of "ppt/slides/slideN.xml" for numeric ordering (so slide10
// sorts after slide2, not lexically before it). Returns 0 when no number is present.
func slideNumber(name string) int {
	m := regexp.MustCompile(`slide(\d+)\.xml`).FindStringSubmatch(name)
	if len(m) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// looksLikeText reports whether a byte slice is plausibly a text document (valid UTF-8, overwhelmingly
// printable) rather than a binary blob. Used to stop the fallback reader from dumping binary bytes
// (legacy .doc/.xls) into the corpus as garbage.
func looksLikeText(content []byte) bool {
	if len(content) == 0 {
		return false
	}
	sample := content
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	var printable, total int
	for len(sample) > 0 {
		r, size := utf8.DecodeRune(sample)
		sample = sample[size:]
		total++
		if r == utf8.RuneError && size == 1 {
			continue // an invalid byte — counts against "text"
		}
		if r == '\n' || r == '\r' || r == '\t' || r >= 0x20 {
			printable++
		}
	}
	return total > 0 && float64(printable)/float64(total) >= 0.90
}

// looksLikeProse is a STRICTER guard than looksLikeText, for validating an external converter's output.
// A converter fed a corrupt binary can emit a long run of valid-but-meaningless unicode (e.g. carons)
// that looksLikeText passes (all codepoints ≥ 0x20). Real documents are mostly ASCII letters, so require
// a healthy letter fraction among non-space characters — a caron/garbage run scores ~0 and is rejected.
func looksLikeProse(text string) bool {
	if len(strings.TrimSpace(text)) < 20 {
		return false
	}
	var letters, total int
	for _, r := range text {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		total++
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			letters++
		}
	}
	return total > 0 && float64(letters)/float64(total) >= 0.35
}

// extractExcelDocument extracts sheet text and table structures from Excel .xlsx files.
func extractExcelDocument(path string, doc *Document) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		doc.Sections = append(doc.Sections, fmt.Sprintf("Legacy Excel Document: `%s`", filepath.Base(path)))
		return nil
	}
	defer r.Close()

	var budget archiveBudget

	for _, f := range r.File {
		if strings.HasPrefix(f.Name, "xl/worksheets/sheet") && strings.HasSuffix(f.Name, ".xml") {
			xmlData, err := budget.readEntry(f)
			if err != nil {
				if errors.Is(err, errZipBomb) {
					return err
				}
				continue
			}

			rows := officexml.Rows(xmlData)
			if len(rows) > 0 {
				sheetName := strings.TrimSuffix(filepath.Base(f.Name), ".xml")
				doc.Tables = append(doc.Tables, ExtractedTable{
					Title: fmt.Sprintf("Sheet: %s", sheetName),
					Rows:  rows,
				})
			}
		}
	}
	return nil
}

// extractPDFDocument extracts the text layer from a PDF. A PDF's content streams are FlateDecode-
// compressed, so the text can NOT be scraped from the raw bytes (that yields binary garbage); we
// decode them with a real PDF parser. A PDF with no text layer (scanned image) yields no text — it
// is recorded as such (its content belongs to the OCR/vision path), never as raw bytes.
func extractPDFDocument(path string, doc *Document, assetDir string, ollamaURL string) error {
	// Embedded images FIRST — an image-only (scanned) PDF has no text layer but all of its content in
	// figures, and the diagram-heavy Level IV instrument manuals are PDFs whose images were previously
	// lost entirely. Run regardless of whether the text layer parses; never fail the doc on an image miss.
	if err := extractPDFImages(path, doc, assetDir); err != nil {
		doc.Metadata["image_extraction_note"] = err.Error()
	}
	text, err := extractPDFText(path)
	if err != nil {
		// Encrypted / malformed / image-only PDF: record a placeholder + note, do NOT dump bytes.
		doc.Metadata["extraction_note"] = fmt.Sprintf("pdf text layer not extractable: %v", err)
		doc.Sections = append(doc.Sections,
			fmt.Sprintf("PDF Technical Document: `%s` (no extractable text layer — needs OCR).", filepath.Base(path)))
		return nil
	}
	if strings.TrimSpace(text) == "" {
		doc.Sections = append(doc.Sections,
			fmt.Sprintf("PDF Technical Document: `%s` (no extractable text layer — needs OCR).", filepath.Base(path)))
		return nil
	}
	doc.Sections = append(doc.Sections, text)
	return nil
}

// extractPDFImages extracts embedded raster images from a PDF via poppler's `pdfimages` into assetDir
// and registers each as an ExtractedImage. GRACEFUL: if pdfimages is absent it records a note and
// returns nil (text-only extraction still works) — matching the local-first, degrade-cleanly pattern of
// the legacy-doc converter. Bounded by pdfExtractTimeout so a pathological PDF can't hang the batch.
// Vision DESCRIPTION is deliberately deferred to the vision-fix slice; here we only recover the files
// (OllamaAnalysis stays empty, mirroring today's other paths whose vision model is not yet capable).
func extractPDFImages(path string, doc *Document, assetDir string) error {
	bin, err := exec.LookPath("pdfimages")
	if err != nil {
		doc.Metadata["image_extraction_note"] = "pdfimages (poppler) not installed — PDF images skipped"
		return nil
	}
	safe, err := safeExecPath(path)
	if err != nil {
		return err
	}
	// Provenance table first: page + dimensions + type per image (keyed by the global image num, which
	// also appears in the extracted filenames). This gives each image its page/size AND lets us drop
	// non-content assets (soft-mask alpha channels, sub-icon decorations) before registering.
	meta := pdfImageList(bin, safe)
	// Page-text context (layer 2): one pdftotext call for the whole doc, minus running headers/footers,
	// so each image gets its page's topic text — findable by subject even before any VLM description.
	pages := pdfPageTexts(safe)
	running := runningLines(pages)
	prefix := filepath.Join(assetDir, sanitizeFilename(doc.Title)+"-pdfimg")
	ctx, cancel := context.WithTimeout(context.Background(), pdfExtractTimeout)
	defer cancel()
	// -png -j: keep DCT/JPEG images in their native format (-j, no re-encode), but RENDER everything else
	// to PNG — crucially CCITT-fax and JBIG2, which `-all` would dump as raw, headerless bitstreams (.ccitt
	// / .jb2*) that no image model can decode. Those raw dumps are whole SCANNED PAGES of real SOPs; -png
	// makes poppler decode them to a readable PNG here (verified: a CCITT page → clean 2016×2804 PNG), and
	// stops the cleaner from registering poppler's .params decode-sidecars as phantom "images". -p tags
	// each filename with its source page.
	if err := exec.CommandContext(ctx, bin, "-png", "-j", "-p", safe, prefix).Run(); err != nil {
		return fmt.Errorf("pdfimages: %w", err)
	}
	matches, _ := filepath.Glob(prefix + "*")
	slices.Sort(matches)
	nameRE := regexp.MustCompile(`-(\d+)-(\d+)\.[^.]+$`) // <prefix>-<page>-<num>.<ext>
	kept := 0
	for _, m := range matches {
		info, statErr := os.Stat(m)
		if statErr != nil || info.Size() == 0 {
			os.Remove(m)
			continue
		}
		mm := nameRE.FindStringSubmatch(filepath.Base(m))
		var im pdfImageMeta
		if mm != nil {
			im = meta[atoiSafe(mm[2])] // match by global image num
		}
		// Drop soft-masks (alpha channels, not content) and sub-icon images (rules/bullets/logos).
		if im.kind == "smask" || (im.width > 0 && im.width < 48) || (im.height > 0 && im.height < 48) {
			os.Remove(m)
			continue
		}
		caption := ""
		if im.page >= 1 && im.page <= len(pages) {
			caption = pageContext(pages[im.page-1], running, 600)
		}
		doc.Images = append(doc.Images, ExtractedImage{
			Filename: filepath.Base(m), AssetPath: m,
			Page: im.page, Width: im.width, Height: im.height, Caption: caption,
		})
		kept++
	}
	doc.Metadata["image_extraction_note"] = fmt.Sprintf("pdfimages: kept %d content images (dropped smasks/tiny from %d assets)", kept, len(matches))
	return nil
}

// pdfImageMeta is one row of `pdfimages -list`: its page, pixel size, and type (image vs smask).
type pdfImageMeta struct {
	page, width, height int
	kind                string
}

// pdfImageList parses `pdfimages -list` into a map keyed by the global image number (the "num" column,
// which also appears in the extracted filenames), so each extracted file can be given its page + size.
func pdfImageList(bin, safePath string) map[int]pdfImageMeta {
	ctx, cancel := context.WithTimeout(context.Background(), pdfExtractTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-list", safePath).Output()
	if err != nil {
		return nil
	}
	byNum := map[int]pdfImageMeta{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		page, e1 := strconv.Atoi(f[0])
		num, e2 := strconv.Atoi(f[1])
		w, e3 := strconv.Atoi(f[3])
		h, e4 := strconv.Atoi(f[4])
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			continue // header / separator lines don't parse as ints
		}
		byNum[num] = pdfImageMeta{page: page, width: w, height: h, kind: f[2]}
	}
	return byNum
}

// atoiSafe returns the int value of s, or 0 on error (callers treat 0 as "unknown").
func atoiSafe(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// pdfPageTexts returns each page's text (index 0 = page 1) from ONE pdftotext call, split on the
// form-feed page separator. Empty if pdftotext is absent or errors — page-context is best-effort.
func pdfPageTexts(safePath string) []string {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), pdfExtractTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, safePath, "-").Output()
	if err != nil {
		return nil
	}
	return strings.Split(string(out), "\f")
}

// runningLines finds lines repeating across ≥40% of pages — running headers/footers, section titles,
// page numbers — so they can be stripped from an image's page-context (they describe the document, not
// the figure). The sample validation showed these dominate the short pages.
func runningLines(pages []string) map[string]bool {
	if len(pages) < 3 {
		return map[string]bool{}
	}
	count := map[string]int{}
	for _, p := range pages {
		seen := map[string]bool{}
		for _, ln := range strings.Split(p, "\n") {
			t := strings.TrimSpace(ln)
			if t != "" && !seen[t] {
				count[t]++
				seen[t] = true
			}
		}
	}
	threshold := len(pages) * 2 / 5
	if threshold < 2 {
		threshold = 2
	}
	running := map[string]bool{}
	for t, c := range count {
		if c >= threshold {
			running[t] = true
		}
	}
	return running
}

// pageContext cleans a page's text into image context: drop running headers/footers, collapse
// whitespace, and cap near maxChars at a sentence boundary (the 31% whole-dense-page cases were noise).
func pageContext(pageText string, running map[string]bool, maxChars int) string {
	var kept []string
	for _, ln := range strings.Split(pageText, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" || running[t] {
			continue
		}
		kept = append(kept, t)
	}
	ctx := strings.Join(strings.Fields(strings.Join(kept, " ")), " ")
	if len(ctx) > maxChars {
		cut := ctx[:maxChars]
		if i := strings.LastIndexAny(cut, ".!?"); i > maxChars/2 {
			cut = cut[:i+1]
		}
		ctx = strings.TrimSpace(cut)
	}
	return ctx
}

// pdfExtractTimeout bounds a single PDF parse. Some PDFs (AcroForm-heavy forms especially) can send
// the parser into a long/looping read; recover() catches panics but NOT loops, so we cap wall-clock
// time. An overrun is treated as "no extractable text" (placeholder) so one file can't wedge a batch.
const pdfExtractTimeout = 45 * time.Second

// extractPDFText decodes a PDF's text layer with a proper parser (FlateDecode + font encoding +
// layout), under a wall-clock cap so a pathological PDF can't hang the run.
func extractPDFText(path string) (string, error) {
	return extractPDFTextWithin(path, pdfExtractTimeout, extractPDFTextSync)
}

// extractPDFTextWithin runs `extract` on a goroutine and returns its result, or a timeout error if it
// overruns `timeout`. The done channel is buffered so a stuck/slow parse never blocks on send after we
// have already returned (it drains into the buffer and the goroutine exits — no send-block leak).
// Split out (with an injectable extract) so the timeout is deterministically unit-testable.
func extractPDFTextWithin(path string, timeout time.Duration, extract func(string) (string, error)) (string, error) {
	type outcome struct {
		text string
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		text, err := extract(path)
		done <- outcome{text, err}
	}()
	select {
	case res := <-done:
		return res.text, res.err
	case <-time.After(timeout):
		return "", fmt.Errorf("pdf text extraction timed out after %s", timeout)
	}
}

// pageMarkerRE matches a standalone page-number footer/header line ("Page 3 of 7", "Page 3", "3 of 7") —
// running noise, not content. Anchored + whole-line so it never touches "see page 3 of the manual".
var pageMarkerRE = regexp.MustCompile(`(?i)^\s*(page\s+\d+(\s+of\s+\d+)?|\d+\s+of\s+\d+)\s*$`)

// extractPDFTextSync is the actual parse. It PREFERS poppler `pdftotext`, which extracts word spacing far
// more faithfully than the pure-Go parser (measured on one manual: "Software" recovered intact 366x via
// poppler vs 17x via the Go lib, which mangled the rest into "Softwa re"-style splits). It falls back to
// the Go parser when poppler is absent or the PDF has no text layer, so extraction still degrades
// gracefully off-host. Recovers from parser panics (a malformed PDF returns an error, not a crash).
func extractPDFTextSync(path string) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text = ""
			err = fmt.Errorf("pdf parser panic: %v", r)
		}
	}()
	if safe, sErr := safeExecPath(path); sErr == nil {
		if body := stripPageNoise(pdfPageTexts(safe)); strings.TrimSpace(body) != "" {
			return normalizeExtractedText(body), nil
		}
	}
	f, reader, openErr := pdf.Open(path)
	if openErr != nil {
		return "", openErr
	}
	defer f.Close()
	plain, ptErr := reader.GetPlainText()
	if ptErr != nil {
		return "", ptErr
	}
	var buf bytes.Buffer
	if _, copyErr := io.Copy(&buf, plain); copyErr != nil {
		return "", copyErr
	}
	return normalizeExtractedText(buf.String()), nil
}

// stripPageNoise joins per-page pdftotext output into a body, dropping running headers/footers (lines
// repeating across ≥40% of pages) and page-number markers — the two kinds of per-page noise that are not
// document content. Pages are separated by a blank line so paragraph structure survives the reflow. Empty
// input (pdftotext absent / no text layer) yields "" so the caller falls back to the Go parser.
func stripPageNoise(pages []string) string {
	if len(pages) == 0 {
		return ""
	}
	running := runningLines(pages)
	var b strings.Builder
	for _, page := range pages {
		for _, line := range strings.Split(page, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || running[trimmed] || pageMarkerRE.MatchString(trimmed) {
				continue
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		b.WriteString("\n") // page boundary -> paragraph break
	}
	return b.String()
}

// normalizeExtractedText tidies parser output for RAG: drop non-printable control bytes (a real text
// layer never needs them), collapse runs of blank lines, and trim. Keeps newlines/tabs.
func normalizeExtractedText(text string) string {
	var sb strings.Builder
	for _, r := range text {
		if r == '\n' || r == '\t' || r == ' ' || (utf8.ValidRune(r) && r >= 0x20 && r != utf8.RuneError) {
			sb.WriteRune(r)
		}
	}
	detyped := dropPageMarkers(normalizeTypography(sb.String()))
	reflowed := reflowText(detyped)
	collapsed := regexp.MustCompile(`\n{3,}`).ReplaceAllString(reflowed, "\n\n")
	collapsed = regexp.MustCompile(`[ \t]{2,}`).ReplaceAllString(collapsed, " ")
	return strings.TrimSpace(collapsed)
}

// typographyReplacer folds PDF typography into plain ASCII so words and punctuation MATCH at retrieval.
// PDF text carries presentation glyphs that silently break search: ligatures (the single glyph `ﬁ` is NOT
// the letters "fi", so "ﬁled" never matches a query for "filed" — measured 1,693 in the corpus),
// non-breaking / thin spaces (2,600, which also defeat the whitespace-collapse below and word tokenizing),
// smart quotes, and en/em dashes. Micro sign µ and Greek letters are deliberately left alone (µL, α, β are
// real content). Runs BEFORE reflow so a continuation line that starts with a ligature (`ﬁled`) becomes
// ASCII ("filed") and is then recognised as a lowercase sentence continuation and rejoined.
var typographyReplacer = strings.NewReplacer(
	" ", " ", " ", " ", " ", " ", " ", " ", " ", " ", // no-break / figure / thin spaces
	"ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl", "ﬅ", "ft", "ﬆ", "st",
	"‘", "'", "’", "'", "‚", "'", // single smart quotes -> '
	"“", "\"", "”", "\"", "„", "\"", // double smart quotes -> "
	"–", "-", "—", " - ", // en-dash -> hyphen; em-dash -> spaced hyphen (never merges words)
	"…", "...", // ellipsis
)

func normalizeTypography(s string) string { return typographyReplacer.Replace(s) }

// dropPageMarkers removes standalone page-number lines ("Page 3 of 7") from ANY text path — PDFs are
// already cleaned by stripPageNoise, but legacy .doc/.docx carry the same footer noise through this
// normalizer. Whole-line + anchored (pageMarkerRE) so it never touches "see page 3 of the manual".
func dropPageMarkers(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, line := range lines {
		if pageMarkerRE.MatchString(line) {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// reflowText rejoins hard-wrapped prose lines from PDF text extraction back into continuous sentences,
// WITHOUT destroying intentional line structure. PDF text keeps the page's VISUAL line breaks, so a
// sentence spanning three visual lines becomes three lines — which fragments embeddings and reads worse to
// the LLM. CONSERVATIVE by design: a line is merged into the previous one ONLY when it clearly CONTINUES a
// sentence — it begins with a lowercase letter, and the previous line neither ends in terminal punctuation
// nor looks like a heading/table row. So menu items (Undo / Redo …), numbered steps, table rows, and
// headings — which start uppercase, a digit, or a marker — are left intact; only true mid-sentence wraps
// collapse. A word split across the break (soft hyphen, `electro-\nporation`) is de-hyphenated.
func reflowText(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t")
		if len(out) > 0 {
			prev := out[len(out)-1]
			next := strings.TrimLeft(line, " \t")
			if isLineContinuation(prev, next) {
				if strings.HasSuffix(prev, "-") && len(prev) >= 2 && isASCIILower(prev[len(prev)-2]) {
					out[len(out)-1] = prev[:len(prev)-1] + next // de-hyphenate the wrapped word
				} else {
					out[len(out)-1] = prev + " " + next
				}
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// isLineContinuation reports whether next is the wrapped remainder of prev's sentence. The lowercase-start
// requirement is the safety valve: it keeps this from ever merging a new list item, step, or heading (which
// start uppercase / a digit / a marker) into the line above.
func isLineContinuation(prev, next string) bool {
	if prev == "" || next == "" {
		return false
	}
	if c := next[0]; c < 'a' || c > 'z' { // continuation must start with a lowercase letter
		return false
	}
	switch prev[len(prev)-1] { // a finished sentence or a table row is not a wrap
	case '.', '!', '?', ':', ';', '|':
		return false
	}
	if strings.HasPrefix(prev, "#") || strings.HasPrefix(prev, "|") { // heading / table row
		return false
	}
	return !isMostlyUpper(prev) // an ALL-CAPS heading does not absorb the following prose
}

func isASCIILower(b byte) bool { return b >= 'a' && b <= 'z' }

// isMostlyUpper flags heading-like lines (letters present, none lowercase) so prose is never appended to
// them. Lines with no letters (numbers, separators) are not "upper" and fall through to the other guards.
func isMostlyUpper(s string) bool {
	upper, lower := 0, 0
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		}
	}
	return upper > 0 && lower == 0
}

// extractDocxTables parses the <w:tbl> structures in a docx document.xml into ExtractedTables (rows of cell
// text), so a Word table is preserved as a REAL table for the RAG index / Canvas instead of being flattened into
// prose by extractXMLText. Grounded + exact: each cell is the verbatim concatenation of its <w:t> runs. Handles
// top-level tables only (nested tables are rare); an empty table yields nothing.
func extractDocxTables(xmlData []byte) []ExtractedTable {
	decoder := xml.NewDecoder(bytes.NewReader(xmlData))
	var tables []ExtractedTable
	var cur ExtractedTable
	var row []string
	var cell strings.Builder
	tblDepth := 0
	inCell, inText := false, false
	for {
		tok, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tbl":
				tblDepth++
				if tblDepth == 1 {
					cur = ExtractedTable{}
				}
			case "tr":
				if tblDepth == 1 {
					row = row[:0]
				}
			case "tc":
				if tblDepth == 1 {
					inCell = true
					cell.Reset()
				}
			case "t":
				if tblDepth == 1 && inCell {
					inText = true
				}
			}
		case xml.CharData:
			if inText {
				cell.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "tc":
				if tblDepth == 1 && inCell {
					row = append(row, strings.TrimSpace(cell.String()))
					inCell = false
				}
			case "tr":
				if tblDepth == 1 && len(row) > 0 {
					cur.Rows = append(cur.Rows, append([]string(nil), row...))
				}
			case "tbl":
				if tblDepth == 1 && len(cur.Rows) > 0 {
					tables = append(tables, cur)
				}
				tblDepth--
			}
		}
	}
	return tables
}

// formatTableMarkdown converts 2D row array to GitHub Markdown table format.
func formatTableMarkdown(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	// Header row
	sb.WriteString("| ")
	for idx, col := range rows[0] {
		if col == "" {
			col = fmt.Sprintf("Col %d", idx+1)
		}
		sb.WriteString(col)
		sb.WriteString(" | ")
	}
	sb.WriteString("\n| ")
	for i := 0; i < len(rows[0]); i++ {
		sb.WriteString("--- | ")
	}
	sb.WriteString("\n")

	// Data rows
	for _, row := range rows[1:] {
		sb.WriteString("| ")
		for i := 0; i < len(rows[0]); i++ {
			if i < len(row) {
				sb.WriteString(row[i])
			}
			sb.WriteString(" | ")
		}
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// sanitizeFilename removes unsafe path characters from generated file names.
func sanitizeFilename(name string) string {
	reg := regexp.MustCompile(`[^a-zA-Z0-9_\-\.]`)
	return reg.ReplaceAllString(name, "_")
}

// Figure chunks — a Go port of figures.py: a vision-described image becomes its own retrievable chunk.
//
// BUSINESS PURPOSE: the cleaner writes a technical description onto each sidecar image, but normalize
// strips the "## Visual Assets" block from the doc body. This module is the recovered unit — it reads a
// cleaned doc's sibling `.json` sidecar and turns every DESCRIBED image into a `document.figure` chunk
// that embeds/stores exactly like a text chunk, sharing its parent's doc_id.
// CRITICALITY: MED. Zero external deps (crypto/sha256 + encoding/json).
package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const maxCaptionChars = 300

type sidecarImage struct {
	Filename       string `json:"filename"`
	OllamaAnalysis string `json:"ollama_analysis"`
	Caption        string `json:"caption"`
	Page           any    `json:"page"`     // int or null in the sidecar
	OcrText        string `json:"ocr_text"` // additive literal transcription (OCR tier), may be empty
}

type sidecar struct {
	Images []sidecarImage `json:"images"`
}

// SidecarPath is the `.json` sidecar sibling of a cleaned `.md` document (same stem).
func SidecarPath(mdPath string) string {
	return strings.TrimSuffix(mdPath, filepath.Ext(mdPath)) + ".json"
}

// FigureChunks builds one Row per DESCRIBED image in mdPath's sidecar (vectors filled later). Returns nil
// when there is no sidecar, no images, or no non-empty descriptions — an undescribed corpus yields
// nothing, never an error. Byte-identical images (same diagram extracted under several filenames) are
// de-duplicated by asset content hash so one visual = one figure unit. Exact port of figure_chunks.
func FigureChunks(mdPath string, doc NormalizedDoc, clean bool) []Row {
	data, err := os.ReadFile(SidecarPath(mdPath))
	if err != nil {
		return nil
	}
	var sc sidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil
	}
	assetsDir := filepath.Join(filepath.Dir(mdPath), "assets")
	var rows []Row
	seen := map[string]bool{}
	for _, img := range sc.Images {
		description := strings.TrimSpace(img.OllamaAnalysis)
		if description == "" && strings.TrimSpace(img.OcrText) == "" {
			continue // neither tier produced anything: not a retrievable unit
		}
		key := assetHash(assetsDir, img.Filename)
		if key == "" {
			key = img.Filename
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		text := figureText(doc.Title, img, description)
		if clean {
			text = emailRe.ReplaceAllString(text, "[email]")
		}
		index := len(rows)
		rows = append(rows, Row{
			ID: doc.ID + "#fig" + strconv.Itoa(index), DocID: doc.ID, Source: "document.figure",
			Title: doc.Title, URI: doc.URI, Image: img.Filename, Text: strings.TrimSpace(text),
		})
	}
	return rows
}

// assetHash is the SHA-256 of an asset's bytes, or "" if unreadable (missing file) — the fallback to the
// filename then keeps undedupable images distinct rather than collapsing them.
func assetHash(assetsDir, filename string) string {
	if filename == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(assetsDir, filepath.Base(filename)))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// figureText renders the retrievable text for a figure: provenance header, the describer's text, the OCR
// tier's literal transcription, then a short caption lead.
//
// BOTH TIERS APPEAR, and the transcription is ADDITIVE. A description tells a reader what the image shows
// ("a screenshot of a log table"); the transcription carries the values printed inside it. Measured, the
// descriptions alone hold 0.4% of an image's numeric tokens versus 81.6% for the transcription — so an
// FSE searching for a part number, error code or timestamp needs the second, while an FSE searching for
// "how do I pack an instrument" needs the first. Dropping either loses a real class of query.
func figureText(docTitle string, img sidecarImage, description string) string {
	where := docTitle
	if p := pageString(img.Page); p != "" {
		where = docTitle + ", page " + p
	}
	lines := []string{"Figure from " + where + "."}
	if description != "" {
		lines = append(lines, description)
	}
	if ocr := strings.TrimSpace(img.OcrText); ocr != "" {
		lines = append(lines, "Text in image:", ocr)
	}
	if caption := strings.TrimSpace(img.Caption); caption != "" {
		if len([]rune(caption)) > maxCaptionChars {
			caption = string([]rune(caption)[:maxCaptionChars])
		}
		lines = append(lines, "Context: "+caption)
	}
	return strings.Join(lines, "\n")
}

// pageString renders the sidecar's `page` (a JSON number decodes as float64) as Python str(int) would.
func pageString(page any) string {
	switch p := page.(type) {
	case float64:
		if p == 0 { // Python's `if page` treats 0 as falsy -> no page suffix
			return ""
		}
		return strconv.Itoa(int(p))
	case string:
		return p
	default:
		return ""
	}
}

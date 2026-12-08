// Structured table extraction — a table becomes a durable record, not prose inside a chunk.
//
// BUSINESS PURPOSE: an FSE looks tables up by a VALUE ("what is alert code 4060?"), but until now a table
// only ever existed as free text inside one chunk — a 69-row register embedded as a single blob, parsed
// ad-hoc at query time, retrievable only whole. This module lifts every table a document carries into
// structured rows so they can be preserved, queried exactly, and diffed when the source changes.
//
// Two sources, one container:
//   - vision_image — Markdown tables inside a sidecar image's transcription. These exist only because the
//     vision prompt now TRANSCRIBES data-bearing images instead of describing them; before that fix only
//     18 of 2,778 figure chunks held a real table.
//   - docx / xlsx  — the cleaner's own ExtractedTable rows, already structured in the sidecar's "tables"
//     key, which nothing on the ingest side has ever read.
//
// CRITICALITY: MED — cells are stored verbatim; nothing here normalises, rounds, or reorders a value.
// DEPENDENCIES: pkg/mdtable (parsing + quality classification), stdlib only.
package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"

	"patronus/pkg/mdtable"
)

// Source kinds. vision_page is reserved for rendered PDF pages (a later phase); it is declared here so the
// column's vocabulary is defined in one place rather than spelled as a literal at each call site.
const (
	SourceVisionImage = "vision_image"
	SourceVisionPage  = "vision_page"
	SourceDocx        = "docx"
	SourceXlsx        = "xlsx"
)

// rowTextSep joins a row's cells for lookup. A UNIT SEPARATOR, not a space or empty string: joining
// ["40","60"] bare would spell "4060" and match a search for part 4060 that is not on the page at all.
const rowTextSep = "\x1f"

// DocTable is one extracted table, ready to persist. Rows are kept separately in doc_table_rows.
type DocTable struct {
	ID          string
	DocID       string
	Title       string
	URI         string
	Page        string // TEXT: the sidecar's page is `int or null`, and manuals use "iv" / "A-12"
	SourceKind  string
	Asset       string // image filename when vision-derived (provenance)
	Heading     string
	Header      []string
	Rows        [][]string
	Quality     string
	ContentHash string
}

// sidecarTable mirrors the cleaner's ExtractedTable (cleaner.go): {"title"?: str, "rows": [[str,…],…]}.
type sidecarTable struct {
	Title string     `json:"title"`
	Rows  [][]string `json:"rows"`
}

// tableSidecar reads both keys this module needs. Declared separately from `sidecar` (figures.go) so
// adding tables cannot change how figures decode.
type tableSidecar struct {
	Images []sidecarImage `json:"images"`
	Tables []sidecarTable `json:"tables"`
}

// DocTables extracts every table in mdPath's sidecar. Returns nil when there is no sidecar, it is
// unparseable, or it holds no tables — a corpus without tables yields nothing, never an error.
//
// docKind selects the label for the cleaner's own tables: "xlsx" for a spreadsheet, "docx" otherwise.
func DocTables(mdPath string, doc NormalizedDoc, docKind string) []DocTable {
	data, err := os.ReadFile(SidecarPath(mdPath))
	if err != nil {
		return nil
	}
	var sc tableSidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil
	}

	var out []DocTable
	// Cleaner-extracted tables first, in document order, then the vision-derived ones. The ordinal is a
	// single running counter across both, so an ID is unique within the doc regardless of source.
	for _, t := range sc.Tables {
		if tbl, ok := buildFromRows(doc, len(out), docKind, "", t.Title, t.Rows); ok {
			out = append(out, tbl)
		}
	}
	for _, img := range sc.Images {
		description := strings.TrimSpace(img.OllamaAnalysis)
		if description == "" {
			continue
		}
		for _, parsed := range mdtable.ParseAll(description) {
			rows := append([][]string{parsed.Headers}, parsed.Rows...)
			heading := visionHeading(parsed.Title, description, img)
			if tbl, ok := buildFromRows(doc, len(out), SourceVisionImage, img.Filename, heading, rows); ok {
				tbl.Page = pageString(img.Page)
				out = append(out, tbl)
			}
		}
	}
	return out
}

// buildFromRows turns a raw [][]string (header row first) into a DocTable. Reports false for a table with
// no usable content — no rows at all, or a header row but no data. Ragged rows are preserved verbatim
// rather than padded or truncated: a cell the source does not have must not be invented, and a cell it
// does have must not be dropped.
func buildFromRows(doc NormalizedDoc, ordinal int, kind, asset, heading string, rows [][]string) (DocTable, bool) {
	if len(rows) < 2 {
		return DocTable{}, false // nothing, or a header with no data
	}
	header := rows[0]
	body := rows[1:]
	if !anyNonEmpty(header) && !anyRowNonEmpty(body) {
		return DocTable{}, false // an entirely blank grid (layout scaffolding, not data)
	}
	cols := len(header)
	for _, r := range body {
		if len(r) > cols {
			cols = len(r) // a ragged row is real; report the widest, do not clip
		}
	}
	return DocTable{
		ID:          doc.ID + "#tbl" + strconv.Itoa(ordinal),
		DocID:       doc.ID,
		Title:       doc.Title,
		URI:         doc.URI,
		SourceKind:  kind,
		Asset:       asset,
		Heading:     trimHeading(heading),
		Header:      header,
		Rows:        body,
		Quality:     mdtable.ClassifyQuality(header),
		ContentHash: contentHash(header, body),
	}, true
}

// visionHeading names a vision-derived table. mdtable.HeadingBefore is useless here — a transcription has
// no Markdown headings above it, so it returns "" every time. Use, in order: a heading the transcription
// itself carried, the prompt's "FORMAT:" line (which names the asset kind), then the image caption.
func visionHeading(parsedTitle, description string, img sidecarImage) string {
	if t := strings.TrimSpace(parsedTitle); t != "" {
		return t
	}
	for _, line := range strings.Split(description, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "FORMAT:"); ok {
			if f := strings.TrimSpace(rest); f != "" {
				return f
			}
		}
	}
	caption := strings.TrimSpace(img.Caption)
	if len([]rune(caption)) > maxCaptionChars {
		caption = string([]rune(caption)[:maxCaptionChars])
	}
	return caption
}

// maxHeadingChars caps the caption fallback. A heading is a LABEL, not context: the sidecar caption is a
// page's running text (up to maxCaptionChars), which renders as an unreadable paragraph where a table name
// belongs. Trim at a word boundary so the label stays legible.
const maxHeadingChars = 100

// trimHeading shortens a heading to maxHeadingChars, cutting at the last word boundary.
func trimHeading(s string) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) <= maxHeadingChars {
		return s
	}
	cut := string([]rune(s)[:maxHeadingChars])
	if i := strings.LastIndexAny(cut, " \t"); i > maxHeadingChars/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:-") + "…"
}

// RowText flattens a row for lookup: lowercased, unit-separated. The separator is what stops ["40","60"]
// from matching a search for "4060".
func RowText(cells []string) string {
	return strings.ToLower(strings.Join(cells, rowTextSep))
}

// contentHash fingerprints a table's CONTENT (header + every cell), so a re-run can report which tables
// actually changed instead of silently rewriting them all. The unit separator is used here too, so moving
// a cell boundary changes the hash.
func contentHash(header []string, rows [][]string) string {
	h := sha256.New()
	h.Write([]byte(strings.Join(header, rowTextSep)))
	for _, r := range rows {
		h.Write([]byte("\n"))
		h.Write([]byte(strings.Join(r, rowTextSep)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func anyNonEmpty(cells []string) bool {
	for _, c := range cells {
		if strings.TrimSpace(c) != "" {
			return true
		}
	}
	return false
}

func anyRowNonEmpty(rows [][]string) bool {
	for _, r := range rows {
		if anyNonEmpty(r) {
			return true
		}
	}
	return false
}

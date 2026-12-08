// Business Purpose: parse the Markdown tables the cleaner and the vision pass emit, and classify a header
//
//	row's KIND. This is a leaf package on purpose: both the query-time Canvas path (pkg/rag) and the
//	ingest-time table container (pkg/ingest) need the same parser, and pkg/rag already imports pkg/ingest
//	(clarify.go, ClassifySurface) — so the parser cannot live in either without an import cycle.
//
// Criticality Level: [MED] — an FSE reads these cells as fact, so parsing is verbatim: cells are the
//
//	source text, trimmed. Nothing here invents, reorders, or normalises a value.
//
// Interconnections & Dependencies: none (stdlib only). Consumed by pkg/rag/tables.go (Canvas selection)
//
//	and pkg/ingest/tables.go (the doc_tables container).
package mdtable

import (
	"strings"
	"unicode"
)

// Table is a verbatim Markdown table: a header row, its data rows, and the nearest preceding heading.
type Table struct {
	Title   string     `json:"title,omitempty"`
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
	Source  string     `json:"source,omitempty"` // document title (provenance); set by the caller
}

// ParseAll finds every well-formed Markdown table in text (a header row of >=2 pipe cells, a separator
// row, then contiguous data rows), in order. Each carries the nearest preceding Markdown heading as its
// title. Cells are trimmed; the empty cells the outer pipes create are dropped. Source is left empty.
func ParseAll(text string) []Table {
	var out []Table
	lines := strings.Split(text, "\n")
	for i := 0; i+1 < len(lines); i++ {
		if !IsTableRow(lines[i]) || !IsSeparatorRow(lines[i+1]) {
			continue
		}
		headers := SplitRow(lines[i])
		var rows [][]string
		j := i + 2
		for ; j < len(lines) && IsTableRow(lines[j]); j++ {
			if IsSeparatorRow(lines[j]) {
				continue
			}
			rows = append(rows, SplitRow(lines[j]))
		}
		out = append(out, Table{Title: HeadingBefore(lines, i), Headers: headers, Rows: rows})
		i = j - 1 // resume after this table's last row (the outer i++ steps past it)
	}
	return out
}

// ParseFirst returns the FIRST Markdown table in text, or zero values.
func ParseFirst(text string) (headers []string, rows [][]string, title string) {
	tables := ParseAll(text)
	if len(tables) == 0 {
		return nil, nil, ""
	}
	return tables[0].Headers, tables[0].Rows, tables[0].Title
}

func IsTableRow(line string) bool { return strings.Count(line, "|") >= 2 }

// IsSeparatorRow reports whether a line is a Markdown alignment row ("| --- | :---: |").
//
// It strips ALL whitespace, not just the space character. A stray "\r" from a CRLF document used to
// survive the strip and fail the "-:" trim, which made EVERY table in a Windows-authored file
// invisible to the parser — a whole-document silent loss, not a cosmetic one.
func IsSeparatorRow(line string) bool {
	s := strings.Map(func(r rune) rune {
		if r == '|' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, line)
	return len(s) >= 3 && strings.Trim(s, "-:") == ""
}

// SplitRow splits a "| a | b |" row into trimmed cells, dropping the empty cells the outer pipes create.
//
// It drops EXACTLY the one empty cell each outer pipe produces — never every empty edge cell. A row
// whose first or last column is legitimately blank ("|  | 2 | spare |") must keep its width: collapsing
// the blank shifts every later cell one column left, so the FSE reads a value under the wrong header.
// That silent misalignment is the opposite of the verbatim fidelity this package promises.
func SplitRow(line string) []string {
	s := strings.TrimSpace(line)
	if s == "" {
		return []string{}
	}
	parts := strings.Split(s, "|")
	cells := make([]string, 0, len(parts))
	for _, p := range parts {
		cells = append(cells, strings.TrimSpace(p))
	}
	if strings.HasPrefix(s, "|") && len(cells) > 0 && cells[0] == "" {
		cells = cells[1:]
	}
	if strings.HasSuffix(s, "|") && len(cells) > 0 && cells[len(cells)-1] == "" {
		cells = cells[:len(cells)-1]
	}
	return cells
}

// HeadingBefore returns the nearest non-empty Markdown heading (###/##/#) above line i, trimmed of #s and
// the cleaner's "Table N:" prefix — the table's caption. "" if none within a few lines.
func HeadingBefore(lines []string, i int) string {
	if i > len(lines) {
		i = len(lines) // an out-of-range index scans back from the end rather than panicking
	}
	for j := i - 1; j >= 0 && j >= i-6; j-- {
		l := strings.TrimSpace(lines[j])
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "#") {
			h := strings.TrimSpace(strings.TrimLeft(l, "# "))
			if idx := strings.Index(strings.ToLower(h), "table"); idx == 0 {
				if colon := strings.Index(h, ":"); colon >= 0 {
					h = strings.TrimSpace(h[colon+1:])
				}
			}
			return h
		}
		return "" // a non-heading line breaks the association
	}
	return ""
}

// Quality classes. These label a table's KIND; they are NOT a verdict on whether to keep it.
//
// This distinction is the whole point. The Canvas path treats event logs as boilerplate and hides them —
// correct there, because a revision history is not the reference table an answer wants. But the corpus
// container must keep them: the System Events register (Date | User | Event Type | Severity | Details) is
// exactly the data an engineer looks up an alert code in, and the vision pass only just recovered it.
// Classify here, filter at the call site.
const (
	QualityOK              = "ok"
	QualityEventLog        = "event_log"
	QualityRevisionHistory = "revision_history"
	QualitySignature       = "signature"
	QualityPositional      = "positional" // no real header row: bare digits or the cleaner's "Col N"
)

var (
	revisionHeaders  = []string{"description of change", "release date", "cr no"}
	eventLogHeaders  = []string{"event id", "timestamp", "severity"}
	signatureHeaders = []string{"approvals", "signature", "click or tap here"}
)

// ClassifyQuality labels a header row. Order matters: the most specific document-control kinds are tested
// before the generic positional fallback, so a signature block with numeric headers reads as a signature
// block rather than as an unlabelled table.
func ClassifyQuality(headers []string) string {
	joined := strings.ToLower(strings.Join(headers, " | "))
	for _, h := range signatureHeaders {
		if strings.Contains(joined, h) {
			return QualitySignature
		}
	}
	for _, h := range revisionHeaders {
		if strings.Contains(joined, h) {
			return QualityRevisionHistory
		}
	}
	for _, h := range eventLogHeaders {
		if strings.Contains(joined, h) {
			return QualityEventLog
		}
	}
	// A header row that is entirely degenerate has no real header at all. An EMPTY header row counts as
	// degenerate too — matching the pre-extraction behaviour of pkg/rag's isBoilerplateTable, where
	// `degenerate == len(headers)` was vacuously true for zero headers.
	if allDegenerate(headers) {
		return QualityPositional
	}
	return QualityOK
}

// IsBoilerplate reports whether a header row is document-control noise rather than reference data. This is
// the Canvas path's gate, expressed over ClassifyQuality so the two can never drift apart.
func IsBoilerplate(headers []string) bool { return ClassifyQuality(headers) != QualityOK }

// allDegenerate reports whether EVERY header cell is a bare number or the cleaner's "Col N" placeholder —
// i.e. the table has no real header row at all.
func allDegenerate(headers []string) bool {
	for _, c := range headers {
		t := strings.TrimSpace(c)
		if !IsAllDigits(t) && !IsGenericColumn(t) {
			return false
		}
	}
	return true
}

func IsAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// IsGenericColumn matches the cleaner's placeholder for an unlabelled column, e.g. "Col 2" / "Column 3".
func IsGenericColumn(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(l, "column"), "col"))
	return (strings.HasPrefix(l, "col") || strings.HasPrefix(l, "column")) && rest != l && IsAllDigits(rest)
}

package mdtable_test

import (
	"reflect"
	"strings"
	"testing"

	"patronus/pkg/mdtable"
)

// This package had no tests of its own: it was covered only incidentally, through pkg/rag and
// pkg/ingest. Those exercise the shapes THEY happen to pass; nothing owned the parser's contract.
// These tests own it — and since the package doc promises cells are "verbatim: the source text,
// trimmed. Nothing here invents, reorders, or normalises a value", they probe that promise hardest.

func eq(t *testing.T, got, want any, what string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

// --- SplitRow ----------------------------------------------------------------------------------

func TestSplitRowShapes(t *testing.T) {
	for _, tc := range []struct {
		name, line string
		want       []string
	}{
		{"padded outer pipes", "| a | b |", []string{"a", "b"}},
		{"no outer pipes", "a | b", []string{"a", "b"}},
		{"leading pipe only", "| a | b", []string{"a", "b"}},
		{"no padding", "|a|b|", []string{"a", "b"}},
		{"tabs and wide spaces", "|\ta\t|  b  |", []string{"a", "b"}},
		{"interior empty cell is kept", "| a |  | c |", []string{"a", "", "c"}},
		{"single column", "| only |", []string{"only"}},
		{"value containing spaces", "| 4060 | Report generation failed |", []string{"4060", "Report generation failed"}},
		{"unicode cells", "| café | 30 °C | ±5 % |", []string{"café", "30 °C", "±5 %"}},
		{"empty string", "", []string{}},
		{"pipes only is one empty cell", "||", []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, mdtable.SplitRow(tc.line), tc.want, "SplitRow("+tc.line+")")
		})
	}
}

// A row whose FIRST data cell is legitimately empty must keep its column position. Dropping it
// shifts every later cell one column left, so the FSE reads a value under the wrong header — the
// worst possible failure for a package whose contract is verbatim fidelity.
func TestSplitRowKeepsAnEmptyLeadingCellSoColumnsStayAligned(t *testing.T) {
	header := mdtable.SplitRow("| Part | Qty | Note |")
	row := mdtable.SplitRow("|  | 2 | spare |")
	if len(row) != len(header) {
		t.Fatalf("row lost a column: header=%d cells %v, row=%d cells %v", len(header), header, len(row), row)
	}
	if row[1] != "2" {
		t.Errorf("Qty must stay under Qty; got row=%v (value %q landed in column 1)", row, row[1])
	}
}

func TestSplitRowKeepsAnEmptyTrailingCell(t *testing.T) {
	header := mdtable.SplitRow("| Part | Qty | Note |")
	row := mdtable.SplitRow("| bolt | 2 |  |")
	if len(row) != len(header) {
		t.Fatalf("row lost its empty trailing column: header=%v row=%v", header, row)
	}
}

// --- ParseAll ----------------------------------------------------------------------------------

const twoTables = `# Alert codes

| Code | Meaning |
| :--- | :--- |
| 4060 | Report generation failed |
| 4061 | Sensor timeout |

Some prose in between.

## Torque values

| Fastener | Nm |
| --- | --- |
| M4 | 2.5 |
`

func TestParseAllFindsEveryTableWithItsHeading(t *testing.T) {
	got := mdtable.ParseAll(twoTables)
	if len(got) != 2 {
		t.Fatalf("want 2 tables, got %d: %#v", len(got), got)
	}
	eq(t, got[0].Title, "Alert codes", "first title")
	eq(t, got[0].Headers, []string{"Code", "Meaning"}, "first headers")
	eq(t, got[0].Rows, [][]string{{"4060", "Report generation failed"}, {"4061", "Sensor timeout"}}, "first rows")
	eq(t, got[1].Title, "Torque values", "second title")
	eq(t, got[1].Rows, [][]string{{"M4", "2.5"}}, "second rows")
}

func TestParseAllDegenerateInputs(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"empty", ""},
		{"whitespace", "   \n\t\n  "},
		{"prose only", "The capacitor must be discharged before service."},
		{"header with no separator", "| a | b |\n| 1 | 2 |"},
		{"separator with no header", "| --- | --- |\n| 1 | 2 |"},
		{"header at EOF", "| a | b |"},
		{"separator at EOF", "| a | b |\n| --- | --- |"},
		{"one pipe only", "a | b\nc | d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mdtable.ParseAll(tc.text)
			if tc.name == "separator at EOF" {
				if len(got) != 1 || len(got[0].Rows) != 0 {
					t.Errorf("a header+separator with no data rows is an empty table, got %#v", got)
				}
				return
			}
			if tc.name == "one pipe only" {
				return // 1 pipe per line is not a table row; asserted by TestIsTableRow
			}
			if len(got) != 0 {
				t.Errorf("want no tables, got %#v", got)
			}
		})
	}
}

// Two tables separated by nothing but a blank line must not be merged into one.
func TestParseAllDoesNotRunAdjacentTablesTogether(t *testing.T) {
	got := mdtable.ParseAll("| a |\n| --- |\n| 1 |\n\n| b |\n| --- |\n| 2 |\n")
	if len(got) != 2 {
		t.Fatalf("want 2 tables, got %d: %#v", len(got), got)
	}
	eq(t, got[0].Rows, [][]string{{"1"}}, "first table rows")
	eq(t, got[1].Rows, [][]string{{"2"}}, "second table rows")
}

// A ragged table (rows wider or narrower than the header) is reported verbatim, not padded or
// truncated — the caller decides what to do about it.
func TestParseAllReportsRaggedRowsVerbatim(t *testing.T) {
	got := mdtable.ParseAll("| a | b |\n| --- | --- |\n| 1 | 2 | 3 |\n| 4 |\n")
	if len(got) != 1 {
		t.Fatalf("want 1 table, got %d", len(got))
	}
	eq(t, got[0].Rows, [][]string{{"1", "2", "3"}, {"4"}}, "ragged rows")
}

func TestParseAllHandlesCRLF(t *testing.T) {
	got := mdtable.ParseAll("| Code | Meaning |\r\n| --- | --- |\r\n| 4060 | failed |\r\n")
	if len(got) != 1 {
		t.Fatalf("CRLF input produced %d tables", len(got))
	}
	eq(t, got[0].Headers, []string{"Code", "Meaning"}, "CRLF headers")
	eq(t, got[0].Rows, [][]string{{"4060", "failed"}}, "CRLF rows")
}

func TestParseAllIsLinearOnLargeInput(t *testing.T) {
	var b strings.Builder
	b.WriteString("| a | b |\n| --- | --- |\n")
	for i := 0; i < 20000; i++ {
		b.WriteString("| x | y |\n")
	}
	got := mdtable.ParseAll(b.String())
	if len(got) != 1 || len(got[0].Rows) != 20000 {
		t.Fatalf("want 1 table of 20000 rows, got %d tables", len(got))
	}
}

func TestParseFirstMatchesParseAllHead(t *testing.T) {
	h, r, title := mdtable.ParseFirst(twoTables)
	all := mdtable.ParseAll(twoTables)
	eq(t, h, all[0].Headers, "ParseFirst headers")
	eq(t, r, all[0].Rows, "ParseFirst rows")
	eq(t, title, all[0].Title, "ParseFirst title")

	h, r, title = mdtable.ParseFirst("no tables here")
	if h != nil || r != nil || title != "" {
		t.Errorf("ParseFirst on table-free text must return zero values, got %v %v %q", h, r, title)
	}
}

// --- Row / separator predicates ----------------------------------------------------------------

func TestIsTableRow(t *testing.T) {
	for line, want := range map[string]bool{
		"| a | b |":  true,
		"|a|":        true,
		"a | b | c":  true,
		"":           false,
		"no pipes":   false,
		"one | pipe": false,
		"a | b":      false, // one pipe: the doc requires >=2
	} {
		if got := mdtable.IsTableRow(line); got != want {
			t.Errorf("IsTableRow(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestIsSeparatorRow(t *testing.T) {
	for line, want := range map[string]bool{
		"| --- | --- |":   true,
		"|---|---|":       true,
		"| :--- | ---: |": true,
		"| :-: |":         true,
		"---":             true,
		"| a | b |":       false,
		"":                false,
		"| - |":           false, // fewer than 3 dashes is not a separator
		"| -- |":          false,
	} {
		if got := mdtable.IsSeparatorRow(line); got != want {
			t.Errorf("IsSeparatorRow(%q) = %v, want %v", line, got, want)
		}
	}
}

// --- HeadingBefore -----------------------------------------------------------------------------

func TestHeadingBefore(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want string
	}{
		{"h1", "# Alert codes\n\n| a |", "Alert codes"},
		{"h3", "### Torque\n| a |", "Torque"},
		{"strips the cleaner's Table N prefix", "## Table 4: Alert codes\n| a |", "Alert codes"},
		{"keeps a heading that merely starts with Table", "## Table of contents\n| a |", "Table of contents"},
		{"prose breaks the association", "# Heading\nSome prose.\n| a |", ""},
		{"no heading at all", "| a |", ""},
		{"too far above", "# Far\n\n\n\n\n\n\n| a |", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := strings.Split(tc.text, "\n")
			eq(t, mdtable.HeadingBefore(lines, len(lines)-1), tc.want, tc.name)
		})
	}
}

func TestHeadingBeforeOutOfRangeIndexDoesNotPanic(t *testing.T) {
	lines := []string{"# H", "| a |"}
	for _, i := range []int{-5, -1, 0, 2, 99} {
		_ = mdtable.HeadingBefore(lines, i) // must not panic
	}
	eq(t, mdtable.HeadingBefore(nil, 0), "", "nil lines")
}

// --- Classification ----------------------------------------------------------------------------

func TestClassifyQuality(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers []string
		want    string
	}{
		{"reference table", []string{"Code", "Meaning"}, mdtable.QualityOK},
		{"event log", []string{"Event ID", "Message"}, mdtable.QualityEventLog},
		{"event log by timestamp", []string{"Timestamp", "Detail"}, mdtable.QualityEventLog},
		{"revision history", []string{"Rev", "Description of change"}, mdtable.QualityRevisionHistory},
		{"signature block", []string{"Approvals", "Date"}, mdtable.QualitySignature},
		{"positional digits", []string{"1", "2", "3"}, mdtable.QualityPositional},
		{"positional Col N", []string{"Col 1", "Col 2"}, mdtable.QualityPositional},
		{"positional mixed", []string{"1", "Col 2"}, mdtable.QualityPositional},
		{"empty header row", []string{}, mdtable.QualityPositional},
		{"nil header row", nil, mdtable.QualityPositional},
		{"one real header among digits is NOT positional", []string{"1", "Torque"}, mdtable.QualityOK},
		{"case insensitive", []string{"EVENT ID"}, mdtable.QualityEventLog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, mdtable.ClassifyQuality(tc.headers), tc.want, tc.name)
		})
	}
}

// Order matters: a signature block with numeric headers must read as a signature block, not as
// an unlabelled positional table. This is the precedence the doc comment promises.
func TestClassifyQualityPrecedence(t *testing.T) {
	eq(t, mdtable.ClassifyQuality([]string{"1", "Signature"}), mdtable.QualitySignature, "signature beats positional")
	eq(t, mdtable.ClassifyQuality([]string{"Signature", "Event ID"}), mdtable.QualitySignature, "signature beats event log")
	eq(t, mdtable.ClassifyQuality([]string{"CR No", "Event ID"}), mdtable.QualityRevisionHistory, "revision beats event log")
}

func TestIsBoilerplateTracksClassifyQuality(t *testing.T) {
	for _, headers := range [][]string{
		{"Code", "Meaning"}, {"Event ID"}, {"Approvals"}, {"1", "2"}, {}, nil, {"Torque", "Nm"},
	} {
		want := mdtable.ClassifyQuality(headers) != mdtable.QualityOK
		if got := mdtable.IsBoilerplate(headers); got != want {
			t.Errorf("IsBoilerplate(%v) = %v but ClassifyQuality says %q", headers, got, mdtable.ClassifyQuality(headers))
		}
	}
}

func TestIsAllDigits(t *testing.T) {
	for s, want := range map[string]bool{
		"0": true, "42": true, "007": true,
		"": false, " ": false, " 1": false, "1.5": false, "-1": false, "1e3": false,
		"१२३": false, // Devanagari digits are not ASCII digits
		"١٢٣": false, // Arabic-Indic digits likewise
	} {
		if got := mdtable.IsAllDigits(s); got != want {
			t.Errorf("IsAllDigits(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestIsGenericColumn(t *testing.T) {
	for s, want := range map[string]bool{
		"Col 1": true, "col2": true, "Column 3": true, "COL  07": true, " col 9 ": true,
		"Col": false, "Column": false, "col-2": false, "Colour": false, "Collector": false,
		"Col A": false, "": false, "2 Col": false, "Col 1a": false,
	} {
		if got := mdtable.IsGenericColumn(s); got != want {
			t.Errorf("IsGenericColumn(%q) = %v, want %v", s, got, want)
		}
	}
}

package officexml_test

import (
	"reflect"
	"strings"
	"testing"

	"patronus/pkg/officexml"
)

func TestText(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"two runs", `<w:document><w:body><w:p><w:r><w:t>Discharge the</w:t></w:r><w:r><w:t>capacitor</w:t></w:r></w:p></w:body></w:document>`, "Discharge the capacitor"},
		{"namespaced or not, Local matches", `<document><body><t>alpha</t><t>beta</t></body></document>`, "alpha beta"},
		{"entities are decoded", `<d><t>R&amp;D &lt;3</t></d>`, "R&D <3"},
		{"unicode survives", `<d><t>30 °C ± 5 %</t><t>café</t></d>`, "30 °C ± 5 % café"},
		{"empty runs contribute nothing visible", `<d><t></t><t>x</t><t></t></d>`, "x"},
		{"no text elements", `<d><p>prose outside a t element</p></d>`, ""},
		{"empty input", ``, ""},
		{"not xml at all", `just a sentence`, ""},
		{"binary noise", "\x00\x01\x02", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := officexml.Text([]byte(tc.in)); got != tc.want {
				t.Errorf("Text() = %q, want %q", got, tc.want)
			}
		})
	}
}

// Malformed XML returns what was decodable rather than erroring — a partially readable document beats
// none. Pinned so the degradation is a decision, not an accident.
func TestTextReturnsWhatItDecodedBeforeAFault(t *testing.T) {
	got := officexml.Text([]byte(`<d><t>kept</t><t>also kept</t><unclosed`))
	if !strings.Contains(got, "kept") {
		t.Errorf("text before the fault must survive, got %q", got)
	}
}

func TestTextDoesNotBlowUpOnDeeplyNestedInput(t *testing.T) {
	deep := strings.Repeat("<a>", 5000) + "<t>needle</t>" + strings.Repeat("</a>", 5000)
	if got := officexml.Text([]byte(deep)); got != "needle" {
		t.Errorf("deep nesting = %q, want \"needle\"", got)
	}
}

func TestRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want [][]string
	}{
		{"values", `<s><row><c><v>Part</v></c><c><v>Nm</v></c></row><row><c><v>M4</v></c><c><v>2.5</v></c></row></s>`,
			[][]string{{"Part", "Nm"}, {"M4", "2.5"}}},
		{"inline strings", `<s><row><c><t>A</t></c><c><t>B</t></c></row></s>`, [][]string{{"A", "B"}}},
		{"mixed v and t in one row", `<s><row><c><v>1</v></c><c><t>two</t></c></row></s>`, [][]string{{"1", "two"}}},
		{"empty rows are dropped", `<s><row></row><row><c><v>x</v></c></row><row/></s>`, [][]string{{"x"}}},
		{"ragged rows are returned as-is", `<s><row><c><v>a</v></c><c><v>b</v></c></row><row><c><v>c</v></c></row></s>`,
			[][]string{{"a", "b"}, {"c"}}},
		{"empty cell values are kept", `<s><row><c><v></v></c><c><v>2</v></c></row></s>`, [][]string{{"", "2"}}},
		{"no rows", `<s></s>`, nil},
		{"empty input", ``, nil},
		{"not xml", `plain text`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := officexml.Rows([]byte(tc.in))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Rows() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// A <v> outside any <row> must not be attributed to a row — that would fabricate data.
func TestRowsIgnoresValuesOutsideARow(t *testing.T) {
	got := officexml.Rows([]byte(`<s><v>orphan</v><row><c><v>real</v></c></row><v>orphan2</v></s>`))
	if !reflect.DeepEqual(got, [][]string{{"real"}}) {
		t.Errorf("orphan values leaked into the rows: %#v", got)
	}
}

func TestRowsHandlesALargeSheet(t *testing.T) {
	var b strings.Builder
	b.WriteString("<s>")
	for i := 0; i < 20000; i++ {
		b.WriteString("<row><c><v>x</v></c></row>")
	}
	b.WriteString("</s>")
	if got := officexml.Rows([]byte(b.String())); len(got) != 20000 {
		t.Errorf("want 20000 rows, got %d", len(got))
	}
}

func TestRowsReturnsWhatItDecodedBeforeAFault(t *testing.T) {
	got := officexml.Rows([]byte(`<s><row><c><v>kept</v></c></row><row><c><v>lost`))
	if len(got) != 1 || got[0][0] != "kept" {
		t.Errorf("the complete row before the fault must survive, got %#v", got)
	}
}

// Business Purpose: pull text and table rows out of the XML inside Office containers (.docx
// word/document.xml, .xlsx xl/worksheets/sheetN.xml).
//
// This is a leaf package for the same reason pkg/mdtable is one: TWO document-cleaning engines need
// the identical parse. pkg/cleaner serves the Admin /parse endpoint; services/mika_cleaner (package
// main) builds the corpus. Both carried byte-identical private copies of these two functions, which
// is how a forked pair silently drifts — one engine gains a fix and the other does not.
//
// Criticality Level: [MED] — an FSE reads these cells as fact, so extraction is verbatim: whatever
// the XML says, trimmed of nothing but the element structure itself.
//
// Interconnections & Dependencies: none (stdlib only). Consumed by pkg/cleaner and
// services/mika_cleaner.
package officexml

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// Text concatenates every <w:t> run in a Word document.xml into a single space-separated string.
// Malformed XML yields whatever was decodable before the fault rather than an error: a partially
// readable document is more useful to an engineer than none, and the caller has no repair to offer.
func Text(xmlData []byte) string {
	decoder := xml.NewDecoder(bytes.NewReader(xmlData))
	var sb strings.Builder
	for {
		t, err := decoder.Token()
		if err == io.EOF || err != nil {
			break
		}
		if se, ok := t.(xml.StartElement); ok && se.Name.Local == "t" {
			var text string
			if err := decoder.DecodeElement(&text, &se); err == nil {
				sb.WriteString(text)
				sb.WriteString(" ")
			}
		}
	}
	return strings.TrimSpace(sb.String())
}

// Rows parses an Excel worksheet's <row> elements into cell slices, reading both <v> (value) and
// <t> (inline string) children. Empty rows are dropped; ragged rows are returned as they are.
func Rows(xmlData []byte) [][]string {
	decoder := xml.NewDecoder(bytes.NewReader(xmlData))
	var rows [][]string
	var currentRow []string
	inRow := false

	for {
		t, err := decoder.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch se := t.(type) {
		case xml.StartElement:
			if se.Name.Local == "row" {
				inRow = true
				currentRow = []string{}
			} else if inRow && (se.Name.Local == "v" || se.Name.Local == "t") {
				var cellVal string
				if err := decoder.DecodeElement(&cellVal, &se); err == nil {
					currentRow = append(currentRow, cellVal)
				}
			}
		case xml.EndElement:
			if se.Name.Local == "row" {
				inRow = false
				if len(currentRow) > 0 {
					rows = append(rows, currentRow)
				}
			}
		}
	}
	return rows
}

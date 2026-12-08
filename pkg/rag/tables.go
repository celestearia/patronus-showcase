// Business Purpose: extract a GROUNDED table from the retrieved context so the client's Canvas can show a real
//
//	table verbatim (a troubleshooting Symptom/Cause/Remedy table, the WI-98 per-instrument settings table, …).
//	The table is parsed straight from a retrieved, cited chunk — never constructed by the model — so a value the
//	FSE reads is exactly what the manual says.
//
// Criticality Level: [MED] — surfaces reference data an FSE may act on; a wrong/boilerplate table would mislead,
//
//	so extraction is verbatim and boilerplate (revision histories, event logs, doc lists) is filtered out.
//
// Interconnections & Dependencies: consumed by answerWith (AnswerResult.Table) → gorag maps it to a
//
//	CanvasDirective{kind:"table"}. Parses the Markdown tables the cleaner emits (pipe-delimited, --- separator).
package rag

import (
	"strings"

	"patronus/pkg/mdtable"
)

// Table is a grounded, verbatim table lifted from a retrieved chunk.
type Table struct {
	Title   string     `json:"title,omitempty"`
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
	Source  string     `json:"source,omitempty"` // document title (provenance)
}

// extractGroundedTable returns the first USEFUL markdown table to surface in the Canvas, or nil. It follows the
// same grounding rule as answer figures: the table comes from the TOP reranked hit's document ONLY — never a
// lower-ranked doc that merely happened to carry a table — and we scan ALL of that document's chunks (via the
// store), not just the chunks that retrieved, because a terse table chunk often under-ranks the prose that
// answered the query. Boilerplate (revision histories, event logs, approval blocks, empty form templates,
// degenerate headers) is skipped. Never fabricates: the cells are exactly the chunk's text.
//
// store may be nil (unit tests that build hits directly): then it falls back to scanning the hits themselves,
// still restricted to the top hit's document when that is known.
func extractGroundedTable(store *Store, hits []Hit) *Table {
	if len(hits) == 0 {
		return nil
	}
	topDoc := hits[0].DocID
	if store != nil {
		if t := store.FirstUsefulTableForDoc(topDoc); t != nil {
			return t
		}
	}
	for i := range hits {
		h := &hits[i]
		if h.Source == "document.figure" || (topDoc != "" && h.DocID != topDoc) {
			continue
		}
		for _, t := range parseMarkdownTables(h.Text) {
			if tableIsUseful(t) {
				t.Source = strings.TrimSpace(h.Title)
				return &t
			}
		}
	}
	return nil
}

// FirstUsefulTableForDoc scans every non-figure chunk of docID (in row/document order) and returns the first
// non-boilerplate markdown table found anywhere in it, or nil. This is how the Canvas finds a reagents/recipe/
// settings table that lives in a chunk the query did not rank — a read-only, top-doc-scoped lookup mirroring
// FiguresNearVec. Parsing ALL tables per chunk matters: one chunk can hold an approval block (skipped) followed
// by the reagents table (kept).
//
// BUSINESS PURPOSE: surface a real reference table for the document the answer is about. CRITICALITY: LOW
// (read-only, best-effort; a wrong table would only mislead, so selection is verbatim + boilerplate-filtered).
func (s *Store) FirstUsefulTableForDoc(docID string) *Table {
	if docID == "" {
		return nil
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		if r.DocID != docID || r.Source == "document.figure" {
			continue
		}
		for _, t := range parseMarkdownTables(r.Text) {
			if tableIsUseful(t) {
				t.Source = strings.TrimSpace(r.Title)
				return &t
			}
		}
	}
	return nil
}

// tableIsUseful reports whether a parsed table is worth surfacing: a real header row (>=2 cells), at least one
// data row, and not document-control boilerplate.
func tableIsUseful(t Table) bool {
	return len(t.Headers) >= 2 && len(t.Rows) > 0 && !isBoilerplateTable(t.Headers)
}

// The Markdown parsing and header classification below now live in pkg/mdtable, a leaf package, because
// pkg/ingest needs the same parser for the doc_tables container and pkg/rag already imports pkg/ingest
// (clarify.go) — so the parser cannot live here without an import cycle. These thin wrappers keep the
// call sites and tests in this package unchanged.

func parseMarkdownTables(text string) []Table {
	parsed := mdtable.ParseAll(text)
	if len(parsed) == 0 {
		return nil // callers distinguish "no tables" from an empty slice; preserve the pre-refactor nil
	}
	out := make([]Table, 0, len(parsed))
	for _, t := range parsed {
		out = append(out, Table{Title: t.Title, Headers: t.Headers, Rows: t.Rows})
	}
	return out
}

func parseMarkdownTable(text string) (headers []string, rows [][]string, title string) {
	return mdtable.ParseFirst(text)
}

func isBoilerplateTable(headers []string) bool { return mdtable.IsBoilerplate(headers) }

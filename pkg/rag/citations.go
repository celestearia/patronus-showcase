// Citation + provenance-label construction — 1:1 port of citations.py.
//
// BUSINESS PURPOSE: turn retrieved chunks into (a) the per-chunk provenance tag the LLM sees, and
// (b) structured citations for the UI — a case cites as a Salesforce source, a document by its title.
// CRITICALITY: MED.
package rag

import "strings"

// Citation is one structured, de-duplicated source reference (the worker→gateway contract shape).
type Citation struct {
	Ref        string `json:"ref"`
	Label      string `json:"label"`
	SourceType string `json:"source_type"`
}

// SourceLabel is the provenance tag prefixed to a chunk in the LLM context: "[Case N] " for a case,
// "[Doc: Title] " for a document, "" when neither (defensive). Exact port of source_label.
func SourceLabel(h Hit) string {
	if case_ := strings.TrimSpace(h.CaseNumber); case_ != "" {
		return "[Case " + case_ + "] "
	}
	if title := strings.TrimSpace(h.Title); title != "" {
		return "[Doc: " + title + "] "
	}
	return ""
}

// BuildCitations produces structured citations across cases AND documents, de-duplicated and
// order-stable. A case cites by number (Salesforce); a document by title (manual). Hits with neither
// are skipped. Exact port of build_citations (insertion-ordered like Python's dict.setdefault).
func BuildCitations(hits []Hit) []Citation {
	seen := map[string]bool{}
	var out []Citation
	for _, h := range hits {
		if case_ := strings.TrimSpace(h.CaseNumber); case_ != "" {
			key := "case:" + case_
			if !seen[key] {
				seen[key] = true
				out = append(out, Citation{Ref: case_, Label: "Case " + case_, SourceType: "salesforce"})
			}
			continue
		}
		if title := strings.TrimSpace(h.Title); title != "" {
			ref := strings.TrimSpace(h.DocID)
			if ref == "" {
				ref = title
			}
			key := "doc:" + ref
			if !seen[key] {
				seen[key] = true
				out = append(out, Citation{Ref: ref, Label: title, SourceType: "manual"})
			}
		}
	}
	return out
}

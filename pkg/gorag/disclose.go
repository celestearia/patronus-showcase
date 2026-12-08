package gorag

// Document disclosure + download resolution on the Go-native path (no worker).
//
// BUSINESS PURPOSE: a cited document must present as itself in the right panel — its title, type, and a working
// download — instead of a raw doc_id + "worker unavailable". Both resolve from the loaded snapshot (each chunk
// row carries DocID / Title / URI). CRITICALITY: MED — read-only over in-memory rows. DEPENDS ON: rag.Store
// rows, pkg/llm disclosure types.
import (
	"context"
	"strings"

	"patronus/pkg/llm"
)

// DiscloseEntity satisfies llm.EntityDiscloser for the Go-native runtime. A cited document is disclosed as its
// title + type (the client renders the download link itself from Kind/ID); a cited case as its title + the
// Case / Account / Instrument / Summary facts pulled from the snapshot. Unknown kinds return ErrEntityNotFound.
func (r *Runtime) DiscloseEntity(ctx context.Context, entityType, ref string) (llm.DisclosureData, error) {
	switch entityType {
	case "document":
		return r.discloseDocument(ref)
	case "case":
		return r.discloseCase(ref)
	case "email":
		return r.discloseEmail(ctx, ref)
	default:
		return llm.DisclosureData{}, llm.ErrEntityNotFound
	}
}

// discloseEmail builds an email preview from the separate email corpus: its subject (title) + the sender as
// "John S." + date (parsed from the "## Overview" block) and a reflex-scrubbed body excerpt. The sender's
// address is never shown (scrubbed at ingest) and the excerpt is omitted if the reflex scrub is unavailable,
// so no unredacted PII is ever surfaced. ErrEntityNotFound if no email carries that doc_id.
func (r *Runtime) discloseEmail(ctx context.Context, ref string) (llm.DisclosureData, error) {
	head := r.emailHeadChunk(docIDOf(ref)) // thread head → subject + the thread's primary sender/date
	if head == nil {
		return llm.DisclosureData{}, llm.ErrEntityNotFound
	}
	meta := parseEmailMeta(head.Title, head.Text)
	facts := []llm.DisclosureFact{{Label: "From", Value: meta.From}}
	if meta.Date != "" {
		facts = append(facts, llm.DisclosureFact{Label: "Date", Value: meta.Date})
	}
	// Excerpt comes from the MATCHED chunk — the message the answer actually referenced — not the thread's
	// latest message; falls back to the head when the ref is thread-level (no "#chunk" suffix).
	excerptSrc := head
	if matched := r.emailChunkByID(ref); matched != nil {
		excerptSrc = matched
	}
	return llm.DisclosureData{
		ID:      ref,
		Kind:    "email",
		Title:   meta.Subject,
		Facts:   facts,
		Excerpt: r.scrubEmailExcerpt(ctx, excerptSrc.Text),
	}, nil
}

func (r *Runtime) discloseDocument(ref string) (llm.DisclosureData, error) {
	title := r.documentTitle(ref)
	if title == "" {
		return llm.DisclosureData{}, llm.ErrEntityNotFound
	}
	return llm.DisclosureData{
		ID:    ref,
		Kind:  "document",
		Title: title,
		Facts: []llm.DisclosureFact{{Label: "Type", Value: documentType(title)}},
	}, nil
}

// discloseCase builds a case preview from the case's snapshot chunks: its title + the Case / Account /
// Instrument / Summary facts (parsed from the "Account: X | Instrument: Y" metadata line + the Description
// section). ErrEntityNotFound if no chunk carries the case number.
func (r *Runtime) discloseCase(ref string) (llm.DisclosureData, error) {
	var title, body string
	for i := range r.store.Rows {
		row := &r.store.Rows[i]
		if row.Source != "salesforce.case" || row.CaseNumber != ref {
			continue
		}
		if title == "" {
			title = strings.TrimSpace(row.Title)
		}
		if body == "" {
			body = row.Text
		}
		if title != "" && body != "" {
			break
		}
	}
	if title == "" && body == "" {
		return llm.DisclosureData{}, llm.ErrEntityNotFound
	}
	facts := []llm.DisclosureFact{{Label: "Case", Value: ref}}
	if account := caseField(body, "Account"); account != "" {
		facts = append(facts, llm.DisclosureFact{Label: "Account", Value: account})
	}
	if instrument := caseField(body, "Instrument"); instrument != "" {
		facts = append(facts, llm.DisclosureFact{Label: "Instrument", Value: instrument})
	}
	if summary := caseSummary(body); summary != "" {
		facts = append(facts, llm.DisclosureFact{Label: "Summary", Value: summary})
	}
	if title == "" {
		title = "Case " + ref
	}
	return llm.DisclosureData{ID: ref, Kind: "case", Title: title, Facts: facts}, nil
}

// caseField pulls a value out of a case's "Account: X | Instrument: Y" metadata line ("" if absent).
func caseField(body, label string) string {
	for _, line := range strings.Split(body, "\n") {
		for _, part := range strings.Split(line, "|") {
			if after, ok := strings.CutPrefix(strings.TrimSpace(part), label+":"); ok {
				return strings.TrimSpace(after)
			}
		}
	}
	return ""
}

// caseSummary returns a one-line, rune-truncated snippet of the case's Description section ("" if absent).
func caseSummary(body string) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if !strings.EqualFold(strings.TrimSpace(line), "## Description") {
			continue
		}
		for _, next := range lines[i+1:] {
			if s := strings.TrimSpace(next); s != "" && !strings.HasPrefix(s, "#") {
				if runes := []rune(s); len(runes) > 200 {
					return strings.TrimSpace(string(runes[:200])) + "…"
				}
				return s
			}
		}
	}
	return ""
}

// ResolveDocument maps a document ref (doc_id) to its local source path (the snapshot's uri) for the download
// fallback. ok=false when ref is not a known document.
func (r *Runtime) ResolveDocument(ref string) (string, bool) {
	for i := range r.store.Rows {
		if r.store.Rows[i].DocID == ref {
			if uri := strings.TrimSpace(r.store.Rows[i].URI); uri != "" {
				return uri, true
			}
		}
	}
	return "", false
}

// documentTitle returns the title carried by the document's text chunks, or "" if ref is not a known document
// (a figure-only ref has no text row and is treated as unknown).
func (r *Runtime) documentTitle(ref string) string {
	for i := range r.store.Rows {
		if r.store.Rows[i].DocID == ref && r.store.Rows[i].Source == "document" {
			if title := strings.TrimSpace(r.store.Rows[i].Title); title != "" {
				return title
			}
		}
	}
	return ""
}

// documentType derives a human badge from the title (the source path is never exposed).
func documentType(title string) string {
	lower := strings.ToLower(title)
	switch {
	case strings.Contains(lower, "operating manual"), strings.Contains(lower, "operation manual"):
		return "Operating Manual"
	case strings.Contains(lower, "calibration"):
		return "Calibration Procedure"
	case strings.Contains(lower, "work instruction") || strings.HasPrefix(lower, "wi-"):
		return "Work Instruction"
	case strings.Contains(lower, "handbook"):
		return "Handbook"
	case strings.Contains(lower, "training"):
		return "Training Material"
	default:
		return "Document"
	}
}

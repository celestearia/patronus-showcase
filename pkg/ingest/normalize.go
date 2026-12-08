// Document normalization — a Go port of chunk.py's sibling normalize.normalize_document (the document
// path; the salesforce case path is deferred).
//
// BUSINESS PURPOSE: collapse a cleaned Markdown document (from services/mika_cleaner) into a
// NormalizedDoc: title from the leading H1, boilerplate sections stripped, emails scrubbed, a stable
// doc_id from the source filename.
//
// GOTCHA (why this isn't a regex port): Python strips the boilerplate blocks with lookahead regexes
// (`(?=^##\s|\Z)`), which Go's RE2 does NOT support. So the section stripping is reimplemented as
// lookahead-free line parsing — parity-tested against the Python output on the real corpus.
// CRITICALITY: HIGH (defines the exact text that gets embedded). Zero dependencies.
package ingest

import (
	"regexp"
	"strings"
)

// NormalizedDoc mirrors the Python dataclass fields the ingest loop needs.
type NormalizedDoc struct {
	ID     string
	Source string
	Title  string
	Text   string
	URI    string
}

var emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)

// dropSection reports whether an H2 heading names a boilerplate block to strip, matching the three
// Python regexes: "Document Overview" (exact), "Visual Assets…", "Metadata & Document Attributes…".
func dropSection(heading string) bool {
	h := strings.TrimSpace(heading)
	return h == "Document Overview" ||
		strings.HasPrefix(h, "Visual Assets") ||
		strings.HasPrefix(h, "Metadata & Document Attributes")
}

// NormalizeDocument collapses cleaned markdown into a NormalizedDoc. `clean` scrubs emails.
func NormalizeDocument(markdown, sourcePath string, clean bool) NormalizedDoc {
	title := docTitle(markdown, sourcePath)
	body := stripOverview(markdown)
	text := body
	if clean {
		text = emailRe.ReplaceAllString(body, "[email]")
	}
	stem := fileStem(sourcePath)
	return NormalizedDoc{
		ID:     "doc:" + slug(stem),
		Source: "document",
		Title:  title,
		Text:   strings.TrimSpace("# " + title + "\n" + text),
		URI:    sourcePath,
	}
}

// docTitle returns the first `# ` heading's text, else the filename stem. Mirrors _doc_title.
func docTitle(markdown, sourcePath string) string {
	for _, line := range strings.Split(markdown, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "# ") {
			return strings.TrimSpace(s[2:])
		}
	}
	return fileStem(sourcePath)
}

// stripOverview drops the boilerplate H2 sections and any leading H1, keeping H2+ content. Lookahead-free
// equivalent of _strip_overview: walk lines; when an H2 opens a drop-section, skip until the next H2.
func stripOverview(markdown string) string {
	var kept []string
	dropping := false
	for _, line := range strings.Split(markdown, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "## ") { // an H2 boundary re-decides whether we're in a drop-section
			dropping = dropSection(s[3:])
			if dropping {
				continue
			}
		}
		if dropping {
			continue
		}
		kept = append(kept, line)
	}
	// Drop the leading H1 line(s) — re-added by the caller as the title. Matches Python's filter of
	// lines whose stripped form starts with "# " (H1 only; "## " does not match "# ").
	var out []string
	for _, line := range kept {
		if strings.HasPrefix(strings.TrimSpace(line), "# ") {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func slug(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "document"
	}
	return s
}

func fileStem(path string) string {
	name := path
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[:i]
	}
	return name
}

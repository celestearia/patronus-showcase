package gorag

// Email metadata + PII-safe display helpers for the escalation and email-disclosure paths.
//
// BUSINESS PURPOSE: past-correspondence emails carry From/To/Date/Subject inside the chunk text as a markdown
// "## Overview" block (ingest never split them into columns). To present an escalated answer AS an email — and
// to disclose who wrote it — the gateway parses that block and renders the sender PII-safely: first name +
// last initial only ("John S."), never the address (already scrubbed to "[email]" at ingest).
// CRITICALITY: MED — read-only string parsing; a miss degrades to "Unknown sender" / no metadata, never a leak.
// DEPENDS ON: the ingest Overview format — "- **From:** Name <[email]>", "- **Date:** <ISO8601>".

import "strings"

// emailMeta is the PII-safe, display-ready metadata for one email.
type emailMeta struct {
	Subject string // the subject (the title with its "Email: " prefix stripped)
	From    string // the sender as "John S." — first name + last initial, never an address
	Date    string // the send date, trimmed to the calendar day
}

// parseEmailMeta builds display metadata from an email chunk's title + text. Subject comes from the title;
// From/Date are read from the "## Overview" block. Every field fails soft to a safe default.
func parseEmailMeta(title, text string) emailMeta {
	return emailMeta{
		Subject: emailSubject(title),
		From:    abbreviateName(senderName(overviewField(text, "From"))),
		Date:    emailDate(overviewField(text, "Date")),
	}
}

// emailSubject strips the "Email: " prefix the ingest prepends to the title.
func emailSubject(title string) string {
	s := strings.TrimSpace(title)
	for _, p := range []string{"Email: ", "email: "} {
		if after, ok := strings.CutPrefix(s, p); ok {
			s = strings.TrimSpace(after)
			break
		}
	}
	if s == "" {
		return "(no subject)"
	}
	return s
}

// overviewField pulls one "- **Label:** value" row out of the markdown Overview block ("" if absent).
func overviewField(text, label string) string {
	needle := "**" + label + ":**"
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, needle); i >= 0 {
			return strings.TrimSpace(line[i+len(needle):])
		}
	}
	return ""
}

// senderName keeps only the display name from a "Name <addr>" From value, dropping the (already-scrubbed)
// address. "N/A", a bare "[email]", or empty => "" (the caller shows "Unknown sender").
func senderName(from string) string {
	from = strings.TrimSpace(from)
	if i := strings.Index(from, "<"); i >= 0 {
		from = strings.TrimSpace(from[:i]) // "Name <addr>" -> "Name"
	}
	from = strings.Trim(from, "\"' ")
	if from == "" || strings.EqualFold(from, "N/A") || strings.EqualFold(from, "[email]") {
		return ""
	}
	return from
}

// abbreviateName renders a person as first name + last initial ("Alicia Roig-Merino" -> "Alicia R."), the
// agreed PII-minimizing display form. A "Last, First" value is normalized first; a single token is kept as is
// (no surname to reduce); an empty value becomes "Unknown sender".
func abbreviateName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Unknown sender"
	}
	// "Panchal, Omkar" (surname-first) -> first="Omkar", last="Panchal".
	if comma := strings.Index(name, ","); comma >= 0 {
		last := strings.TrimSpace(name[:comma])
		first := firstToken(strings.TrimSpace(name[comma+1:]))
		if first != "" && last != "" {
			return first + " " + surnameInitial(last)
		}
	}
	fields := strings.Fields(name)
	if len(fields) == 1 {
		return fields[0] // a single token (mononym/handle): nothing to reduce
	}
	return fields[0] + " " + surnameInitial(fields[len(fields)-1])
}

func firstToken(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

// surnameInitial returns the uppercased first letter of a surname + "." (handles a leading non-letter rune
// defensively; "" if the surname has no usable rune).
func surnameInitial(surname string) string {
	for _, r := range surname {
		return strings.ToUpper(string(r)) + "."
	}
	return ""
}

// emailDate trims the timestamp to the calendar date for a compact display ("2025-08-18T17:58:18+00:00" ->
// "2025-08-18"). Empty / "N/A" => "".
func emailDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "N/A") {
		return ""
	}
	if i := strings.IndexAny(raw, "T "); i > 0 {
		return raw[:i]
	}
	return raw
}

// emailBody returns the message content after the "## Overview" metadata block — the text an excerpt is drawn
// from. Falls back to the whole text if the Overview marker is absent.
func emailBody(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "## Overview" {
			continue
		}
		j := i + 1
		// Skip the Overview's "- **Label:** value" rows, blank lines, and any following section heading
		// (e.g. "## Message") so the excerpt starts at the actual prose body.
		for j < len(lines) {
			t := strings.TrimSpace(lines[j])
			if t == "" || strings.HasPrefix(t, "- **") || strings.HasPrefix(t, "#") {
				j++
				continue
			}
			break
		}
		return strings.TrimSpace(strings.Join(lines[j:], "\n"))
	}
	return strings.TrimSpace(text)
}

// docIDOf strips a chunk suffix ("doc:ost-32#2" -> "doc:ost-32"); a ref with no "#" is returned unchanged.
func docIDOf(ref string) string {
	if i := strings.Index(ref, "#"); i >= 0 {
		return ref[:i]
	}
	return ref
}

// truncateRunes bounds a string to n runes (not bytes), appending an ellipsis when it cuts.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

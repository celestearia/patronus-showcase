package gorag

import (
	"strings"
	"testing"
)

func TestAbbreviateName(t *testing.T) {
	cases := map[string]string{
		"John Smith":            "John S.",
		"Alicia Roig-Merino":    "Alicia R.",
		"Jean-Pierre Dupont":    "Jean-Pierre D.",
		"Élodie Martin":         "Élodie M.", // unicode first letter uppercases
		"Panchal, Omkar Vikram": "Omkar P.",  // surname-first (comma) form
		"o'brien, sean":         "sean O.",   // comma form, initial uppercased
		"Madonna":               "Madonna",   // single token: nothing to reduce
		"":                      "Unknown sender",
		"   ":                   "Unknown sender",
		"Acme Salesforce":       "Acme S.", // org: rule applied uniformly (PII-safe, documented)
	}
	for in, want := range cases {
		if got := abbreviateName(in); got != want {
			t.Errorf("abbreviateName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSenderName_DropsAddressAndScrubbed(t *testing.T) {
	cases := map[string]string{
		"Alicia Roig-Merino <[email]>": "Alicia Roig-Merino",
		"Acme Salesforce <[email]>":    "Acme Salesforce",
		"[email] <[email]>":            "", // display name itself scrubbed → no name
		"[email]":                      "",
		"N/A":                          "",
		"":                             "",
	}
	for in, want := range cases {
		if got := senderName(in); got != want {
			t.Errorf("senderName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEmailDate_TrimsToCalendarDay(t *testing.T) {
	cases := map[string]string{
		"2025-08-18T17:58:18+00:00": "2025-08-18",
		"2025-08-18 17:58:18":       "2025-08-18",
		"2025-08-18":                "2025-08-18",
		"N/A":                       "",
		"":                          "",
	}
	for in, want := range cases {
		if got := emailDate(in); got != want {
			t.Errorf("emailDate(%q) = %q, want %q", in, got, want)
		}
	}
}

const sampleEmail = `# Email: RE: Acme Software upgrade
## Overview
- **From:** Alicia Roig-Merino <[email]>
- **To:** [email]
- **Date:** 2025-08-18T17:58:18+00:00
- **Message-ID:** <[id]>

Hi team, a new software version release does not affect the logs on the instrument.
Best regards,
Alicia`

func TestParseEmailMeta_RealChunk(t *testing.T) {
	meta := parseEmailMeta("Email: RE: Acme Software upgrade", sampleEmail)
	if meta.Subject != "RE: Acme Software upgrade" {
		t.Errorf("subject = %q", meta.Subject)
	}
	if meta.From != "Alicia R." { // abbreviated, address dropped
		t.Errorf("from = %q, want %q", meta.From, "Alicia R.")
	}
	if meta.Date != "2025-08-18" {
		t.Errorf("date = %q", meta.Date)
	}
}

func TestParseEmailMeta_MissingFromAndDate(t *testing.T) {
	meta := parseEmailMeta("Email: (no subject)", "## Overview\n- **From:** N/A\n\nbody only")
	if meta.Subject != "(no subject)" {
		t.Errorf("subject = %q", meta.Subject)
	}
	if meta.From != "Unknown sender" {
		t.Errorf("from = %q, want 'Unknown sender'", meta.From)
	}
	if meta.Date != "" {
		t.Errorf("date = %q, want empty", meta.Date)
	}
}

func TestEmailBody_StripsOverview(t *testing.T) {
	body := emailBody(sampleEmail)
	if body == "" || !strings.Contains(body, "does not affect the logs") {
		t.Errorf("body should carry the content after Overview, got %q", body)
	}
	if strings.Contains(body, "**From:**") || strings.Contains(body, "Message-ID") {
		t.Errorf("body must not carry the Overview metadata, got %q", body)
	}
	// Regression: a long-header email carries a "## Message" section heading before the prose; the excerpt
	// must start at the prose, not the heading.
	withMsg := "## Overview\n- **From:** X <[email]>\n- **To:** a, b, c\n\n## Message\n\nThe actual body text here."
	if got := emailBody(withMsg); got != "The actual body text here." {
		t.Errorf("emailBody should skip the ## Message heading, got %q", got)
	}
	// No Overview marker → the whole text is the body (fail-open).
	if got := emailBody("just a plain line"); got != "just a plain line" {
		t.Errorf("emailBody(no-overview) = %q", got)
	}
	if got := emailBody(""); got != "" {
		t.Errorf("emailBody(empty) = %q", got)
	}
}

func TestDocIDOf(t *testing.T) {
	if got := docIDOf("doc:ost-32#2"); got != "doc:ost-32" {
		t.Errorf("docIDOf(chunk) = %q, want doc:ost-32", got)
	}
	if got := docIDOf("doc:ost-32"); got != "doc:ost-32" {
		t.Errorf("docIDOf(doc) = %q, want doc:ost-32", got)
	}
	if got := docIDOf(""); got != "" {
		t.Errorf("docIDOf(empty) = %q", got)
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("abc", 5); got != "abc" { // under budget: unchanged
		t.Errorf("got %q", got)
	}
	if got := truncateRunes("abcdef", 3); got != "abc…" {
		t.Errorf("got %q, want 'abc…'", got)
	}
	// multi-byte runes are counted as runes, not bytes (no mid-rune cut)
	if got := truncateRunes("héllo wörld", 5); got != "héllo…" {
		t.Errorf("got %q, want 'héllo…'", got)
	}
}

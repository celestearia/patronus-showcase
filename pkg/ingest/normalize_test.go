package ingest

import (
	"strings"
	"testing"
)

func TestStripOverviewDropsBoilerplateSections(t *testing.T) {
	md := strings.Join([]string{
		"# The Title",
		"",
		"## Document Overview",
		"internal path: /secret/foo.pdf",
		"",
		"## Content & Text Body",
		"Reset the clock in Settings.",
		"",
		"## Visual Assets & Ollama Vision Analysis",
		"image123.png",
		"",
		"## Metadata & Document Attributes",
		"pdfimages: kept 7",
	}, "\n")
	d := NormalizeDocument(md, "/x/The_Title.md", true)
	if d.Title != "The Title" {
		t.Errorf("title = %q", d.Title)
	}
	if strings.Contains(d.Text, "internal path") || strings.Contains(d.Text, "image123") ||
		strings.Contains(d.Text, "pdfimages") {
		t.Errorf("boilerplate leaked into text:\n%s", d.Text)
	}
	if !strings.Contains(d.Text, "Reset the clock") || !strings.Contains(d.Text, "## Content & Text Body") {
		t.Errorf("content section (with its H2) should survive:\n%s", d.Text)
	}
	// the single leading H1 is dropped from the body and re-added as the "# Title" prefix (exactly once)
	if strings.Count(d.Text, "# The Title") != 1 {
		t.Errorf("title should appear exactly once as the prefix:\n%s", d.Text)
	}
}

func TestSlugAndDocID(t *testing.T) {
	d := NormalizeDocument("# Rev 2.0 (DRAFT)!!", "/docs/MAN_20009__Packaging_v1.0.md", true)
	// underscores/dots/spaces are all non-[a-z0-9] -> collapsed to single dashes (matches Python slug).
	if d.ID != "doc:man-20009-packaging-v1-0" {
		t.Errorf("doc_id derives from the filename stem, got %q", d.ID)
	}
}

func TestEmailScrub(t *testing.T) {
	d := NormalizeDocument("# T\n\n## Body\ncontact a.b@example.com now", "/x/t.md", true)
	if strings.Contains(d.Text, "@example.com") || !strings.Contains(d.Text, "[email]") {
		t.Errorf("email not scrubbed: %q", d.Text)
	}
}

func TestTitleFallsBackToFilename(t *testing.T) {
	d := NormalizeDocument("no heading here\n\njust body", "/x/Fallback_Name.md", true)
	if d.Title != "Fallback_Name" {
		t.Errorf("title should fall back to the filename stem, got %q", d.Title)
	}
}

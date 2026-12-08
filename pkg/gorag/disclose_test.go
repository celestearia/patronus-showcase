package gorag

import (
	"context"
	"errors"
	"strings"
	"testing"

	"patronus/pkg/llm"
	"patronus/pkg/rag"
)

// docStore builds a Runtime over a hand-made snapshot for the disclosure/resolver tests (no embed/gen needed).
func docStore(rows ...rag.Hit) *Runtime { return &Runtime{store: &rag.Store{Rows: rows}} }

// A document ref discloses as itself: title from a text row + a type badge. The title comes from a "document"
// row, never a figure row.
func TestDiscloseEntity_Document(t *testing.T) {
	rt := docStore(
		rag.Hit{DocID: "doc:vine", Source: "document.figure", Title: "Arbor Vine Operating Manual", Text: "a wiring photo"},
		rag.Hit{DocID: "doc:vine", Source: "document", Title: "Arbor Vine Operating Manual", Text: "Powering on the system"},
	)
	got, err := rt.DiscloseEntity(context.Background(), "document", "doc:vine")
	if err != nil {
		t.Fatalf("disclose: %v", err)
	}
	if got.Kind != "document" || got.ID != "doc:vine" {
		t.Errorf("kind/id: %q %q", got.Kind, got.ID)
	}
	if got.Title != "Arbor Vine Operating Manual" {
		t.Errorf("title: %q", got.Title)
	}
	if len(got.Facts) != 1 || got.Facts[0].Value != "Operating Manual" {
		t.Errorf("want a single Operating Manual type fact, got %+v", got.Facts)
	}
	if len(got.Sections) != 0 {
		t.Errorf("no excerpt sections should be emitted, got %+v", got.Sections)
	}
}

// Unknown ref, a non-document kind, a figure-only doc (no text row → no title), and an empty kind all fail
// closed with ErrEntityNotFound — the client shows a clean "not available" state, never a fabricated panel.
func TestDiscloseEntity_FailsClosed(t *testing.T) {
	rt := docStore(
		rag.Hit{DocID: "doc:known", Source: "document", Title: "Handbook", Text: "intro"},
		rag.Hit{DocID: "doc:figonly", Source: "document.figure", Title: "Figures Only", Text: "photo"}, // no text row
	)
	cases := []struct{ kind, ref string }{
		{"document", "doc:missing"}, // unknown ref
		{"case", "doc:known"},       // a case ref with no matching case chunk
		{"document", "doc:figonly"}, // figure-only doc yields no title
		{"", "doc:known"},           // empty kind
	}
	for _, tc := range cases {
		if _, err := rt.DiscloseEntity(context.Background(), tc.kind, tc.ref); !errors.Is(err, llm.ErrEntityNotFound) {
			t.Errorf("DiscloseEntity(%q,%q) = %v, want ErrEntityNotFound", tc.kind, tc.ref, err)
		}
	}
}

// ResolveDocument maps a doc_id to its source uri and rejects the unknown / whitespace-uri cases (so the
// download handler doesn't try to serve a bogus path).
func TestResolveDocument(t *testing.T) {
	rt := docStore(
		rag.Hit{DocID: "doc:vine", Source: "document", URI: "services/mika_cleaner/artifacts/Vine.md"},
		rag.Hit{DocID: "doc:blank", Source: "document", URI: "   "},
	)
	if uri, ok := rt.ResolveDocument("doc:vine"); !ok || uri != "services/mika_cleaner/artifacts/Vine.md" {
		t.Errorf("known doc: got %q ok=%v", uri, ok)
	}
	if _, ok := rt.ResolveDocument("doc:missing"); ok {
		t.Error("unknown doc must resolve ok=false")
	}
	if _, ok := rt.ResolveDocument("doc:blank"); ok {
		t.Error("whitespace-only uri must resolve ok=false")
	}
}

func TestDocumentType(t *testing.T) {
	cases := map[string]string{
		"CFL-2 Arbor Vine Operating Manual": "Operating Manual",
		"Flow Cell Calibration Procedure":   "Calibration Procedure",
		"WI-1234 Replace the Pinch Valve":   "Work Instruction",
		"work instruction: swap board":      "Work Instruction",
		"FTSE Handbook":                     "Handbook",
		"Field Training Update":             "Training Material",
		"Random Attachment 60100":           "Document",
		"":                                  "Document",
	}
	for title, want := range cases {
		if got := documentType(title); got != want {
			t.Errorf("documentType(%q) = %q, want %q", title, got, want)
		}
	}
}

// A cited case discloses as its title + Case / Account / Instrument / Summary facts (parsed from the case's
// snapshot chunks); an unknown case number fails closed.
func TestDiscloseEntity_Case(t *testing.T) {
	rt := docStore(
		rag.Hit{Source: "salesforce.case", CaseNumber: "00003398",
			Title: "Case 00003398: Aspen boot failure",
			Text: "# Case 00003398: Aspen boot failure\nAccount: Sinobay biotech | Instrument: SN 613\n\n" +
				"## Description\nThe Aspen would not boot after a CMOS battery swap.\n\n## Resolution\nReseated the SBC."},
		rag.Hit{Source: "document", DocID: "doc:x", Title: "A Manual", Text: "unrelated"}, // must not match
	)
	got, err := rt.DiscloseEntity(context.Background(), "case", "00003398")
	if err != nil {
		t.Fatalf("disclose case: %v", err)
	}
	if got.Kind != "case" || got.ID != "00003398" || got.Title != "Case 00003398: Aspen boot failure" {
		t.Errorf("kind/id/title: %q %q %q", got.Kind, got.ID, got.Title)
	}
	facts := map[string]string{}
	for _, f := range got.Facts {
		facts[f.Label] = f.Value
	}
	if facts["Case"] != "00003398" || facts["Account"] != "Sinobay biotech" || facts["Instrument"] != "SN 613" {
		t.Errorf("case facts wrong: %+v", got.Facts)
	}
	if !strings.Contains(facts["Summary"], "would not boot") {
		t.Errorf("summary should snippet the Description, got %q", facts["Summary"])
	}
	if _, err := rt.DiscloseEntity(context.Background(), "case", "99999999"); !errors.Is(err, llm.ErrEntityNotFound) {
		t.Errorf("unknown case should be ErrEntityNotFound, got %v", err)
	}
}

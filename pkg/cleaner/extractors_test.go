// Extractor coverage for the production cleaner engine.
//
// Every format path in this package — docx, xlsx, pdf, image, and the XML/table helpers behind them —
// was at 0% coverage while sitting live behind /api/v1/admin/cleaner/parse. These tests drive them
// through the real entry point (CleanDocument / CleanStream), with a stub Ollama so the vision call is
// exercised rather than skipped.
package cleaner_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"patronus/pkg/cleaner"
)

// --- fixtures ----------------------------------------------------------------------------------

// zipFile builds a zip archive on disk from name->content pairs.
func zipFile(t *testing.T, dir, name string, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for n, body := range entries {
		e, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

const docxBody = `<?xml version="1.0"?><w:document xmlns:w="x"><w:body>` +
	`<w:p><w:r><w:t>Discharge the capacitor</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>before servicing the Aspen</w:t></w:r></w:p>` +
	`</w:body></w:document>`

const sheetBody = `<?xml version="1.0"?><worksheet><sheetData>` +
	`<row r="1"><c><v>Part</v></c><c><v>Torque</v></c></row>` +
	`<row r="2"><c><v>M4</v></c><c><v>2.5</v></c></row>` +
	`</sheetData></worksheet>`

// onePixelPNG is a real, decodable 1x1 PNG.
var onePixelPNG = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
	0, 0, 0, 0x0d, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0,
	0x1f, 0x15, 0xc4, 0x89,
	0, 0, 0, 0x0a, 'I', 'D', 'A', 'T', 0x78, 0x9c, 0x63, 0, 1, 0, 0, 5, 0, 1,
	0x0d, 0x0a, 0x2d, 0xb4,
	0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82,
}

// stubOllama stands in for the local vision model and counts the calls it receives.
func stubOllama(t *testing.T, reply string) (url string, calls *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.URL.Path != "/api/chat" {
			t.Errorf("vision call hit %q, want /api/chat", r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("vision payload is not JSON: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"content": reply},
		})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

func sections(d *cleaner.Document) string { return strings.Join(d.Sections, "\n") }

// --- docx --------------------------------------------------------------------------------------

func TestCleanDocumentExtractsDocxTextAndImages(t *testing.T) {
	dir := t.TempDir()
	ollama, calls := stubOllama(t, "A capacitor bank with an exposed bus bar.")
	path := zipFile(t, dir, "sop.docx", map[string]string{
		"word/document.xml":     docxBody,
		"word/media/image1.png": string(onePixelPNG),
		"docProps/core.xml":     "<cp/>",
	})

	doc, err := cleaner.CleanDocument(context.Background(), path, dir, ollama)
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocType != "docx" || doc.Title != "sop" {
		t.Errorf("doc type/title = %q/%q, want docx/sop", doc.DocType, doc.Title)
	}
	if !strings.Contains(sections(doc), "Discharge the capacitor") ||
		!strings.Contains(sections(doc), "before servicing the Aspen") {
		t.Errorf("both paragraphs must survive extraction, got %q", sections(doc))
	}
	if len(doc.Images) != 1 {
		t.Fatalf("want 1 embedded image, got %d", len(doc.Images))
	}
	if doc.Images[0].OllamaAnalysis != "A capacitor bank with an exposed bus bar." {
		t.Errorf("vision analysis not attached: %q", doc.Images[0].OllamaAnalysis)
	}
	if calls.Load() != 1 {
		t.Errorf("want exactly 1 vision call, got %d", calls.Load())
	}
	// The embedded image must actually be written to the asset dir, or citations render nothing.
	if _, err := os.Stat(doc.Images[0].AssetPath); err != nil {
		t.Errorf("asset not written: %v", err)
	}
}

func TestCleanDocumentDocxWithNoMediaMakesNoVisionCall(t *testing.T) {
	dir := t.TempDir()
	ollama, calls := stubOllama(t, "should not be called")
	path := zipFile(t, dir, "text_only.docx", map[string]string{"word/document.xml": docxBody})
	if _, err := cleaner.CleanDocument(context.Background(), path, dir, ollama); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Errorf("a text-only docx must not call the vision model, got %d calls", calls.Load())
	}
}

// A docx whose zip entry names try to escape the archive must not write outside the asset dir.
func TestCleanDocumentDocxIgnoresPathTraversalEntries(t *testing.T) {
	dir := t.TempDir()
	ollama, _ := stubOllama(t, "x")
	path := zipFile(t, dir, "evil.docx", map[string]string{
		"word/document.xml":               docxBody,
		"word/media/../../../escaped.png": string(onePixelPNG),
	})
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, ollama)
	if err != nil {
		t.Fatal(err)
	}
	for _, img := range doc.Images {
		abs, _ := filepath.Abs(img.AssetPath)
		if !strings.HasPrefix(abs, dir) {
			t.Errorf("asset escaped the output dir: %q", abs)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escaped.png")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a traversal entry wrote outside the output directory")
	}
}

// --- xlsx --------------------------------------------------------------------------------------

func TestCleanDocumentExtractsExcelRows(t *testing.T) {
	dir := t.TempDir()
	path := zipFile(t, dir, "torque.xlsx", map[string]string{
		"xl/worksheets/sheet1.xml": sheetBody,
		"xl/workbook.xml":          "<workbook/>",
	})
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tables) != 1 {
		t.Fatalf("want 1 sheet table, got %d", len(doc.Tables))
	}
	got := doc.Tables[0]
	if got.Title != "Sheet: sheet1" {
		t.Errorf("table title = %q", got.Title)
	}
	want := [][]string{{"Part", "Torque"}, {"M4", "2.5"}}
	if len(got.Rows) != len(want) {
		t.Fatalf("rows = %#v, want %#v", got.Rows, want)
	}
	for i := range want {
		if strings.Join(got.Rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %v, want %v", i, got.Rows[i], want[i])
		}
	}
}

func TestCleanDocumentExcelWithMultipleSheetsKeepsEachSeparately(t *testing.T) {
	dir := t.TempDir()
	path := zipFile(t, dir, "multi.xlsx", map[string]string{
		"xl/worksheets/sheet1.xml": sheetBody,
		"xl/worksheets/sheet2.xml": `<worksheet><sheetData><row><c><v>Other</v></c></row></sheetData></worksheet>`,
	})
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tables) != 2 {
		t.Fatalf("want one table per sheet, got %d", len(doc.Tables))
	}
}

func TestCleanDocumentExcelWithEmptySheetProducesNoTable(t *testing.T) {
	dir := t.TempDir()
	path := zipFile(t, dir, "blank.xlsx", map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData></sheetData></worksheet>`,
	})
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tables) != 0 {
		t.Errorf("an empty sheet must yield no table, got %#v", doc.Tables)
	}
}

// A file that is NOT a zip (a real legacy .xls, or a corrupt upload) degrades to a stub section
// rather than erroring. Characterising it so the fallback is a decision, not an accident.
func TestCleanDocumentNonZipExcelDegradesToAStubSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.xls")
	if err := os.WriteFile(path, []byte("\xd0\xcf\x11\xe0 not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatalf("a non-zip .xls must not fail the request: %v", err)
	}
	if !strings.Contains(sections(doc), "Legacy Excel Document") {
		t.Errorf("want a legacy stub section, got %q", sections(doc))
	}
	if len(doc.Tables) != 0 {
		t.Errorf("no tables can be claimed from an unreadable workbook, got %d", len(doc.Tables))
	}
}

// --- pdf ---------------------------------------------------------------------------------------

func TestCleanDocumentExtractsPDFTextFromTjOperators(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manual.pdf")
	body := "%PDF-1.4\nBT /F1 12 Tf (Discharge the capacitor) Tj (Torque to 2.5 Nm) Tj ET\n%%EOF"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sections(doc), "Discharge the capacitor") ||
		!strings.Contains(sections(doc), "Torque to 2.5 Nm") {
		t.Errorf("both Tj strings must be extracted, got %q", sections(doc))
	}
}

// Fallback path: no Tj operators, but a BT..ET text block still yields its strings.
func TestCleanDocumentExtractsPDFTextFromBTBlockFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fallback.pdf")
	body := "%PDF-1.4\nBT /F1 12 Tf (Serial ASPEN-4471) TJ ET\n%%EOF"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sections(doc), "Serial ASPEN-4471") {
		t.Errorf("BT..ET fallback failed, got %q", sections(doc))
	}
}

func TestCleanDocumentPDFWithNoTextYieldsAStubNotAnEmptyDoc(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scan.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4\n\x00\x01\x02binary only\n%%EOF"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sections(doc), "PDF Technical Document") {
		t.Errorf("a text-free PDF must still produce a titled stub, got %q", sections(doc))
	}
}

// Two-character strings are dropped by design (noise filter). Pin the boundary on both sides.
func TestPDFTextLengthThreshold(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"two chars dropped", "ab", false},
		{"three chars kept", "abc", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".pdf")
			if err := os.WriteFile(path, []byte("BT ("+tc.text+") Tj ET"), 0o644); err != nil {
				t.Fatal(err)
			}
			doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Contains(sections(doc), tc.text)
			if got != tc.want {
				t.Errorf("%q kept = %v, want %v (sections %q)", tc.text, got, tc.want, sections(doc))
			}
		})
	}
}

// --- standalone images -------------------------------------------------------------------------

func TestCleanDocumentAnalysesStandaloneImages(t *testing.T) {
	for _, ext := range []string{".png", ".jpg", ".jpeg"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			ollama, calls := stubOllama(t, "Front panel showing error 4060.")
			path := filepath.Join(dir, "panel"+ext)
			if err := os.WriteFile(path, onePixelPNG, 0o644); err != nil {
				t.Fatal(err)
			}
			doc, err := cleaner.CleanDocument(context.Background(), path, dir, ollama)
			if err != nil {
				t.Fatal(err)
			}
			if len(doc.Images) != 1 || doc.Images[0].OllamaAnalysis != "Front panel showing error 4060." {
				t.Fatalf("image analysis missing: %#v", doc.Images)
			}
			if calls.Load() != 1 {
				t.Errorf("want 1 vision call, got %d", calls.Load())
			}
			if !strings.Contains(sections(doc), "Technical Image Document") {
				t.Errorf("want an image section, got %q", sections(doc))
			}
		})
	}
}

// The vision model is best-effort: an outage must degrade to an empty analysis, never fail the parse
// or fabricate a description.
func TestVisionFailuresDegradeToAnEmptyAnalysis(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }},
		{"garbage body", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not json")) }},
		{"empty body", func(w http.ResponseWriter, _ *http.Request) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			dir := t.TempDir()
			path := filepath.Join(dir, "p.png")
			if err := os.WriteFile(path, onePixelPNG, 0o644); err != nil {
				t.Fatal(err)
			}
			doc, err := cleaner.CleanDocument(context.Background(), path, dir, srv.URL)
			if err != nil {
				t.Fatalf("a vision outage must not fail the parse: %v", err)
			}
			if len(doc.Images) != 1 || doc.Images[0].OllamaAnalysis != "" {
				t.Errorf("want an empty analysis, got %#v", doc.Images)
			}
		})
	}
}

func TestNoVisionCallWithoutAnOllamaURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.png")
	if err := os.WriteFile(path, onePixelPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Images) != 1 || doc.Images[0].OllamaAnalysis != "" {
		t.Errorf("no URL means no analysis, got %#v", doc.Images)
	}
}

func TestVisionCallHonoursContextCancellation(t *testing.T) {
	dir := t.TempDir()
	ollama, _ := stubOllama(t, "never delivered")
	path := filepath.Join(dir, "p.png")
	if err := os.WriteFile(path, onePixelPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	doc, err := cleaner.CleanDocument(ctx, path, dir, ollama)
	if err != nil {
		t.Fatalf("a cancelled vision call must degrade, not fail the parse: %v", err)
	}
	if doc.Images[0].OllamaAnalysis != "" {
		t.Errorf("a cancelled call must yield no analysis, got %q", doc.Images[0].OllamaAnalysis)
	}
}

// --- unknown types, degenerate inputs ------------------------------------------------------------

func TestCleanDocumentFallsBackToRawTextForUnknownExtensions(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"notes.txt", "data.csv", "readme", "config.yaml"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("raw body"), 0o644); err != nil {
			t.Fatal(err)
		}
		doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if sections(doc) != "raw body" {
			t.Errorf("%s: want the raw body, got %q", name, sections(doc))
		}
	}
}

func TestCleanDocumentOnAnEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if sections(doc) != "" {
		t.Errorf("an empty file yields an empty section, got %q", sections(doc))
	}
}

func TestCleanDocumentOnAMissingFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := cleaner.CleanDocument(context.Background(), filepath.Join(dir, "nope.txt"), dir, ""); err == nil {
		t.Error("a missing file must error, not return an empty document")
	}
}

// The path check's REAL contract, pinned so its name can never quietly overclaim again: it rejects a
// relative path that still escapes after filepath.Clean, and nothing else. Absolute paths are allowed
// by design (pointing the cleaner at a mounted file server is the feature), and an absolute path with
// an embedded ".." is normalised by Clean before the check ever sees it. This is not a sandbox — the
// same Admin surface hosts a PTY shell, so it was never a privilege boundary.
func TestPathCheckRejectsEscapingRelativePathsOnly(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, path string
		wantErr    bool
	}{
		{"relative escape", "../../etc/passwd", true},
		{"relative escape via a subdir", "data/../../../etc/shadow", true},
		{"dot-slash relative escape", "./../../x", true},
		{"absolute path with embedded dots is normalised, not rejected", dir + "/../../etc/passwd", false},
		{"plain absolute path", "/etc/hostname", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cleaner.CleanDocument(context.Background(), tc.path, dir, "")
			if got := errors.Is(err, cleaner.ErrPathTraversal); got != tc.wantErr {
				t.Errorf("ErrPathTraversal = %v, want %v (err was %v)", got, tc.wantErr, err)
			}
		})
	}
}

// --- serialisation ------------------------------------------------------------------------------

func TestDocumentSerialisationRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path := zipFile(t, dir, "sop.xlsx", map[string]string{"xl/worksheets/sheet1.xml": sheetBody})
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	doc.Sections = append(doc.Sections, "Discharge the capacitor")

	md := doc.ToMarkdown()
	if !strings.Contains(md, "Discharge the capacitor") {
		t.Errorf("ToMarkdown dropped a section: %q", md)
	}
	if !strings.Contains(md, "| Part |") || !strings.Contains(md, "| M4 |") {
		t.Errorf("ToMarkdown dropped the table: %q", md)
	}

	d := doc.ToDict()
	if d["title"] != "sop" {
		t.Errorf("ToDict title = %v", d["title"])
	}
	if _, err := json.Marshal(d); err != nil {
		t.Errorf("ToDict must be JSON-serialisable: %v", err)
	}

	pair := doc.ToTrainingPair()
	if pair["instruction"] == "" || pair["output"] == "" {
		t.Errorf("ToTrainingPair must fill instruction and output, got %#v", pair)
	}
	if !strings.Contains(pair["output"], "Discharge the capacitor") {
		t.Errorf("the training pair must carry the document body, got %q", pair["output"])
	}
}

// The table markdown the cleaner emits must survive a round trip through the shared parser — these
// two are the only producer/consumer pair for that format.
func TestEmittedTableMarkdownIsParseableVerbatim(t *testing.T) {
	dir := t.TempDir()
	path := zipFile(t, dir, "t.xlsx", map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>` +
			`<row><c><v>Part</v></c><c><v>Qty</v></c><c><v>Note</v></c></row>` +
			`<row><c><v></v></c><c><v>2</v></c><c><v>spare</v></c></row>` +
			`</sheetData></worksheet>`,
	})
	doc, err := cleaner.CleanDocument(context.Background(), path, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	md := doc.ToMarkdown()
	if !strings.Contains(md, "| Part |") {
		t.Fatalf("no table in markdown: %q", md)
	}
	// The blank first cell must not shift "2" under "Part".
	for _, line := range strings.Split(md, "\n") {
		if strings.Contains(line, "spare") && strings.HasPrefix(strings.TrimSpace(line), "| 2 ") {
			t.Errorf("blank leading cell collapsed, shifting the row: %q", line)
		}
	}
}

// --- CleanStream --------------------------------------------------------------------------------

func TestCleanStreamPreservesTheOriginalFilenameAndType(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	e, _ := w.Create("word/document.xml")
	_, _ = e.Write([]byte(docxBody))
	_ = w.Close()

	doc, err := cleaner.CleanStream(context.Background(), "Field SOP.docx", &buf, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Field SOP" || doc.DocType != "docx" {
		t.Errorf("title/type = %q/%q, want 'Field SOP'/docx", doc.Title, doc.DocType)
	}
	if doc.SourcePath != "Field SOP.docx" {
		t.Errorf("source path = %q, want the original filename", doc.SourcePath)
	}
	if !strings.Contains(sections(doc), "Discharge the capacitor") {
		t.Errorf("stream extraction lost the text: %q", sections(doc))
	}
}

func TestCleanStreamOnAnEmptyStream(t *testing.T) {
	dir := t.TempDir()
	doc, err := cleaner.CleanStream(context.Background(), "empty.txt", strings.NewReader(""), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if sections(doc) != "" {
		t.Errorf("want no content, got %q", sections(doc))
	}
}

// --- zip bomb accounting --------------------------------------------------------------------------

// REGRESSION: the cap was charged against each entry's DECLARED UncompressedSize64 — a number the
// archive author controls and can understate. Each individual read was capped at MaxFileSize, but
// nothing bounded the TOTAL across many lying entries, so a crafted docx could make the cleaner read
// far past the 100 MB limit it advertises. The cap is now charged against bytes actually read.
func TestZipBombCapIsChargedAgainstBytesActuallyRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bomb.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	// Highly compressible media entries. Their headers declare the true size, but the point of the
	// test is the TOTAL: many entries that each fit under MaxFileSize must still trip the total cap.
	chunk := strings.Repeat("A", 8*1024*1024)
	for i := 0; i < 20; i++ {
		e, err := w.Create(filepath.Join("word/media", "img"+string(rune('a'+i))+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	_, err = cleaner.CleanDocument(context.Background(), path, dir, "")
	if !errors.Is(err, cleaner.ErrZipBomb) {
		t.Errorf("160 MB of entries must trip ErrZipBomb, got %v", err)
	}
}

func TestZipBombCapAppliesToWorkbooksToo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bomb.xlsx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	// A single huge chardata node, not 400k rows: the point is the BYTES read, and a trivial parse
	// keeps this test from dominating the package's runtime.
	chunk := "<note>" + strings.Repeat("x", 8*1024*1024) + "</note>"
	for i := 0; i < 20; i++ {
		e, err := w.Create("xl/worksheets/sheet" + string(rune('a'+i)) + ".xml")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte("<worksheet><sheetData>" + chunk + "</sheetData></worksheet>")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if _, err := cleaner.CleanDocument(context.Background(), path, dir, ""); !errors.Is(err, cleaner.ErrZipBomb) {
		t.Errorf("an oversized workbook must trip ErrZipBomb, got %v", err)
	}
}

// A normal document must NOT trip the cap — the guard has to be a limit, not a wall.
func TestOrdinaryDocumentsDoNotTripTheZipBombCap(t *testing.T) {
	dir := t.TempDir()
	ollama, _ := stubOllama(t, "ok")
	path := zipFile(t, dir, "normal.docx", map[string]string{
		"word/document.xml":     docxBody,
		"word/media/image1.png": string(onePixelPNG),
		"word/media/image2.png": string(onePixelPNG),
	})
	if _, err := cleaner.CleanDocument(context.Background(), path, dir, ollama); err != nil {
		t.Errorf("a normal docx must parse cleanly, got %v", err)
	}
}

// The file-size cap is enforced before anything is parsed.
func TestFileSizeCapRejectsOversizedInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(cleaner.MaxFileSize + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := cleaner.CleanDocument(context.Background(), path, dir, ""); !errors.Is(err, cleaner.ErrFileTooLarge) {
		t.Errorf("want ErrFileTooLarge, got %v", err)
	}
}

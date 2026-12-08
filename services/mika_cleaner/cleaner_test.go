// Tests for the document cleaner's text extraction. All fixtures are SYNTHETIC (generated here) —
// no real Mika/customer documents are read, so the suite is safe to run anywhere.
package main

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// makeSyntheticPDF builds a minimal, valid PDF whose single content stream is FlateDecode-compressed
// and shows bodyText. Because the text is zlib-compressed, it does NOT appear in the raw bytes — which
// is exactly why the old raw-regex scraper produced garbage and why a real parser is required.
func makeSyntheticPDF(t *testing.T, bodyText string) []byte {
	t.Helper()
	content := fmt.Sprintf("BT /F1 24 Tf 72 700 Td (%s) Tj ET", bodyText)
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write([]byte(content)); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	compressed := zbuf.Bytes()

	var buf bytes.Buffer
	offsets := make([]int, 6)
	w := func(s string) { buf.WriteString(s) }

	w("%PDF-1.4\n")
	offsets[1] = buf.Len()
	w("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	offsets[2] = buf.Len()
	w("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	offsets[3] = buf.Len()
	w("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>\nendobj\n")
	offsets[4] = buf.Len()
	w("4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")
	offsets[5] = buf.Len()
	w(fmt.Sprintf("5 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", len(compressed)))
	buf.Write(compressed)
	w("\nendstream\nendobj\n")
	xrefOff := buf.Len()
	w("xref\n0 6\n")
	w("0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		w(fmt.Sprintf("%010d 00000 n \n", offsets[i]))
	}
	w("trailer\n<< /Size 6 /Root 1 0 R >>\n")
	w(fmt.Sprintf("startxref\n%d\n%%%%EOF\n", xrefOff))
	return buf.Bytes()
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write temp %s: %v", name, err)
	}
	return path
}

func TestExtractPDFTextDecodesFlateStream(t *testing.T) {
	t.Parallel()
	// Repetitive + long enough that flate emits a COMPRESSED block (not a stored one), so the plaintext is
	// genuinely absent from the raw bytes — a short incompressible string is stored verbatim by Go 1.27's flate.
	body := "Reseat the SBC board Patronus RAG. " + strings.Repeat("Reseat the SBC board and reboot the instrument. ", 6)
	pdfBytes := makeSyntheticPDF(t, body)

	// The plaintext must be absent from the raw bytes (it's compressed) — the crux the old scraper missed.
	if bytes.Contains(pdfBytes, []byte(body)) {
		t.Fatal("fixture invalid: body text must be compressed, not present in raw PDF bytes")
	}

	text, err := extractPDFText(writeTemp(t, "doc.pdf", pdfBytes))
	if err != nil {
		t.Fatalf("extractPDFText: %v", err)
	}
	if !strings.Contains(text, "Reseat the SBC board") {
		t.Fatalf("decoded text missing expected body; got %q", text)
	}
	// And it must be clean text, not binary garbage.
	if !looksLikeText([]byte(text)) {
		t.Fatalf("extracted text is not clean: %q", text)
	}
}

func TestCleanDocumentPDFYieldsReadableSection(t *testing.T) {
	t.Parallel()
	path := writeTemp(t, "guide.pdf", makeSyntheticPDF(t, "Abort the run before the next pulse"))
	doc, err := CleanDocument(path, t.TempDir(), "")
	if err != nil {
		t.Fatalf("CleanDocument: %v", err)
	}
	if len(doc.Sections) == 0 || !strings.Contains(strings.Join(doc.Sections, " "), "Abort the run") {
		t.Fatalf("PDF section not extracted: %#v", doc.Sections)
	}
}

func TestExtractPDFTextWithinTimesOut(t *testing.T) {
	t.Parallel()
	// A parse that overruns the cap (simulating a form PDF that loops the parser) must return a
	// timeout error and no text, so the batch can placeholder it and move on rather than hang.
	slow := func(string) (string, error) {
		time.Sleep(200 * time.Millisecond)
		return "late", nil
	}
	text, err := extractPDFTextWithin("x.pdf", 20*time.Millisecond, slow)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if text != "" {
		t.Fatalf("timed-out extraction must return no text, got %q", text)
	}
}

func TestExtractPDFTextWithinReturnsFastResult(t *testing.T) {
	t.Parallel()
	fast := func(string) (string, error) { return "quick text", nil }
	text, err := extractPDFTextWithin("x.pdf", time.Second, fast)
	if err != nil || text != "quick text" {
		t.Fatalf("fast parse should pass through: text=%q err=%v", text, err)
	}
}

func TestExtractPDFMalformedIsErrorNotPanic(t *testing.T) {
	t.Parallel()
	// Random bytes with a .pdf name must return an error (recovered), never panic or emit garbage.
	path := writeTemp(t, "bad.pdf", []byte("%PDF-1.4\nthis is not a real pdf \x00\x01\x02\xff\xfe"))
	text, err := extractPDFText(path)
	if err == nil {
		t.Fatal("expected an error for a malformed PDF")
	}
	if text != "" {
		t.Fatalf("malformed PDF must yield no text, got %q", text)
	}

	// Through CleanDocument, a malformed PDF becomes a placeholder section, not binary garbage.
	doc, err := CleanDocument(path, t.TempDir(), "")
	if err != nil {
		t.Fatalf("CleanDocument should not fail on a bad PDF: %v", err)
	}
	if !strings.Contains(strings.Join(doc.Sections, " "), "no extractable text layer") {
		t.Fatalf("bad PDF should placeholder, got %#v", doc.Sections)
	}
}

// makeSyntheticPptx builds a zip with the given slide texts as ppt/slides/slideN.xml (<a:t> nodes).
func makeSyntheticPptx(t *testing.T, slideTexts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, text := range slideTexts {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		xml := fmt.Sprintf(`<?xml version="1.0"?><p:sld xmlns:a="a" xmlns:p="p"><p:cSld><p:spTree><a:t>%s</a:t></p:spTree></p:cSld></p:sld>`, text)
		if _, err := f.Write([]byte(xml)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestExtractPptxOrdersSlidesNumerically(t *testing.T) {
	t.Parallel()
	// slide10 must come after slide2 (numeric, not lexical).
	path := writeTemp(t, "deck.pptx", makeSyntheticPptx(t, map[string]string{
		"ppt/slides/slide1.xml":  "First networking example",
		"ppt/slides/slide2.xml":  "Second example",
		"ppt/slides/slide10.xml": "Tenth example",
	}))
	doc := &Document{Title: "deck", Metadata: map[string]string{}}
	if err := extractPptxDocument(path, doc, t.TempDir(), ""); err != nil {
		t.Fatalf("extractPptxDocument: %v", err)
	}
	joined := strings.Join(doc.Sections, "\n")
	for _, want := range []string{"First networking example", "Second example", "Tenth example"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing slide text %q in %q", want, joined)
		}
	}
	if i1, i2, i10 := strings.Index(joined, "First"), strings.Index(joined, "Second"), strings.Index(joined, "Tenth"); !(i1 < i2 && i2 < i10) {
		t.Fatalf("slides out of order: first=%d second=%d tenth=%d", i1, i2, i10)
	}
}

func TestLooksLikeText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   []byte
		want bool
	}{
		{"plain ascii", []byte("Reseat the SBC board and check the SSD LED."), true},
		{"utf8 prose", []byte("Réinitialiser l'instrument — étape 1."), true},
		{"binary blob", []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x03, 0x00, 0x89, 0x50, 0x4e}, false},
		{"empty", []byte{}, false},
		{"mostly nulls", bytes.Repeat([]byte{0x00}, 100), false},
	}
	for _, tc := range cases {
		if got := looksLikeText(tc.in); got != tc.want {
			t.Errorf("%s: looksLikeText = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDefaultBranchPlaceholdersBinaryDoc(t *testing.T) {
	t.Parallel()
	// A legacy .doc (binary, no handler) must become a placeholder — never dumped as garbage bytes.
	binary := append([]byte{0xd0, 0xcf, 0x11, 0xe0}, bytes.Repeat([]byte{0x00, 0x01, 0xff}, 200)...)
	doc, err := CleanDocument(writeTemp(t, "legacy.doc", binary), t.TempDir(), "")
	if err != nil {
		t.Fatalf("CleanDocument: %v", err)
	}
	joined := strings.Join(doc.Sections, " ")
	if !strings.Contains(joined, "Unsupported Document") {
		t.Fatalf("binary .doc should placeholder, got %#v", doc.Sections)
	}
	if looksLikeText(binary) {
		t.Fatal("sanity: the binary fixture should not look like text")
	}
}

func TestReflowText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, in, want string
	}{
		// Joins: true mid-sentence wraps (next line starts lowercase, prev not terminated).
		{"prose wrap", "the electroporation\nprocess starts here", "the electroporation process starts here"},
		{"wrap after comma", "set the voltage,\ncurrent, and pulse", "set the voltage, current, and pulse"},
		{"three-line wrap", "power down the\ninstrument before\nremoving the cover", "power down the instrument before removing the cover"},
		{"de-hyphenation", "engage the electro-\nporation chamber", "engage the electroporation chamber"},
		{"wrapped bullet text", "- configure the\nvoltage settings", "- configure the voltage settings"},
		// Preserved: intentional line structure must NOT collapse.
		{"menu list (uppercase)", "Undo -- Ctrl+Z\nRedo -- Ctrl+Y\nCopy -- Ctrl+C", "Undo -- Ctrl+Z\nRedo -- Ctrl+Y\nCopy -- Ctrl+C"},
		{"numbered steps", "1. First step\n2. Second step", "1. First step\n2. Second step"},
		{"terminal period", "Reseat the board.\nThen reboot the unit", "Reseat the board.\nThen reboot the unit"},
		{"colon precedes list", "Required tools:\ntorque wrench", "Required tools:\ntorque wrench"},
		{"table row", "| Voltage | 500 |\nnominal reading", "| Voltage | 500 |\nnominal reading"},
		{"markdown heading", "# Operation\nprocedure follows", "# Operation\nprocedure follows"},
		{"ALL CAPS heading", "OPERATION MANUAL\nprocedure begins here", "OPERATION MANUAL\nprocedure begins here"},
		{"identifier split (digit next)", "CFL-\n2 attachment", "CFL-\n2 attachment"},
		{"proper-noun continuation kept safe", "manufactured by\nAcme Inc", "manufactured by\nAcme Inc"},
		{"blank line paragraph", "first paragraph text\n\nsecond paragraph text", "first paragraph text\n\nsecond paragraph text"},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reflowText(c.in); got != c.want {
				t.Fatalf("reflowText(%q)\n got  %q\n want %q", c.in, got, c.want)
			}
		})
	}
}

func TestStripPageNoise(t *testing.T) {
	t.Parallel()
	// 4 pages sharing a running header/footer, each with a "Page N of 4" marker and unique body text.
	pages := []string{
		"Acme Confidential\nIntroduction to the system\nPage 1 of 4",
		"Acme Confidential\nInstall the electrode assembly\nPage 2 of 4",
		"Acme Confidential\nCalibrate the pressure sensor\nPage 3 of 4",
		"Acme Confidential\nRun the self test\nPage 4 of 4",
	}
	got := stripPageNoise(pages)
	if strings.Contains(got, "Acme Confidential") {
		t.Errorf("running header not stripped:\n%s", got)
	}
	if strings.Contains(got, "Page 1 of 4") || strings.Contains(got, "of 4") {
		t.Errorf("page marker not stripped:\n%s", got)
	}
	for _, body := range []string{"Install the electrode assembly", "Calibrate the pressure sensor", "Run the self test"} {
		if !strings.Contains(got, body) {
			t.Errorf("body content lost: %q not in\n%s", body, got)
		}
	}
}

func TestPageMarkerRE(t *testing.T) {
	t.Parallel()
	drop := []string{"Page 3 of 7", "page 3 of 7", "Page 12", "3 of 7", "  Page 1 of 10  "}
	keep := []string{"see page 3 of the manual", "Page setup instructions", "3 of the 7 valves", "Chapter 3"}
	for _, s := range drop {
		if !pageMarkerRE.MatchString(s) {
			t.Errorf("should drop as page marker: %q", s)
		}
	}
	for _, s := range keep {
		if pageMarkerRE.MatchString(s) {
			t.Errorf("should KEEP (real content): %q", s)
		}
	}
}

func TestDropPageMarkers(t *testing.T) {
	t.Parallel()
	got := dropPageMarkers("Install the pump.\nPage 3 of 7\nThen close the valve.\nsee page 3 of the manual")
	if strings.Contains(got, "Page 3 of 7") {
		t.Errorf("standalone marker not dropped: %q", got)
	}
	for _, keep := range []string{"Install the pump.", "Then close the valve.", "see page 3 of the manual"} {
		if !strings.Contains(got, keep) {
			t.Errorf("content lost: %q not in %q", keep, got)
		}
	}
}

func TestStripPageNoiseEmpty(t *testing.T) {
	t.Parallel()
	if got := stripPageNoise(nil); got != "" {
		t.Errorf("empty input must yield empty (fall back to Go parser), got %q", got)
	}
}

func TestNormalizeTypography(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in, want string }{
		{"fi ligature", "the ﬁled record", "the filed record"},
		{"fl ligature", "workﬂow diagram", "workflow diagram"},
		{"ff/ffi/ffl", "staﬀ, eﬃcient, shuﬄe", "staff, efficient, shuffle"},
		{"nbsp to space", "500 mL", "500 mL"},
		{"smart quotes", "“don’t”", "\"don't\""},
		{"en dash range", "5–10 mL", "5-10 mL"},
		{"em dash spaced (no word merge)", "power—then wait", "power - then wait"},
		{"micro sign preserved", "100 µL", "100 µL"},
		{"ascii untouched", "plain ascii text", "plain ascii text"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := normalizeTypography(c.in); got != c.want {
				t.Fatalf("normalizeTypography(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestNormalizeExtractedTextDeligaturesThenReflows(t *testing.T) {
	t.Parallel()
	// A ligature-starting continuation must de-ligature to ASCII AND then rejoin the wrapped sentence.
	got := normalizeExtractedText("the document is\nﬁled with QA")
	if !strings.Contains(got, "the document is filed with QA") {
		t.Fatalf("ligature continuation not deligatured+reflowed: %q", got)
	}
}

func TestReflowTextIsIdempotent(t *testing.T) {
	t.Parallel()
	in := "power down the\ninstrument then\nreseat the board.\nNew sentence here\n\n- a bullet that\nwraps once"
	once := reflowText(in)
	if twice := reflowText(once); once != twice {
		t.Fatalf("not idempotent:\n once=%q\n twice=%q", once, twice)
	}
}

func TestNormalizeExtractedTextReflowsWraps(t *testing.T) {
	t.Parallel()
	// End-to-end through the normalizer: a wrapped sentence rejoins; a real paragraph break survives.
	got := normalizeExtractedText("calibrate the pressure\nsensor and re-run\nthe self test.\n\nNext procedure")
	if !strings.Contains(got, "calibrate the pressure sensor and re-run the self test.") {
		t.Fatalf("wrap not reflowed: %q", got)
	}
	if !strings.Contains(got, "\n\nNext procedure") {
		t.Fatalf("paragraph break lost: %q", got)
	}
}

func TestNormalizeExtractedTextDropsControlBytes(t *testing.T) {
	t.Parallel()
	got := normalizeExtractedText("Reseat\x00 the\x07 SBC\n\n\n\nboard   now")
	if strings.ContainsAny(got, "\x00\x07") {
		t.Fatalf("control bytes survived: %q", got)
	}
	if strings.Contains(got, "\n\n\n") {
		t.Fatalf("blank-line runs not collapsed: %q", got)
	}
	if strings.Contains(got, "board   now") {
		t.Fatalf("space runs not collapsed: %q", got)
	}
}

// TestExtractLegacyDoc converts a SYNTHETIC .doc (made via textutil from plain text) and asserts the
// body is recovered — not the "Unsupported Document" placeholder. Skips where no converter exists.
func TestExtractLegacyDoc(t *testing.T) {
	if _, err := exec.LookPath("textutil"); err != nil {
		t.Skip("no legacy-doc converter (textutil) on PATH")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("Calibration procedure for the Arbor Aspen.\nStep 1: power down."), 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(dir, "legacy.doc")
	if out, err := exec.Command("textutil", "-convert", "doc", "-output", docPath, src).CombinedOutput(); err != nil {
		t.Fatalf("textutil make .doc: %v %s", err, out)
	}
	doc := &Document{Metadata: map[string]string{}}
	if err := extractLegacyDoc(docPath, doc); err != nil {
		t.Fatal(err)
	}
	body := strings.Join(doc.Sections, "\n")
	if !strings.Contains(body, "Calibration procedure") || !strings.Contains(body, "Arbor Aspen") {
		t.Errorf("converted body missing expected text: %q", body)
	}
	if strings.Contains(body, "Unsupported Document") {
		t.Error("should have converted, not fallen back to the placeholder")
	}
}

// TestLooksLikeProseRejectsConverterGarbage — regression for the corrupt-.doc case where textutil
// emitted a long run of caron chars (valid unicode, passes looksLikeText) that must NOT be stored.
func TestLooksLikeProseRejectsConverterGarbage(t *testing.T) {
	t.Parallel()
	if looksLikeProse(strings.Repeat("ˇ", 600)) {
		t.Error("a run of caron chars must be rejected as non-prose")
	}
	if !looksLikeProse("Calibrate the Arbor Aspen before each run. Record the result in the log.") {
		t.Error("real SOP prose must be accepted")
	}
	if looksLikeProse("   ") || looksLikeProse("12.5 3.4 // --") {
		t.Error("empty or letterless content must be rejected")
	}
}

// TestExtractLegacyDocRejectsFlagSmuggling — regression for argv flag-smuggling: a .doc whose name
// starts with '-' (e.g. "-stdout.doc") would be read as an OPTION by textutil without the abs-path
// guard. It must be neutralised (made absolute) and convert normally.
func TestExtractLegacyDocRejectsFlagSmuggling(t *testing.T) {
	if _, err := exec.LookPath("textutil"); err != nil {
		t.Skip("no legacy-doc converter (textutil) on PATH")
	}
	dir := t.TempDir()
	t.Chdir(dir) // so "-stdout.doc" is a cwd-relative path starting with '-'
	if err := os.WriteFile("src.txt", []byte("Reseat the SBC board and re-run the self test procedure."), 0o644); err != nil {
		t.Fatal(err)
	}
	// Build via a safe name, then rename to the dangerous one (rename is a syscall, not argv).
	if out, err := exec.Command("textutil", "-convert", "doc", "-output", "tmp.doc", "src.txt").CombinedOutput(); err != nil {
		t.Fatalf("make .doc: %v %s", err, out)
	}
	if err := os.Rename("tmp.doc", "-stdout.doc"); err != nil {
		t.Fatal(err)
	}
	doc := &Document{Metadata: map[string]string{}}
	if err := extractLegacyDoc("-stdout.doc", doc); err != nil {
		t.Fatal(err)
	}
	if body := strings.Join(doc.Sections, "\n"); !strings.Contains(body, "Reseat the SBC board") {
		t.Errorf("flag-smuggling filename must be neutralised and converted; got %q", body)
	}
}

// TestExtractPDFImages builds a real PDF that embeds a raster image (a synthetic PNG, via macOS sips)
// and asserts pdfimages recovers it into assetDir + registers an ExtractedImage. Skips where the tools
// (sips / pdfimages) are absent — the extractor degrades gracefully in that case, covered separately.
func TestExtractPDFImages(t *testing.T) {
	if _, err := exec.LookPath("pdfimages"); err != nil {
		t.Skip("pdfimages (poppler) not installed")
	}
	if _, err := exec.LookPath("sips"); err != nil {
		t.Skip("sips (macOS) not available to build an image PDF")
	}
	dir := t.TempDir()
	png := filepath.Join(dir, "fig.png")
	writeSyntheticPNG(t, png)
	pdf := filepath.Join(dir, "manual.pdf")
	if out, err := exec.Command("sips", "-s", "format", "pdf", png, "--out", pdf).CombinedOutput(); err != nil {
		t.Skipf("sips could not make a PDF: %v %s", err, out)
	}
	assetDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := &Document{Title: "manual", Metadata: map[string]string{}}
	if err := extractPDFImages(pdf, doc, assetDir); err != nil {
		t.Fatalf("extractPDFImages: %v", err)
	}
	if len(doc.Images) == 0 {
		t.Fatalf("expected at least one extracted image, got none (note=%q)", doc.Metadata["image_extraction_note"])
	}
	if info, err := os.Stat(doc.Images[0].AssetPath); err != nil || info.Size() == 0 {
		t.Errorf("extracted image file missing/empty: %v", err)
	}
}

// writeSyntheticPNG writes a tiny valid PNG (a 2x2 red square) — no external assets.
func writeSyntheticPNG(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 96, 96))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestPageContextStripsRunningLinesAndCaps validates the image page-context cleaning: repeated running
// headers/footers are detected + stripped, body text kept, and long pages capped near maxChars.
func TestPageContextStripsRunningLinesAndCaps(t *testing.T) {
	t.Parallel()
	pages := []string{
		"Arbor Aspen Manual\nInstall the processing assembly. See Figure 1.",
		"Arbor Aspen Manual\nClean the OC chamber with 70% IPA after each run. Reseat the electrode.",
		"Arbor Aspen Manual\nCalibrate the pressure sensor monthly.",
	}
	running := runningLines(pages)
	if !running["Arbor Aspen Manual"] {
		t.Fatalf("repeated running header should be detected: %v", running)
	}
	ctx := pageContext(pages[1], running, 600)
	if strings.Contains(ctx, "Arbor Aspen Manual") {
		t.Errorf("running header must be stripped: %q", ctx)
	}
	if !strings.Contains(ctx, "Clean the OC chamber") {
		t.Errorf("body text must be kept: %q", ctx)
	}
	long := "First sentence here. " + strings.Repeat("filler word ", 200) + "End."
	if capped := pageContext(long, map[string]bool{}, 100); len(capped) > 100 {
		t.Errorf("context should be capped near 100 chars, got %d", len(capped))
	}
}

// TestExtractDocxTables: Word <w:tbl> structures become real ExtractedTables (rows of verbatim cell text),
// multi-run cells concatenate, and a doc with no table yields none.
func TestExtractDocxTables(t *testing.T) {
	doc := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>Intro prose.</w:t></w:r></w:p>` +
		`<w:tbl>` +
		`<w:tr><w:tc><w:p><w:r><w:t>Setting</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Value</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>NTP </w:t></w:r><w:r><w:t>sync</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>On</w:t></w:r></w:p></w:tc></w:tr>` +
		`</w:tbl></w:body></w:document>`
	tables := extractDocxTables([]byte(doc))
	if len(tables) != 1 {
		t.Fatalf("want 1 table, got %d", len(tables))
	}
	rows := tables[0].Rows
	if len(rows) != 2 || rows[0][0] != "Setting" || rows[0][1] != "Value" {
		t.Fatalf("header row = %v", rows)
	}
	if rows[1][0] != "NTP sync" || rows[1][1] != "On" {
		t.Errorf("data row = %v (a multi-run cell must concatenate)", rows[1])
	}
	if got := extractDocxTables([]byte(`<w:document><w:body><w:p><w:r><w:t>no tables here</w:t></w:r></w:p></w:body></w:document>`)); len(got) != 0 {
		t.Errorf("no-table doc should yield 0 tables, got %d", len(got))
	}
	if got := extractDocxTables([]byte(`<w:tbl></w:tbl>`)); len(got) != 0 {
		t.Errorf("empty table should be dropped, got %d", len(got))
	}
}

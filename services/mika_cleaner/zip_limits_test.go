package main

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Office containers are zip archives, and these documents come from vendors and customers rather than
// from us. Before this guard, every entry was read with a bare io.ReadAll — no per-entry cap and no
// per-document total — so one crafted .docx could expand without bound and take the machine down in the
// middle of a corpus build. The caps are charged against BYTES ACTUALLY READ, because a zip header's
// declared size is written by whoever built the archive.

// shrinkCaps lowers the archive limits for one test and restores them afterwards, so a cap can be
// proven without writing hundreds of megabytes to disk.
func shrinkCaps(t *testing.T, entry, total int64) {
	t.Helper()
	oldEntry, oldTotal := maxEntryBytes, maxArchiveBytes
	maxEntryBytes, maxArchiveBytes = entry, total
	t.Cleanup(func() { maxEntryBytes, maxArchiveBytes = oldEntry, oldTotal })
}

// bombZip writes an archive of n entries, each `size` bytes of highly compressible data, at the given
// path prefix inside the container.
func bombZip(t *testing.T, path, prefix, ext string, n, size int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	chunk := strings.Repeat("A", size)
	for i := 0; i < n; i++ {
		e, err := w.Create(prefix + string(rune('a'+i)) + ext)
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
}

func TestArchiveReadsAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name, file, prefix, ext string
		extract                 func(string, *Document) error
	}{
		{"docx media", "bomb.docx", "word/media/img", ".png",
			func(p string, d *Document) error { return extractDocxDocument(p, d, t.TempDir(), "") }},
		{"pptx media", "bomb.pptx", "ppt/media/img", ".png",
			func(p string, d *Document) error { return extractPptxDocument(p, d, t.TempDir(), "") }},
		{"xlsx sheets", "bomb.xlsx", "xl/worksheets/sheet", ".xml",
			func(p string, d *Document) error { return extractExcelDocument(p, d) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shrinkCaps(t, 64<<10, 128<<10) // 64 KB per entry, 128 KB per document
			dir := t.TempDir()
			path := filepath.Join(dir, tc.file)
			bombZip(t, path, tc.prefix, tc.ext, 20, 32<<10) // 640 KB > the 128 KB total cap
			err := tc.extract(path, &Document{Title: "bomb"})
			if !errors.Is(err, errZipBomb) {
				t.Errorf("want errZipBomb, got %v", err)
			}
		})
	}
}

// A single oversized entry is truncated at the per-entry cap rather than read whole — and truncation
// alone must not be reported as a bomb.
func TestASingleHugeEntryIsTruncatedNotFatal(t *testing.T) {
	shrinkCaps(t, 64<<10, 100<<20) // small entry cap, generous total
	dir := t.TempDir()
	path := filepath.Join(dir, "big.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	e, _ := w.Create("word/media/huge.png")
	if _, err := e.Write([]byte(strings.Repeat("A", 256<<10))); err != nil { // 256 KB > maxEntryBytes
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	doc := &Document{Title: "big"}
	if err := extractDocxDocument(path, doc, t.TempDir(), ""); err != nil {
		t.Fatalf("one oversized entry must truncate, not fail: %v", err)
	}
	if len(doc.Images) != 1 {
		t.Fatalf("want the truncated asset recorded, got %d images", len(doc.Images))
	}
	info, err := os.Stat(doc.Images[0].AssetPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > maxEntryBytes {
		t.Errorf("entry read past the per-entry cap: %d bytes", info.Size())
	}
}

// The guard must be a limit, not a wall: a normal document still extracts cleanly.
func TestOrdinaryArchivesAreUnaffectedByTheCaps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "normal.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	e, _ := w.Create("word/document.xml")
	_, _ = e.Write([]byte(`<w:document><w:body><w:p><w:r><w:t>Discharge the capacitor</w:t></w:r></w:p></w:body></w:document>`))
	e2, _ := w.Create("word/media/image1.png")
	_, _ = e2.Write([]byte("not really a png, but small"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	doc := &Document{Title: "normal"}
	if err := extractDocxDocument(path, doc, t.TempDir(), ""); err != nil {
		t.Fatalf("a normal docx must parse cleanly: %v", err)
	}
	if !strings.Contains(strings.Join(doc.Sections, "\n"), "Discharge the capacitor") {
		t.Errorf("text lost: %#v", doc.Sections)
	}
	if len(doc.Images) != 1 {
		t.Errorf("want 1 image, got %d", len(doc.Images))
	}
}

// A budget is per DOCUMENT: two ordinary documents in a row must not accumulate toward one cap.
func TestBudgetDoesNotLeakBetweenDocuments(t *testing.T) {
	shrinkCaps(t, 64<<10, 128<<10)
	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		path := filepath.Join(dir, "doc"+string(rune('a'+i))+".docx")
		bombZip(t, path, "word/media/img", ".png", 3, 32<<10) // 96 KB — under the 128 KB cap
		if err := extractDocxDocument(path, &Document{Title: "d"}, t.TempDir(), ""); err != nil {
			t.Fatalf("document %d should be under the cap, got %v", i, err)
		}
	}
}

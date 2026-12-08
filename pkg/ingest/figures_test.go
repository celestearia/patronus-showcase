package ingest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSidecar writes an .md's sibling .json with the given images, plus optional asset bytes.
func writeSidecar(t *testing.T, dir, stem string, images []map[string]any, assets map[string][]byte) string {
	t.Helper()
	md := filepath.Join(dir, stem+".md")
	if err := os.WriteFile(md, []byte("# "+stem), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, _ := json.Marshal(map[string]any{"images": images})
	if err := os.WriteFile(filepath.Join(dir, stem+".json"), sc, 0o644); err != nil {
		t.Fatal(err)
	}
	if len(assets) > 0 {
		ad := filepath.Join(dir, "assets")
		_ = os.MkdirAll(ad, 0o755)
		for name, b := range assets {
			if err := os.WriteFile(filepath.Join(ad, name), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return md
}

func TestFigureChunksBasic(t *testing.T) {
	dir := t.TempDir()
	md := writeSidecar(t, dir, "Manual", []map[string]any{
		{"filename": "a.png", "page": 3.0, "ollama_analysis": "A wiring diagram of the HV module.",
			"caption": "Figure 1 shows the board."},
		{"filename": "b.png", "ollama_analysis": ""}, // undescribed -> skipped
	}, nil)
	doc := NormalizeDocument("# Manual\n\n## Body\ntext", md, true)
	figs := FigureChunks(md, doc, true)
	if len(figs) != 1 {
		t.Fatalf("want 1 described figure, got %d", len(figs))
	}
	f := figs[0]
	if f.Source != "document.figure" || f.ID != doc.ID+"#fig0" || f.Image != "a.png" {
		t.Errorf("figure fields wrong: %+v", f)
	}
	if !strings.HasPrefix(f.Text, "Figure from Manual, page 3.") || !strings.Contains(f.Text, "wiring diagram") {
		t.Errorf("figure text wrong: %q", f.Text)
	}
	if !strings.Contains(f.Text, "Context: Figure 1 shows the board.") {
		t.Errorf("caption lead missing: %q", f.Text)
	}
}

func TestFigureChunksDedupByAssetHash(t *testing.T) {
	dir := t.TempDir()
	// same bytes under two filenames -> one figure unit
	same := []byte("PNGDATA-identical")
	md := writeSidecar(t, dir, "Doc", []map[string]any{
		{"filename": "p1.png", "ollama_analysis": "diagram"},
		{"filename": "p2.png", "ollama_analysis": "diagram"},
	}, map[string][]byte{"p1.png": same, "p2.png": same})
	doc := NormalizeDocument("# Doc", md, true)
	figs := FigureChunks(md, doc, true)
	if len(figs) != 1 {
		t.Fatalf("byte-identical assets should collapse to 1 figure, got %d", len(figs))
	}
}

func TestFigureChunksNoSidecar(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "solo.md")
	_ = os.WriteFile(md, []byte("# solo"), 0o644)
	doc := NormalizeDocument("# solo", md, true)
	if figs := FigureChunks(md, doc, true); figs != nil {
		t.Errorf("no sidecar -> nil, got %+v", figs)
	}
}

func TestFigureChunksEmailScrub(t *testing.T) {
	dir := t.TempDir()
	md := writeSidecar(t, dir, "D", []map[string]any{
		{"filename": "a.png", "ollama_analysis": "see a@b.com for details"},
	}, nil)
	doc := NormalizeDocument("# D", md, true)
	figs := FigureChunks(md, doc, true)
	if len(figs) != 1 || strings.Contains(figs[0].Text, "@b.com") || !strings.Contains(figs[0].Text, "[email]") {
		t.Errorf("email not scrubbed in figure: %+v", figs)
	}
}

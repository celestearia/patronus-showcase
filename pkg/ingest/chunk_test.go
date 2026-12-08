package ingest

import (
	"strings"
	"testing"
)

func TestShortDocSingleChunk(t *testing.T) {
	c := ChunkDocument("d", "Title\nMeta\n\nShort body.", maxChars, overlap)
	if len(c) != 1 || c[0].ID != "d#0" || c[0].Text != "Title\nMeta\n\nShort body." {
		t.Fatalf("short doc should be one whole chunk, got %+v", c)
	}
}

func TestLongDocPrefixesHeaderOnEveryChunk(t *testing.T) {
	header := "Manual Title\nRev 1.0"
	body := strings.Repeat("A paragraph of reasonable length about the instrument. ", 20)
	doc := header + "\n\n" + strings.Repeat(body+"\n\n", 6)
	c := ChunkDocument("d", doc, maxChars, overlap)
	if len(c) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(c))
	}
	for i, ch := range c {
		if !strings.HasPrefix(ch.Text, "Manual Title") {
			t.Errorf("chunk %d not header-prefixed: %.40q", i, ch.Text)
		}
	}
}

func TestOversizedParagraphHardSplitsWithOverlap(t *testing.T) {
	doc := "T\nR\n\n" + strings.Repeat("X", 5000)
	c := ChunkDocument("d", doc, maxChars, overlap)
	if len(c) < 3 {
		t.Fatalf("a 5000-char paragraph must hard-split, got %d chunks", len(c))
	}
}

// Rune-parity: a unicode paragraph must be measured/sliced by code point, not bytes.
func TestUnicodeRuneLengths(t *testing.T) {
	if runeLen("café") != 4 {
		t.Errorf("runeLen(café) = %d, want 4 (not 5 bytes)", runeLen("café"))
	}
	uni := "Café 里程 ω\nRév\n\n" + strings.Repeat("calibration café 里程 ω procédure. ", 120)
	c := ChunkDocument("u", uni, maxChars, overlap)
	if len(c) < 2 {
		t.Fatalf("long unicode doc should split, got %d", len(c))
	}
	for _, ch := range c { // no chunk should exceed the char budget by rune count
		if runeLen(ch.Text) > maxChars {
			t.Errorf("chunk exceeds maxChars by runes: %d", runeLen(ch.Text))
		}
	}
}

func TestWhitespaceOnlyDoc(t *testing.T) {
	c := ChunkDocument("e", "   \n \n ", maxChars, overlap)
	if len(c) != 1 || c[0].Text != "" {
		t.Fatalf("whitespace doc -> one empty-trimmed chunk, got %+v", c)
	}
}

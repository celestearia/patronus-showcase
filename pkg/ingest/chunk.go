// Chunking — a rune-exact Go port of services/ingest/.../chunk.py.
//
// BUSINESS PURPOSE: feasibility test for a Go ingestion engine. Chunk boundaries are the parity-critical
// stage: if Go splits a document differently from Python, every downstream embedding/retrieval diverges.
// Python's len()/slicing operate on code points, so this port is rune-aware throughout (byte-based
// slicing would drift on any non-ASCII document).
// CRITICALITY: HIGH. Zero dependencies.
package ingest

import "strings"

const (
	maxChars = 1800
	overlap  = 200
)

// Chunk mirrors the id/text the Python Chunk carries (the fields a parity check compares).
type Chunk struct {
	ID    string `json:"id"`
	Index int    `json:"index"`
	Text  string `json:"text"`
}

// ChunkDocument splits a document into self-contained chunks; a short doc yields exactly one. Exact port
// of chunk.chunk_document: header = first two lines; each window is prefixed with that header.
func ChunkDocument(id, text string, maxCh, ov int) []Chunk {
	if runeLen(text) <= maxCh {
		return []Chunk{{ID: id + "#0", Index: 0, Text: strings.TrimSpace(text)}}
	}
	header := strings.TrimSpace(firstNLines(text, 2))
	budget := maxCh - runeLen(header) - 2
	if budget < 400 {
		budget = 400
	}
	windows := splitOnParagraphs(text, budget, ov)
	chunks := make([]Chunk, 0, len(windows))
	for i, w := range windows {
		chunks = append(chunks, Chunk{ID: id + "#" + itoa(i), Index: i, Text: strings.TrimSpace(prefix(header, w))})
	}
	return chunks
}

func prefix(header, window string) string {
	if header != "" && !strings.HasPrefix(window, header) {
		return header + "\n" + window
	}
	return window
}

// splitOnParagraphs is greedy paragraph packing; any paragraph larger than `size` is hard-split with
// overlap. Exact port of _split_on_paragraphs — all length/slice ops are rune-based.
func splitOnParagraphs(text string, size, ov int) []string {
	var paragraphs []string
	for _, p := range strings.Split(text, "\n\n") {
		if strings.TrimSpace(p) != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	var windows []string
	current := ""
	for _, para := range paragraphs {
		if runeLen(current)+runeLen(para)+2 <= size {
			if current != "" {
				current = current + "\n\n" + para
			} else {
				current = para
			}
			continue
		}
		if current != "" {
			windows = append(windows, current)
			current = ""
		}
		if runeLen(para) <= size {
			current = para
		} else {
			step := size - ov
			if step < 1 {
				step = 1
			}
			windows = append(windows, hardSplit(para, size, step)...)
		}
	}
	if current != "" {
		windows = append(windows, current)
	}
	if len(windows) == 0 {
		return []string{runeSlice(text, 0, size)}
	}
	return windows
}

// hardSplit mirrors Python's `para[i:i+size] for i in range(0, len(para), step)` on runes.
func hardSplit(para string, size, step int) []string {
	r := []rune(para)
	var out []string
	for i := 0; i < len(r); i += step {
		end := i + size
		if end > len(r) {
			end = len(r)
		}
		out = append(out, string(r[i:end]))
	}
	return out
}

func runeLen(s string) int { return len([]rune(s)) }

func runeSlice(s string, start, end int) string {
	r := []rune(s)
	if end > len(r) {
		end = len(r)
	}
	if start > len(r) {
		start = len(r)
	}
	return string(r[start:end])
}

func firstNLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

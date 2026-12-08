// Okapi BM25 lexical retriever.
//
// BUSINESS PURPOSE: the lexical leg of hybrid retrieval — exact-token matching (error codes, part
// numbers) that dense embeddings miss. Stands in for LanceDB's Tantivy full-text search.
//
// KNOWN DIVERGENCE (antigravity Stage 2): this is Okapi BM25 with Tantivy's DEFAULT params (k1=1.2,
// b=0.75) and a simple lowercase/non-alphanumeric tokenizer to match LanceDB's default FTS tokenizer
// (no Porter stemming, no stopword list by default). Tantivy's exact tf/df bookkeeping and tie-breaks
// still differ, so BM25 rank order will NOT match 1:1 — the benchmark MEASURES the overlap (Jaccard /
// rank agreement) rather than asserting identity. This is the honest constraint, not a defect.
// CRITICALITY: HIGH.
package rag

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/kljensen/snowball"
)

// Tantivy/LanceDB FTS defaults — aligned so the comparison is as fair as the formula allows.
const (
	bm25K1           = 1.2
	bm25B            = 0.75
	maxTokenLenBytes = 40 // LanceDB max_token_length; longer tokens are dropped (RemoveLongFilter)
)

// englishStopwords is Tantivy's classic 33-word English stop list — the list LanceDB's native FTS
// (base_tokenizer "simple", remove_stop_words True) filters. Removed BEFORE stemming, on the
// lowercased/folded token.
var englishStopwords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"but": true, "by": true, "for": true, "if": true, "in": true, "into": true, "is": true,
	"it": true, "no": true, "not": true, "of": true, "on": true, "or": true, "such": true,
	"that": true, "the": true, "their": true, "then": true, "there": true, "these": true,
	"they": true, "this": true, "to": true, "was": true, "will": true, "with": true,
}

// asciiFold maps the common accented Latin letters to ASCII (LanceDB ascii_folding True). Scoped to
// the letters that actually occur in English technical manuals; unmapped runes pass through unchanged.
var asciiFold = map[rune]rune{
	'à': 'a', 'á': 'a', 'â': 'a', 'ã': 'a', 'ä': 'a', 'å': 'a',
	'è': 'e', 'é': 'e', 'ê': 'e', 'ë': 'e',
	'ì': 'i', 'í': 'i', 'î': 'i', 'ï': 'i',
	'ò': 'o', 'ó': 'o', 'ô': 'o', 'õ': 'o', 'ö': 'o',
	'ù': 'u', 'ú': 'u', 'û': 'u', 'ü': 'u',
	'ñ': 'n', 'ç': 'c', 'ý': 'y', 'ÿ': 'y',
}

// BM25 is an in-memory Okapi index over the corpus rows.
type BM25 struct {
	rows   []Hit
	docLen []int            // token count per row
	tf     []map[string]int // term frequency per row
	df     map[string]int   // document frequency per term
	avgdl  float64
	n      int
}

// tokenizeFTS reproduces LanceDB's native FTS pipeline (config read from the live index):
// simple split (non-alphanumeric) → lowercase → ascii-fold → drop >40 bytes → drop stopwords → stem.
// The Snowball English stemmer matches the algorithm rust-stemmers uses inside LanceDB, so "cleaning",
// "procedures", "storage" collapse to the same stems on both sides. Order mirrors Lance/tantivy exactly
// (stopwords are removed on the folded token, BEFORE stemming).
func tokenizeFTS(s string) []string {
	raw := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		tok = foldToken(strings.ToLower(tok))
		if len(tok) > maxTokenLenBytes || englishStopwords[tok] {
			continue
		}
		if stemmed, err := snowball.Stem(tok, "english", true); err == nil {
			tok = stemmed
		}
		out = append(out, tok)
	}
	return out
}

// foldToken applies ascii_folding to a token (accented Latin → ASCII); unmapped runes pass through.
func foldToken(tok string) string {
	if isASCII(tok) {
		return tok // fast path: the overwhelming majority of English-manual tokens
	}
	var b strings.Builder
	b.Grow(len(tok))
	for _, r := range tok {
		if f, ok := asciiFold[r]; ok {
			b.WriteRune(f)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= unicode.MaxASCII {
			return false
		}
	}
	return true
}

// NewBM25 indexes the corpus. Empty input yields a usable (empty) index that returns no hits.
func NewBM25(rows []Hit) *BM25 {
	m := &BM25{rows: rows, df: map[string]int{}, n: len(rows)}
	total := 0
	for _, row := range rows {
		toks := tokenizeFTS(row.Text)
		freq := map[string]int{}
		for _, t := range toks {
			freq[t]++
		}
		for term := range freq {
			m.df[term]++
		}
		m.tf = append(m.tf, freq)
		m.docLen = append(m.docLen, len(toks))
		total += len(toks)
	}
	if m.n > 0 {
		m.avgdl = float64(total) / float64(m.n)
	}
	return m
}

// idf is the BM25 probabilistic IDF with +0.5 smoothing, floored at 0 (Tantivy clamps negatives too).
func (m *BM25) idf(term string) float64 {
	df := m.df[term]
	if df == 0 {
		return 0.0
	}
	v := math.Log(1.0 + (float64(m.n)-float64(df)+0.5)/(float64(df)+0.5))
	if v < 0 {
		return 0.0
	}
	return v
}

// score is BM25(query, doc i): sum over query terms of idf * tf*(k1+1) / (tf + k1*(1-b+b*dl/avgdl)).
func (m *BM25) score(queryTerms []string, i int) float64 {
	if m.avgdl == 0 {
		return 0.0
	}
	var s float64
	dl := float64(m.docLen[i])
	for _, term := range queryTerms {
		tf := float64(m.tf[i][term])
		if tf == 0 {
			continue
		}
		lenNorm := bm25K1 * (1.0 - bm25B + bm25B*dl/m.avgdl)
		s += m.idf(term) * (tf * (bm25K1 + 1.0)) / (tf + lenNorm)
	}
	return s
}

// Search returns the top-k rows by BM25 score (>0 only), each with Distance left unset (BM25 hits carry
// no cosine distance — the grounding floor gates on the dense leg, never here). `sourceFilter` scopes
// to rows whose Source equals it ("" = whole corpus), mirroring store.search_bm25's `where`.
func (m *BM25) Search(query string, k int, sourceFilter string) []Hit {
	if k <= 0 || m.n == 0 {
		return nil
	}
	terms := uniqStrings(tokenizeFTS(query))
	if len(terms) == 0 {
		return nil
	}
	type scored struct {
		hit   Hit
		score float64
	}
	var out []scored
	for i, row := range m.rows {
		if !sourceInScope(row.Source, sourceFilter) {
			continue
		}
		if s := m.score(terms, i); s > 0 {
			out = append(out, scored{hit: row, score: s})
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortStableFunc(out, func(a, b scored) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.hit.ID, b.hit.ID) // deterministic tie-break
	})
	if k > len(out) {
		k = len(out)
	}
	hits := make([]Hit, k)
	for i := 0; i < k; i++ {
		hits[i] = out[i].hit
	}
	return hits
}

func uniqStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

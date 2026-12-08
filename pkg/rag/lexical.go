// Lexical rescue for the dense retrieval gate (spike-090's "keyword rung").
//
// BUSINESS PURPOSE: bge-m3 does not weight distinctive alphanumeric CODES — a case number (00003374), an
// error/alert code (E-402, HV-102), a part number (PA-400) — so a query that hinges on one folds far from
// every chunk in dense space and trips the hallucination gate (maxTopDistance), even though BM25 matches the
// code EXACTLY. That is the query class keyword retrieval wins and vectors lose. This lets such a query past
// the dense gate when BM25 found a chunk carrying the same code; the grounding gate still runs after
// generation, so a spurious code coincidence cannot produce an ungrounded answer.
// CRITICALITY: MED (retrieval recall for code lookups). Pure functions over the BM25 hits.
package rag

import (
	"regexp"
	"strings"
)

// codeToken matches a distinctive identifier a user types verbatim and expects an exact hit on: a
// letter-prefixed code (E-402, HV-102, PA-400) or a 5–8 digit number (a case number, e.g. 00003374). Bare
// 1–4 digit numbers are EXCLUDED — a 4-digit run is a year/quantity ("2022 World Cup"), not a confident
// lexical signal, and rescuing on one let an off-topic query past the hallucination gate.
var codeToken = regexp.MustCompile(`\b(?:[a-z]{1,4}-?\d{2,6}|\d{5,8})\b`)

// hasLexicalRescue reports whether the query carries a distinctive code that a retrieved chunk matches
// exactly — the confident lexical signal that overrides the dense gate. Case-insensitive; scans each hit's
// text, title, and case number.
func hasLexicalRescue(query string, bm25Hits []Hit) bool {
	codes := codeToken.FindAllString(strings.ToLower(query), -1)
	if len(codes) == 0 {
		return false
	}
	for _, h := range bm25Hits {
		if hitCarriesCode(h, codes) {
			return true
		}
	}
	return false
}

func hitCarriesCode(h Hit, codes []string) bool {
	hay := strings.ToLower(h.Text + " " + h.Title + " " + h.CaseNumber)
	for _, c := range codes {
		if strings.Contains(hay, c) {
			return true
		}
	}
	return false
}

// promoteExactCodeMatches moves the BM25 hits that carry the query's code to the FRONT of the selected hits,
// ahead of dense-diluted generic matches — a lexical-exact query trusts the keyword lane (spike-090: RRF
// alone under-ranks the single lane that knows the answer). Existing hits follow, de-duplicated, capped at k.
func promoteExactCodeMatches(query string, bm25Hits, hits []Hit, k int) []Hit {
	codes := codeToken.FindAllString(strings.ToLower(query), -1)
	if len(codes) == 0 {
		return hits
	}
	seen := map[string]bool{}
	out := make([]Hit, 0, len(hits)+1)
	for _, h := range bm25Hits { // exact-code carriers first, in BM25 rank order
		if hitCarriesCode(h, codes) && !seen[h.ID] {
			out = append(out, h)
			seen[h.ID] = true
		}
	}
	if len(out) == 0 {
		return hits
	}
	for _, h := range hits { // then the fused selection, minus duplicates
		if !seen[h.ID] {
			out = append(out, h)
			seen[h.ID] = true
		}
	}
	if len(out) > k {
		out = out[:k]
	}
	return out
}

// --- Rare-term figure rescue ------------------------------------------------------------------------
//
// BUSINESS PURPOSE: a figure chunk now carries the full TRANSCRIPTION of its image, so a value printed
// only inside a screenshot (a configured user name, an alert code in a register) exists in the corpus and
// is indexed by BM25 — yet it can never reach an answer. Figure chunks are excluded from the rerank pool
// (BlendLexical) and from textDeep, so they surface only when their PARENT DOCUMENT wins on prose. A
// document whose prose never mentions the value therefore hides it, however exactly BM25 matched.
//
// This is the narrow repair for that, deliberately NOT a lifting of the BlendLexical exclusion: letting
// every figure compete re-opens the irrelevant-screenshot failure that exclusion was added to prevent.
// Instead a figure is admitted only on the same evidence the module already trusts elsewhere — an EXACT
// match on a token distinctive enough to be an identifier.
//
// CRITICALITY: MED (recall for values that exist only inside an image).

const (
	// maxRescueDF: a token in more than this many chunks is not distinctive. Measured on the live corpus
	// (6,256 chunks) the separation is wide and the threshold sits in the gap:
	//   00003374 df=1 · maxsuper2 df=2 · "402" df=3 · 4001 df=13  ||  cmos df=75 · battery df=91 ·
	//   aspen df=435 · procedure df=1268 · screenshot df=1584 · acme df=3147
	maxRescueDF = 20
	// maxRescueFigures bounds the rescue: it is a recall patch, not a new retrieval lane, and promoted
	// figures must never crowd out the reranked text the answer is built from.
	maxRescueFigures = 2
)

// rareIdentifierTokens returns the query's tokens that are rare in the corpus AND look like identifiers.
//
// THE DIGIT REQUIREMENT IS THE POINT. Rarity alone admits ordinary words that happen to be uncommon here —
// "swap" has df=12, inside the threshold — and promoting screenshots because a query said "swapping" is
// the scattergun behaviour the figure exclusion exists to stop. Requiring a digit keeps the rescue on the
// class this module was written for (codes, serials, account names), which is also the class of value that
// tends to exist ONLY inside an image.
func rareIdentifierTokens(query string, bm *BM25) []string {
	if bm == nil || bm.n == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, tok := range tokenizeFTS(query) {
		if seen[tok] || !strings.ContainsFunc(tok, func(r rune) bool { return r >= '0' && r <= '9' }) {
			continue
		}
		if df := bm.df[tok]; df > 0 && df <= maxRescueDF {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}

// promoteRareTermFigures appends figure chunks that EXACTLY carry one of the query's rare identifier
// tokens, for values that live only inside an image. Appends rather than prepends: the reranked text still
// leads the answer, and these ride alongside like any other attached figure. Bounded and deduplicated.
func promoteRareTermFigures(query string, bm25Hits, hits []Hit, bm *BM25, maxFigures int) []Hit {
	toks := rareIdentifierTokens(query, bm)
	if len(toks) == 0 || maxFigures <= 0 {
		return hits
	}
	seenID := make(map[string]bool, len(hits))
	seenImg := make(map[string]bool, len(hits))
	for _, h := range hits {
		seenID[h.ID] = true
		if img := strings.TrimSpace(h.Image); img != "" {
			seenImg[img] = true
		}
	}
	added := 0
	for _, h := range bm25Hits {
		if added >= maxFigures {
			break
		}
		if h.Source != "document.figure" || seenID[h.ID] {
			continue
		}
		img := strings.TrimSpace(h.Image)
		if img == "" || seenImg[img] {
			continue
		}
		// Match against the chunk's own text only: Title is the parent document's, so matching there would
		// admit every figure of a document whose TITLE carries the token.
		hay := strings.ToLower(h.Text)
		carries := false
		for _, tk := range toks {
			if strings.Contains(hay, tk) {
				carries = true
				break
			}
		}
		if !carries {
			continue
		}
		seenID[h.ID] = true
		seenImg[img] = true
		hits = append(hits, h)
		added++
	}
	return hits
}

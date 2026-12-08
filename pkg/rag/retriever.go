// Mathematical Intent-Aware Hybrid RAG Retriever — a 1:1 Go port of services/ingest/.../retriever.py.
//
// BUSINESS PURPOSE: intent classification, intent-aware Reciprocal Rank Fusion (RRF+), Maximal Marginal
// Relevance (MMR) context selection, and sentence-level grounding verification — identical constants and
// formulas to the Python production retriever, so a benchmark compares the same algorithm.
// CRITICALITY: HIGH. Zero external dependencies.
package rag

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
)

// Hit mirrors a retrieved LanceDB chunk row plus the fields the pipeline computes. Distance is the cosine
// DISTANCE (1 - cosine similarity, LanceDB semantics); RRFScore/MMRRel are set during fusion/selection.
type Hit struct {
	ID         string    `json:"id"`
	Text       string    `json:"text"`
	Context    string    `json:"context"`
	Source     string    `json:"source"`
	CaseNumber string    `json:"case_number"`
	Title      string    `json:"title"`
	Image      string    `json:"image"`
	URI        string    `json:"uri"`
	DocID      string    `json:"doc_id"`
	Surface    string    `json:"surface"` // operational facet (pkg/ingest ClassifySurface); "" if unclassified
	Vector     []float64 `json:"vector"`
	Distance   float64   `json:"-"` // _distance
	RRFScore   float64   `json:"-"` // _rrf_score
	MMRRel     float64   `json:"-"` // _mmr_rel
}

var (
	codeRe = regexp.MustCompile(`(?i)\b(E-\d{3,4}|HV-\d+|CS-\d+|SN\d+)\b`)
	partRe = regexp.MustCompile(`\b[A-Za-z]{2,4}-\d{3,6}\b`)
)

// ComputeIntentAlpha is the dynamic lexical-vs-dense weight. Higher (→0.90) favors BM25 for exact codes;
// lower (→0.10) favors dense embeddings for concept queries. Exact port of compute_intent_alpha.
func ComputeIntentAlpha(query string) float64 {
	if strings.TrimSpace(query) == "" {
		return 0.50
	}
	hasCode := 0.0
	if codeRe.MatchString(query) {
		hasCode = 1.0
	}
	hasPart := 0.0
	if partRe.MatchString(query) {
		hasPart = 1.0
	}
	queryLen := len(strings.Fields(query))
	invLen := 1.0
	if queryLen > 0 {
		invLen = 1.0 / math.Log(float64(queryLen)+1.0)
	}
	const wCode, wPart, wShort, bAlpha = 3.5, 2.5, 1.0, -1.5
	logit := wCode*hasCode + wPart*hasPart + wShort*invLen + bAlpha
	sigmoid := 1.0 / (1.0 + math.Exp(-logit))
	return math.Max(0.10, math.Min(0.90, sigmoid))
}

// FuseRRFPlus fuses dense + BM25 candidates via intent-aware RRF+: score = α/(k0+r_bm25) + (1-α)/(k0+r_dense).
// Missing rank defaults to 999. Bounded (200 per leg, 400 fused) like the Python. Returns hits sorted desc.
func FuseRRFPlus(dense, bm25 []Hit, alpha float64, k0 int) []Hit {
	denseRank := map[string]int{}
	denseBy := map[string]Hit{}
	for idx := 0; idx < min(len(dense), 200); idx++ {
		id := idOr(dense[idx].ID, "dense_", idx)
		denseRank[id] = idx + 1
		denseBy[id] = dense[idx]
	}
	bm25Rank := map[string]int{}
	bm25By := map[string]Hit{}
	for idx := 0; idx < min(len(bm25), 200); idx++ {
		id := idOr(bm25[idx].ID, "bm25_", idx)
		bm25Rank[id] = idx + 1
		bm25By[id] = bm25[idx]
	}

	ids := make([]string, 0, len(denseRank)+len(bm25Rank))
	seen := map[string]bool{}
	for id := range denseRank {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for id := range bm25Rank {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	slices.Sort(ids) // stable, deterministic iteration (the Python set order is nondeterministic; sorting is a safe superset)

	fused := make([]Hit, 0, min(len(ids), 400))
	for i := 0; i < min(len(ids), 400); i++ {
		id := ids[i]
		rDense, ok := denseRank[id]
		if !ok {
			rDense = 999
		}
		rBM25, ok := bm25Rank[id]
		if !ok {
			rBM25 = 999
		}
		score := alpha*(1.0/float64(k0+rBM25)) + (1.0-alpha)*(1.0/float64(k0+rDense))
		h, ok := denseBy[id]
		if !ok {
			h = bm25By[id]
		}
		h.RRFScore = score
		fused = append(fused, h)
	}
	if len(fused) == 0 {
		return nil // empty inputs -> nil (convention: no candidates, not a zero-len slice)
	}
	slices.SortStableFunc(fused, func(a, b Hit) int { return cmp.Compare(b.RRFScore, a.RRFScore) })
	return fused
}

func cosine(a, b []float64) float64 {
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) {
		return 0.0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na <= 0.0 || nb <= 0.0 {
		return 0.0
	}
	return dot / math.Sqrt(na*nb)
}

// pairSimilarity is the redundancy similarity between two chunks: dense cosine (clamped ≥0) when both carry
// a vector, else Jaccard token overlap. Exact port of _pair_similarity.
func pairSimilarity(a, b Hit) float64 {
	if len(a.Vector) > 0 && len(b.Vector) > 0 {
		return math.Max(0.0, cosine(a.Vector, b.Vector))
	}
	ta := tokenSet(a.Text)
	tb := tokenSet(b.Text)
	if len(ta) == 0 || len(tb) == 0 {
		return 0.0
	}
	inter := 0
	for t := range ta {
		if tb[t] {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0.0
	}
	return float64(inter) / float64(union)
}

func tokenSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, t := range strings.Fields(strings.ToLower(s)) {
		out[t] = true
	}
	return out
}

// SelectMMRContext picks non-redundant chunks via Maximal Marginal Relevance: mmr = λ·rel - (1-λ)·maxSim,
// with rel max-normalized to the top candidate's RRF+ score. Exact port of select_mmr_context.
func SelectMMRContext(candidates []Hit, lambda float64, maxChunks int) []Hit {
	if len(candidates) == 0 {
		return nil
	}
	rMax := candidates[0].RRFScore
	for _, c := range candidates {
		if c.RRFScore > rMax {
			rMax = c.RRFScore
		}
	}
	remaining := make([]Hit, len(candidates))
	copy(remaining, candidates)
	for i := range remaining {
		if rMax > 1e-12 {
			remaining[i].MMRRel = remaining[i].RRFScore / rMax
		} else {
			remaining[i].MMRRel = 1.0
		}
	}

	var selected []Hit
	maxLoops := min(min(maxChunks, len(candidates)), 50)
	for range maxLoops {
		if len(remaining) == 0 {
			break
		}
		bestScore := -1e9
		bestIdx := -1
		for i, cand := range remaining {
			maxSim := 0.0
			for _, sel := range selected {
				maxSim = math.Max(maxSim, pairSimilarity(cand, sel))
			}
			mmr := lambda*cand.MMRRel - (1.0-lambda)*maxSim
			if mmr > bestScore {
				bestScore = mmr
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			selected = append(selected, remaining[bestIdx])
			remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
		}
	}
	return selected
}

// sentenceSupportBar: a sentence is "supported" when at least this fraction of its content words appear in
// the retrieved context. The answer is judged by the FRACTION of supported sentences.
const sentenceSupportBar = 0.15

var sentenceSplit = regexp.MustCompile(`[.!?]\s+`)
var stopWords = map[string]bool{"the": true, "and": true, "this": true, "that": true, "with": true}

// VerifyGrounding is the lexical grounding check: grounded when the fraction of supported sentences ≥
// threshold. Exact port of verify_grounding. Returns (grounded, fractionSupported rounded to 3dp).
func VerifyGrounding(answerText string, contextHits []Hit, threshold float64) (bool, float64) {
	if strings.TrimSpace(answerText) == "" {
		return true, 1.0
	}
	if len(contextHits) == 0 {
		return false, 0.0
	}
	var sentences []string
	for _, s := range sentenceSplit.Split(answerText, -1) {
		if strings.TrimSpace(s) != "" {
			sentences = append(sentences, strings.TrimSpace(s))
		}
	}
	if len(sentences) == 0 {
		return true, 1.0
	}
	contextWords := map[string]bool{}
	for _, hit := range contextHits {
		blob := strings.ToLower(hit.Text + " " + hit.Context)
		for _, w := range strings.Fields(blob) {
			if len(w) > 2 {
				contextWords[w] = true
			}
		}
	}
	if len(contextWords) == 0 {
		return false, 0.0
	}
	supported, scored := 0, 0
	for i, sent := range sentences {
		if i >= 50 {
			break
		}
		var sentWords []string
		for _, w := range strings.Fields(strings.ToLower(sent)) {
			if len(w) > 2 && !stopWords[w] {
				sentWords = append(sentWords, w)
			}
		}
		if len(sentWords) == 0 {
			continue
		}
		scored++
		covered := 0
		for _, w := range sentWords {
			if contextWords[w] {
				covered++
			}
		}
		if float64(covered)/float64(len(sentWords)) >= sentenceSupportBar {
			supported++
		}
	}
	if scored == 0 {
		return true, 1.0
	}
	fraction := float64(supported) / float64(scored)
	return fraction >= threshold, math.Round(fraction*1000) / 1000
}

// entityCodeRe matches the high-confidence CODES an Acme answer can state and that must not be invented:
// letter-prefixed error/fault/part/serial codes (E-402, HV-102, PA-400, OC400, SN613) and 8-digit case
// numbers. It deliberately ignores bare small numbers (step counts, seconds) and free-text button names —
// those are not verbatim-verifiable without false positives.
var entityCodeRe = regexp.MustCompile(`\b([A-Za-z]{1,3}-?\d{2,4}|\d{8})\b`)
var entityDigits = regexp.MustCompile(`\D+`)

// VerifyEntityGrounding is the precision companion to VerifyGrounding: it checks that every high-confidence
// code the answer states appears in the retrieved context OR in the engineer's own question (a code the
// engineer supplied is legitimately echoed back). A code found in NEITHER is a fabrication signal — the FSE
// must never be sent chasing an error/part number that does not exist. Deliberately LENIENT to avoid false
// refusals: a code is accepted if it appears verbatim, hyphen-normalised, OR its (≥3-digit) number is present
// anywhere in the context/question; only a code whose number is entirely absent is reported. Returns
// (grounded, the ungrounded codes).
func VerifyEntityGrounding(answerText, question string, contextHits []Hit) (bool, []string) {
	codes := entityCodeRe.FindAllString(answerText, -1)
	if len(codes) == 0 {
		return true, nil
	}
	var b strings.Builder
	b.WriteString(strings.ToLower(question))
	for _, h := range contextHits {
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(h.Text))
		b.WriteByte(' ')
		b.WriteString(strings.ToLower(h.Context))
	}
	blob := b.String()
	blobNoHyphen := strings.ReplaceAll(blob, "-", "")
	seen := map[string]bool{}
	var ungrounded []string
	for _, raw := range codes {
		lc := strings.ToLower(raw)
		if seen[lc] {
			continue
		}
		seen[lc] = true
		noHyphen := strings.ReplaceAll(lc, "-", "")
		digits := entityDigits.ReplaceAllString(lc, "")
		if strings.Contains(blob, lc) ||
			strings.Contains(blobNoHyphen, noHyphen) ||
			(len(digits) >= 3 && strings.Contains(blob, digits)) {
			continue
		}
		ungrounded = append(ungrounded, raw)
	}
	return len(ungrounded) == 0, ungrounded
}

func idOr(id, prefix string, idx int) string {
	if strings.TrimSpace(id) != "" {
		return id
	}
	return prefix + itoa(idx)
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

// Grounded entity resolution + scoped retrieval — the "look it up like an engineer" reflex.
//
// BUSINESS PURPOSE: an FSE references documents and cases in shorthand ("memo 17", "case 2824", "QA-11"), but
// the corpus stores canonical forms ("MEMO-17_…", case_number "00002824"). Single-shot similarity search misses
// these: BM25 has zero overlap between "2824" and "00002824", and a whole-sentence vector drowns a 4-chunk memo
// under 5,900 generic chunks. This resolves an EXPLICIT reference to the real entity and retrieves WITHIN it, so
// asking about the contents of a specific doc/case actually finds them.
// GROUNDED BY CONSTRUCTION: a reference resolves ONLY if it names an entity that exists in the loaded corpus
// (no invented scopes), and only an explicit "case N" / "memo N" / "<code>" phrase triggers it — a bare
// question never scopes. The post-generation grounding gate still runs, so scoping never licenses a fabrication.
// CRITICALITY: HIGH (retrieval recall for reference lookups). Depends on Store rows only.
package rag

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// caseRefRe: an EXPLICIT case reference — "case", "ticket", or "#" + 1–8 digits.
	caseRefRe = regexp.MustCompile(`(?i)(?:\b(?:case|ticket)\s*:?\s*#?|#)\s*0*(\d{1,8})\b`)
	// docCodeRe: a lettered document code anywhere in the query — "memo 17", "field memo 17", "MEMO-17", "qa 11", "QA-1", "DOC-000".
	docCodeRe = regexp.MustCompile(`(?i)\b(?:field\s+)?(memo|qa|sop|wi|doc)[\s-]*0*(\d{1,3})`)
	// titleCodeRe: the same code, anchored to the START of a document title
	titleCodeRe = regexp.MustCompile(`(?i)^(?:field\s+)?(memo|qa|sop|wi|doc)[\s-]*0*(\d{1,3})`)
)

func normalizeCode(prefix, num string) string {
	n, _ := strconv.Atoi(num) // strip leading zeros so "QA-01" and "qa 1" both canonicalize to "QA-1"
	return strings.ToUpper(prefix) + "-" + strconv.Itoa(n)
}

// docCodeOf returns the canonical code a title declares at its start ("MEMO-17_…" → "MEMO-17"), or "".
func docCodeOf(title string) string {
	m := titleCodeRe.FindStringSubmatch(strings.TrimSpace(title))
	if m == nil {
		return ""
	}
	return normalizeCode(m[1], m[2])
}

// EntityRegistry indexes the entities that actually exist in the loaded corpus, for grounded resolution.
type EntityRegistry struct {
	caseNumbers map[string]bool     // "00002824" → exists (ingested)
	docsByCode  map[string][]string // "MEMO-17" → the doc_ids that carry that code (a code may span attachments)
	docIDs      map[string]bool     // direct doc_id index
}

// NewEntityRegistry builds the registry from the corpus rows (one pass).
func NewEntityRegistry(rows []Hit) *EntityRegistry {
	r := &EntityRegistry{
		caseNumbers: map[string]bool{},
		docsByCode:  map[string][]string{},
		docIDs:      map[string]bool{},
	}
	seen := map[string]bool{}
	for i := range rows {
		h := &rows[i]
		if h.CaseNumber != "" {
			r.caseNumbers[h.CaseNumber] = true
		}
		if h.DocID != "" {
			r.docIDs[h.DocID] = true
		}
		if code := docCodeOf(h.Title); code != "" && h.DocID != "" {
			key := code + "\x00" + h.DocID
			if !seen[key] {
				seen[key] = true
				r.docsByCode[code] = append(r.docsByCode[code], h.DocID)
			}
		}
	}
	return r
}

// ResolvedScope is a grounded doc/case scope parsed from a query, plus the residual query to search WITHIN it.
type ResolvedScope struct {
	Label    string           // "Case 00003300" or "MEMO-17" — for telemetry
	Residual string           // the query with the anchor phrase removed — what to rank chunks WITHIN the scope by
	Match    func(h Hit) bool // reports whether a chunk is inside the scope
}

// ResolveScope parses an explicit case/doc reference and, if it names a REAL corpus entity, returns the scope to
// retrieve within. Case reference wins over a doc code (a case number is the more specific anchor). Returns
// ok=false when the query has no explicit reference or the reference names nothing in the corpus.
func (r *EntityRegistry) ResolveScope(query string) (ResolvedScope, bool) {
	if m := caseRefRe.FindStringSubmatchIndex(query); m != nil {
		if n, err := strconv.Atoi(query[m[2]:m[3]]); err == nil {
			padded := fmt.Sprintf("%08d", n)
			if r.caseNumbers[padded] {
				cn := padded
				return ResolvedScope{
					Label:    "Case " + cn,
					Residual: residualQuery(query, m[0], m[1]),
					Match:    func(h Hit) bool { return h.CaseNumber == cn },
				}, true
			}
		}
	}
	if m := docCodeRe.FindStringSubmatchIndex(query); m != nil {
		code := normalizeCode(query[m[2]:m[3]], query[m[4]:m[5]])
		if docs := r.docsByCode[code]; len(docs) > 0 {
			set := make(map[string]bool, len(docs))
			for _, d := range docs {
				set[d] = true
			}
			return ResolvedScope{
				Label:    code,
				Residual: residualQuery(query, m[0], m[1]),
				Match:    func(h Hit) bool { return set[h.DocID] },
			}, true
		}
	}
	// Bare number query (e.g. user typed "2824" or "00002824" alone)
	trimmed := strings.TrimSpace(query)
	if n, err := strconv.Atoi(trimmed); err == nil {
		padded := fmt.Sprintf("%08d", n)
		if r.caseNumbers[padded] {
			cn := padded
			return ResolvedScope{
				Label:    "Case " + cn,
				Residual: "",
				Match:    func(h Hit) bool { return h.CaseNumber == cn },
			}, true
		}
	}
	return ResolvedScope{}, false
}

// ResolveExplicitScope binds a query directly to a requested case or document entity.
//
// BUSINESS PURPOSE: Restricts retrieval to a single selected entity, providing noise-free deep reading.
// CRITICALITY: HIGH for specific document and case investigation.
// INTERCONNECTIONS: Called by gorag.GenerateChat and rag.RetrieveContext.
func (r *EntityRegistry) ResolveExplicitScope(scopeType, ref string) (ResolvedScope, bool) {
	if r == nil || strings.TrimSpace(ref) == "" {
		return ResolvedScope{}, false
	}
	cleanRef := strings.TrimSpace(ref)

	// Case scope: e.g. "00002824", "2824", "Case 00002824", "#2824"
	if strings.EqualFold(scopeType, "case") {
		numStr := strings.TrimPrefix(cleanRef, "Case")
		numStr = strings.TrimPrefix(strings.TrimSpace(numStr), "case")
		numStr = strings.TrimPrefix(strings.TrimSpace(numStr), "#")
		if n, err := strconv.Atoi(strings.TrimSpace(numStr)); err == nil {
			padded := fmt.Sprintf("%08d", n)
			if r.caseNumbers[padded] {
				cn := padded
				return ResolvedScope{
					Label:    "Case " + cn,
					Residual: "",
					Match:    func(h Hit) bool { return h.CaseNumber == cn },
				}, true
			}
		}
		return ResolvedScope{}, false
	}

	// Document scope: e.g. "MEMO-17", "memo 17", or direct doc_id
	if strings.EqualFold(scopeType, "document") {
		if m := docCodeRe.FindStringSubmatch(cleanRef); m != nil {
			code := normalizeCode(m[1], m[2])
			if docs := r.docsByCode[code]; len(docs) > 0 {
				set := make(map[string]bool, len(docs))
				for _, d := range docs {
					set[d] = true
				}
				return ResolvedScope{
					Label:    code,
					Residual: "",
					Match:    func(h Hit) bool { return set[h.DocID] },
				}, true
			}
		}
		upperCode := strings.ToUpper(cleanRef)
		if docs := r.docsByCode[upperCode]; len(docs) > 0 {
			set := make(map[string]bool, len(docs))
			for _, d := range docs {
				set[d] = true
			}
			return ResolvedScope{
				Label:    upperCode,
				Residual: "",
				Match:    func(h Hit) bool { return set[h.DocID] },
			}, true
		}
		if r.docIDs[cleanRef] {
			docID := cleanRef
			return ResolvedScope{
				Label:    cleanRef,
				Residual: "",
				Match:    func(h Hit) bool { return h.DocID == docID },
			}, true
		}
	}

	return ResolvedScope{}, false
}

// NormalizeQueryEntities converts shorthand case references (e.g. "case 2824", "#2824", "in 2824")
// and document codes (e.g. "memo 17", "field memo 17") into their canonical forms ("Case 00002824", "MEMO-17")
// if and only if they match an entity existing in the registry.
//
// BUSINESS PURPOSE: Bridges engineer conversational shorthand to canonical indexed tokens for BM25 and vector search.
// CRITICALITY: HIGH (eliminates false zero-recall retrievals on format variations).
// INTERCONNECTIONS: Called by gorag.GenerateChat and rag.RetrieveContext before intent routing and retrieval.
func (r *EntityRegistry) NormalizeQueryEntities(query string) string {
	if r == nil || len(query) == 0 {
		return query
	}

	// 1. Normalize document codes: "field memo 17", "memo 17" -> "MEMO-17"
	norm := docCodeRe.ReplaceAllStringFunc(query, func(match string) string {
		sub := docCodeRe.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		code := normalizeCode(sub[1], sub[2])
		if len(r.docsByCode[code]) > 0 {
			return code
		}
		return match
	})

	// 2. Normalize explicit case references: "case 2824", "#2824", "ticket 2824" -> "Case 00002824"
	norm = caseRefRe.ReplaceAllStringFunc(norm, func(match string) string {
		sub := caseRefRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		n, err := strconv.Atoi(sub[1])
		if err != nil {
			return match
		}
		padded := fmt.Sprintf("%08d", n)
		if r.caseNumbers[padded] {
			return "Case " + padded
		}
		return match
	})

	// 3. If the entire query is a bare number matching an ingested case -> "Case 00002824"
	trimmed := strings.TrimSpace(norm)
	if n, err := strconv.Atoi(trimmed); err == nil {
		padded := fmt.Sprintf("%08d", n)
		if r.caseNumbers[padded] {
			return "Case " + padded
		}
	}

	return norm
}

// residualQuery removes the anchor phrase [start:end) from the query and tidies the leftover connective
// ("in memo 17, what …" → "what …"), so the residual is a clean search string for ranking within the scope.
func residualQuery(query string, start, end int) string {
	rest := strings.Join(strings.Fields(query[:start]+" "+query[end:]), " ")
	rest = strings.TrimLeft(rest, " ,.-")
	// drop a leading connective the anchor left behind ("in", "for", "about", "within", "from", "on", "per")
	lead := regexp.MustCompile(`^(?i)(in|for|about|within|from|on|per|according to|inside)\b[\s,]*`)
	return strings.TrimSpace(lead.ReplaceAllString(rest, ""))
}

// scopedHits ranks the corpus chunks inside a resolved scope by cosine to the search vector, returning the top
// k text chunks. It replaces the flat similarity search when a query names a specific doc/case — the needle is
// no longer drowned by the whole corpus.
func scopedHits(rows []Hit, sc ResolvedScope, searchVec []float64, k int) []Hit {
	type scored struct {
		h Hit
		s float64
	}
	var pool []scored
	for i := range rows {
		h := rows[i]
		if h.Source == "document.figure" {
			continue // rank text chunks; figures ride along via the answer path, never ranked by caption
		}
		if sc.Match(h) {
			pool = append(pool, scored{h, cosine(searchVec, h.Vector)})
		}
	}
	sort.SliceStable(pool, func(i, j int) bool { return pool[i].s > pool[j].s })
	if k > 0 && len(pool) > k {
		pool = pool[:k]
	}
	out := make([]Hit, len(pool))
	for i, p := range pool {
		out[i] = p.h
	}
	return out
}

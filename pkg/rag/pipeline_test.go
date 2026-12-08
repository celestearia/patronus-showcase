package rag

import (
	"context"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

// CROSS-LANGUAGE PARITY: buckets are Python's int(md5(tok).hexdigest(),16)%256 (computed offline).
// If Go's HashEmbedder drifts from embed._hash_embed, the whole "corpus parity" premise breaks.
func TestHashEmbedMatchesPythonBuckets(t *testing.T) {
	want := map[string]int{"cat": 216, "clock": 211, "hv": 77}
	for tok, bucket := range want {
		v, _ := HashEmbedder{Dim: hashDim}.Embed(context.Background(), tok)
		// single token, pos 0 -> value 1.0 at its bucket, L2-normalized -> one-hot 1.0.
		if !approx(v[bucket], 1.0) {
			t.Errorf("token %q should be one-hot at bucket %d, got v[%d]=%v", tok, bucket, bucket, v[bucket])
		}
		nonzero := 0
		for _, x := range v {
			if x != 0 {
				nonzero++
			}
		}
		if nonzero != 1 {
			t.Errorf("token %q: expected exactly 1 nonzero bucket, got %d", tok, nonzero)
		}
	}
}

func TestHashEmbedDegenerate(t *testing.T) {
	v, _ := HashEmbedder{Dim: hashDim}.Embed(context.Background(), "   ")
	for _, x := range v {
		if x != 0 {
			t.Fatal("whitespace-only text -> all-zero vector (norm floored to 1)")
		}
	}
	// "cat clock": pos-weighted 1/(1+pos%32) -> cat(pos0)=1.0, clock(pos1)=0.5, norm=sqrt(1.25).
	v, _ = HashEmbedder{Dim: hashDim}.Embed(context.Background(), "cat clock")
	norm := math.Sqrt(1.0 + 0.25)
	if !approx(v[216], 1.0/norm) || !approx(v[211], 0.5/norm) {
		t.Errorf("two-token vector not L2-normalized: v[216]=%v v[211]=%v", v[216], v[211])
	}
}

// The faithful tokenizer must mirror LanceDB's pipeline: stem, drop stopwords, ascii-fold, cap length.
func TestTokenizeFTSPipeline(t *testing.T) {
	// stopwords ("the","for","on") removed; content words stemmed (Snowball English).
	got := tokenizeFTS("Cleaning the cartridge procedures for storage on startup")
	want := []string{"clean", "cartridg", "procedur", "storag", "startup"}
	if len(got) != len(want) {
		t.Fatalf("tokens = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("token[%d] = %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
	// query and doc stem identically -> "cleaning" matches a doc that says "clean".
	if a, b := tokenizeFTS("cleaning"), tokenizeFTS("cleaned"); len(a) == 0 || len(b) == 0 || a[0] != b[0] {
		t.Errorf("cleaning/cleaned should share a stem: %v vs %v", a, b)
	}
	// ascii folding: accented -> ascii, then stemmed.
	if toks := tokenizeFTS("café"); len(toks) != 1 || toks[0] != "cafe" {
		t.Errorf("café should fold to cafe, got %v", toks)
	}
	// max_token_length: a >40-byte token is dropped.
	if toks := tokenizeFTS(strings.Repeat("x", 41)); len(toks) != 0 {
		t.Errorf("41-char token should be dropped, got %v", toks)
	}
	// hyphenated code still splits into hv/102 (both survive stemming/stopwords).
	if toks := tokenizeFTS("HV-102"); len(toks) != 2 || toks[0] != "hv" || toks[1] != "102" {
		t.Errorf("HV-102 -> [hv 102], got %v", toks)
	}
}

func TestBM25KnownScore(t *testing.T) {
	// 2 docs equal length, "cat" in d0 only. tf/len factor collapses to 1, so score == idf(cat).
	m := NewBM25([]Hit{{ID: "d0", Text: "the cat sat"}, {ID: "d1", Text: "the dog ran"}})
	want := math.Log(1.0 + (2.0-1.0+0.5)/(1.0+0.5)) // idf with df=1, n=2
	if got := m.score([]string{"cat"}, 0); math.Abs(got-want) > 1e-9 {
		t.Errorf("BM25(cat,d0) = %v, want idf = %v", got, want)
	}
	if s := m.score([]string{"cat"}, 1); s != 0 {
		t.Errorf("d1 has no cat -> 0, got %v", s)
	}
}

func TestBM25TFSaturates(t *testing.T) {
	m := NewBM25([]Hit{
		{ID: "a", Text: "clock a b c d e f g h i"},
		{ID: "b", Text: "clock clock clock clock clock a b c d e"}, // same length isolates tf
	})
	s1, s5 := m.score([]string{"clock"}, 0), m.score([]string{"clock"}, 1)
	if !(s5 > s1) || !(s5 < 5*s1) {
		t.Errorf("tf must saturate: s1=%v s5=%v (want s1<s5<5*s1)", s1, s5)
	}
}

func TestBM25SearchAndFilter(t *testing.T) {
	m := NewBM25([]Hit{
		{ID: "1", Text: "reset the aspen clock", Source: "salesforce.case"},
		{ID: "2", Text: "electroporation buffer storage", Source: "document"},
		{ID: "3", Text: "hv-102 high voltage fault", Source: "salesforce.case"},
	})
	if hits := m.Search("clock", 5, ""); len(hits) != 1 || hits[0].ID != "1" {
		t.Fatalf("want doc 1, got %+v", hits)
	}
	// hyphenated code splits into "hv" and "102" — both index; query hits doc 3.
	if hits := m.Search("hv-102", 5, ""); len(hits) == 0 || hits[0].ID != "3" {
		t.Errorf("hv-102 should hit doc 3, got %+v", hits)
	}
	// source filter excludes the document row.
	if hits := m.Search("buffer", 5, "salesforce.case"); hits != nil {
		t.Errorf("case scope should exclude the document, got %+v", hits)
	}
	if m.Search("clock", 0, "") != nil {
		t.Error("k=0 -> nil")
	}
	if m.Search("nonexistent", 5, "") != nil {
		t.Error("absent term -> nil")
	}
	if NewBM25(nil).Search("clock", 5, "") != nil {
		t.Error("empty corpus -> nil")
	}
}

func TestDenseSearchDistanceAndFilter(t *testing.T) {
	s := &Store{Rows: []Hit{
		{ID: "near", Source: "salesforce.case", Vector: []float64{1, 0}},
		{ID: "orth", Source: "salesforce.case", Vector: []float64{0, 1}},
		{ID: "doc", Source: "document", Vector: []float64{1, 0}},
	}}
	hits := s.DenseSearch([]float64{1, 0}, 5, "salesforce.case")
	if len(hits) != 2 || hits[0].ID != "near" {
		t.Fatalf("nearest-first + case filter: got %+v", hits)
	}
	if !approx(hits[0].Distance, 0.0) { // identical -> cosine 1 -> distance 0
		t.Errorf("identical vector distance = %v, want 0", hits[0].Distance)
	}
	if !approx(hits[1].Distance, 1.0) { // orthogonal -> cosine 0 -> distance 1
		t.Errorf("orthogonal distance = %v, want 1", hits[1].Distance)
	}
	if s.DenseSearch([]float64{1, 0}, 0, "") != nil {
		t.Error("k=0 -> nil")
	}
	if (&Store{}).DenseSearch([]float64{1, 0}, 5, "") != nil {
		t.Error("empty store -> nil")
	}
}

func TestCheckInputBothSidesOfThresholds(t *testing.T) {
	if CheckInput("ab").Allowed { // 2 < min 3
		t.Error("2 chars should be too_short")
	}
	if !CheckInput("abc").Allowed { // exactly 3 = min, allowed
		t.Error("3 chars (== min) should be allowed")
	}
	if CheckInput("  a  ").Allowed { // trimmed to 1 char
		t.Error("whitespace-padded single char should be too_short after trim")
	}
	// A unicode question is measured by code point, not byte: 3 runes is 9 bytes here, and a byte-based
	// min would have let a 1-rune question through.
	if CheckInput("電源").Allowed {
		t.Error("2 runes (6 bytes) should be too_short")
	}
	if !CheckInput("電源断").Allowed {
		t.Error("3 runes should be allowed")
	}
}

// LENGTH IS NOT A REFUSAL — the bug this guards. A 500-char ceiling refused the most useful question an
// engineer asks (paste the log, paste the customer's mail, then ask), which is exactly the input the
// pipeline is best at. Every length above the old ceiling must be ALLOWED.
func TestALongQuestionIsAnsweredNotRefused(t *testing.T) {
	for _, n := range []int{499, 500, 501, 2048, 2049, 32000, 500000} {
		d := CheckInput(strings.Repeat("a ", n/2))
		if !d.Allowed {
			t.Errorf("a %d-char question was refused (%s): length must never refuse", n, d.Reason)
		}
	}
}

func TestCapRetrievalQueryLeavesAFittingQuestionUntouched(t *testing.T) {
	for _, q := range []string{
		"how do I change the clock on a Ginkgo",
		strings.Repeat("a", maxRetrievalQueryChars-1),
		strings.Repeat("a", maxRetrievalQueryChars), // exactly at budget: not over, so not cut
	} {
		if got := CapRetrievalQuery(q); got != q {
			t.Errorf("a question of %d runes (budget %d) was altered: %d runes out",
				len([]rune(q)), maxRetrievalQueryChars, len([]rune(got)))
		}
	}
}

// The budget exists to keep the query inside the embedder's num_ctx, so it is a HARD bound: a token is never
// shorter than one character, so runes <= maxRetrievalQueryChars proves tokens <= embedNumCtx. Probed with
// text the naive implementations break on — multi-byte runes (a byte cut would split one), no whitespace at
// all (a word-boundary cut would return nothing), and whitespace-only.
func TestCapRetrievalQueryNeverExceedsTheEmbedderBudget(t *testing.T) {
	cases := map[string]string{
		"ascii words":    strings.Repeat("hvps fault ", 4000),
		"one long word":  strings.Repeat("a", 9000),
		"cjk no spaces":  strings.Repeat("電源が入らない", 2000),
		"emoji":          strings.Repeat("🔧", 5000),
		"newlines only":  strings.Repeat("\n", 9000),
		"tabs and words": strings.Repeat("row\tvalue\n", 3000),
		"whitespace":     strings.Repeat(" ", 9000),
	}
	for name, in := range cases {
		out := CapRetrievalQuery(in)
		if n := len([]rune(out)); n > maxRetrievalQueryChars {
			t.Errorf("%s: capped query is %d runes, over the %d budget", name, n, maxRetrievalQueryChars)
		}
		if !utf8.ValidString(out) {
			t.Errorf("%s: cut produced invalid UTF-8 — a byte-level cut split a rune", name)
		}
	}
}

// A blob with no word boundary must keep its CHARACTERS. Returning the elision marker alone would embed an
// effectively EMPTY query, whose vector validateVector happily accepts — a silent retrieval failure, which is
// the whole class of bug the cap exists to prevent. Asserted on the content with the marker REMOVED: a test
// that only checks the output is non-empty passes on an implementation that drops everything but the marker
// (a surviving mutant, caught here).
func TestCapRetrievalQueryNeverEmptiesABlob(t *testing.T) {
	for name, in := range map[string]string{
		"base64": strings.Repeat("QUJDREVG", 2000),
		"json":   strings.Repeat(`{"a":1,"b":2},`, 1000),
		"cjk":    strings.Repeat("電源が入らない", 2000),
	} {
		content := strings.TrimSpace(strings.ReplaceAll(CapRetrievalQuery(in), "…", ""))
		if n := len([]rune(content)); n < maxRetrievalQueryChars/2 {
			t.Errorf("%s: a long blob capped to %d runes of content — the budget is %d and there is no "+
				"word boundary to lose, so nearly all of it should survive", name, n, maxRetrievalQueryChars)
		}
	}
}

// Head AND tail, because the engineer's actual question sits at one end or the other of a long paste:
// paste-then-ask puts it last, ask-then-paste puts it first. A head-only cut loses the first kind entirely.
func TestCapRetrievalQueryKeepsBothEndsOfALongPaste(t *testing.T) {
	noise := strings.Repeat("TRACE module=hvps level=info value=12.4 ", 400)
	for name, q := range map[string]string{
		"paste then ask": noise + " what is causing the HVPSFAULT",
		"ask then paste": "what is causing the HVPSFAULT " + noise,
	} {
		out := CapRetrievalQuery(q)
		if !strings.Contains(out, "HVPSFAULT") {
			t.Errorf("%s: the engineer's own question was cut out of the retrieval query", name)
		}
		if !strings.Contains(out, "…") {
			t.Errorf("%s: the elision is not marked", name)
		}
	}
}

// Words, not fragments: a half word is noise to the embedder and matches nothing in BM25.
func TestCapRetrievalQueryCutsOnWordBoundaries(t *testing.T) {
	out := CapRetrievalQuery(strings.Repeat("electroporation ", 1000))
	for _, part := range strings.Fields(strings.ReplaceAll(out, "…", " ")) {
		if part != "electroporation" {
			t.Errorf("cut left a partial word %q", part)
		}
	}
}

func TestCheckRetrievalDistanceFloor(t *testing.T) {
	if CheckRetrieval(nil, false).Allowed {
		t.Error("no hits -> refuse")
	}
	if !CheckRetrieval([]Hit{{Distance: maxTopDistance}}, true).Allowed { // exactly at floor -> allowed (> is strict)
		t.Error("distance == floor should be allowed (strict >)")
	}
	if CheckRetrieval([]Hit{{Distance: maxTopDistance + 1e-9}}, true).Allowed {
		t.Error("distance just over floor should refuse")
	}
	// BM25-origin hit (no distance): must NOT be gated as 0.0-distance and wrongly allowed past the floor.
	if !CheckRetrieval([]Hit{{Distance: 0.99}}, false).Allowed {
		t.Error("hasDistance=false should skip the floor check entirely")
	}
}

// Internal (authenticated) audience: contact PII is legitimately useful and must pass through UNCHANGED.
func TestScrubOutput_InternalAudienceKeepsContactPII(t *testing.T) {
	in := "Call John on +1 (555) 123-4567 or email john.doe@example.com; alt 555.987.6543."
	if got := ScrubOutput(in, true); got != in {
		t.Errorf("internal audience must not scrub contact PII:\n in=%q\ngot=%q", in, got)
	}
}

// External/customer audience: email addresses and phone numbers (many formats) MUST be redacted.
func TestScrubOutput_ExternalAudienceRedactsContactPII(t *testing.T) {
	cases := []struct {
		name, in, gonePart, wantMarker string
	}{
		{"email", "contact john.doe@example.com for parts", "john.doe@example.com", "[email]"},
		{"us dashes", "call 555-123-4567 today", "555-123-4567", "[phone]"},
		{"us dots", "call 555.123.4567 today", "555.123.4567", "[phone]"},
		{"us spaces", "call 555 123 4567 today", "555 123 4567", "[phone]"},
		{"us parens", "call (555) 123-4567 today", "555", "[phone]"},
		{"uk 0800 4-3-4", "Support is 0800 000 0000 during hours", "0800 000 0000", "[phone]"}, // placeholder digits: a test must not carry a real published line
		{"intl uk", "ring +44 20 7946 0958 now", "+44 20 7946 0958", "[phone]"},
		{"intl us plus", "ring +1-555-123-4567 now", "+1-555-123-4567", "[phone]"},
	}
	for _, c := range cases {
		got := ScrubOutput(c.in, false)
		if strings.Contains(got, c.gonePart) {
			t.Errorf("%s: contact PII leaked: %q still contains %q", c.name, got, c.gonePart)
		}
		if !strings.Contains(got, c.wantMarker) {
			t.Errorf("%s: expected marker %q in %q", c.name, c.wantMarker, got)
		}
	}
}

// The phone regex must NOT mangle technical identifiers that an Acme answer is full of. Redacting a case/serial/
// part number or a date would corrupt a correct answer — a worse failure than a rare missed bare-digit phone
// (bare unformatted runs are indistinguishable from IDs, so they are deliberately left to the ministral pass).
func TestScrubOutput_ExternalAudienceKeepsTechnicalIdentifiers(t *testing.T) {
	intact := []string{
		"case 00012345 is resolved",       // 8-digit case number
		"order 1234567890 shipped",        // bare 10-digit run (no phone formatting)
		"logged 2026-09-14 at the site",   // ISO date (4-2-2, never 3-3-4)
		"opened 09/14/2026 by the FSE",    // US date (slash separators aren't phone separators)
		"upgrade to SW3.1 first",          // version
		"gateway at 192.168.1.1 responds", // IPv4 address
		"replace part MAN-45 now",         // part number
		"error E1234 on boot",             // error code
		"serial SN-100200300 on the unit", // serial number
	}
	for _, in := range intact {
		if got := ScrubOutput(in, false); got != in {
			t.Errorf("technical identifier was mangled:\n in=%q\ngot=%q", in, got)
		}
	}
}

package rag

import "testing"

func testCorpusRows() []Hit {
	return []Hit{
		{ID: "m1", DocID: "doc:memo-17-x", Title: "MEMO-17_Acme Instrument Proprietary Parameters_v1.0", Source: "document", Text: "proprietary parameters table", Vector: []float64{1, 0, 0}},
		{ID: "m2", DocID: "doc:memo-17-x", Title: "MEMO-17_Acme Instrument Proprietary Parameters_v1.0", Source: "document", Text: "calibration voltages", Vector: []float64{0, 1, 0}},
		{ID: "q1", DocID: "doc:qa-11-x", Title: "QA-11 Attachment 1 - Hazards Analysis template_v2.0", Source: "document", Text: "hazards", Vector: []float64{0, 0, 1}},
		{ID: "c1", DocID: "sfcase:00003300", CaseNumber: "00003300", Title: "Case 00003300: no display", Source: "salesforce.case", Text: "resolution: reseated the board", Vector: []float64{1, 0, 0}},
		{ID: "g1", DocID: "doc:ginkgo", Title: "Arbor Ginkgo Operating Manual", Source: "document", Text: "general", Vector: []float64{0, 0, 1}},
	}
}

func TestDocCodeOf(t *testing.T) {
	cases := map[string]string{
		"MEMO-17_Acme Instrument Proprietary Parameters_v1.0":                  "MEMO-17",
		"QA-1 Documentation Control_v3.0":                                      "QA-1",
		"QA-11 Attachment 1 - Hazards Analysis template_v2.0":                  "QA-11",
		"DOC-000 Acme Product Portfolio and Electroporation Technology Primer": "DOC-0",
		"Arbor Ginkgo Operating Manual":                                        "", // no code
		"Guidance for Protocol Usage_09SEP2024":                                "", // not a coded doc
	}
	for title, want := range cases {
		if got := docCodeOf(title); got != want {
			t.Errorf("docCodeOf(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestResolveScope(t *testing.T) {
	reg := NewEntityRegistry(testCorpusRows())

	// loose doc reference resolves to the canonical code + a residual to search within it
	if sc, ok := reg.ResolveScope("in memo 17, what are the proprietary parameters"); !ok {
		t.Error("`memo 17` must resolve to MEMO-17")
	} else {
		if sc.Label != "MEMO-17" {
			t.Errorf("label = %q, want MEMO-17", sc.Label)
		}
		if sc.Residual != "what are the proprietary parameters" {
			t.Errorf("residual = %q, want the question minus the anchor + connective", sc.Residual)
		}
		if !sc.Match(Hit{DocID: "doc:memo-17-x"}) || sc.Match(Hit{DocID: "doc:ginkgo"}) {
			t.Error("Match must include the memo-17 doc and exclude others")
		}
	}

	// exact form resolves too
	if _, ok := reg.ResolveScope("MEMO-17 parameters"); !ok {
		t.Error("`MEMO-17` (exact) must resolve")
	}

	// explicit case reference pads to 8 digits and resolves to that case
	if sc, ok := reg.ResolveScope("what did case 3300 resolve"); !ok {
		t.Error("`case 3300` must resolve to 00003300")
	} else if sc.Label != "Case 00003300" || !sc.Match(Hit{CaseNumber: "00003300"}) {
		t.Errorf("case scope wrong: %+v", sc)
	}

	// a case that does NOT exist in the corpus must NOT resolve (no invented scope)
	if _, ok := reg.ResolveScope("case 9999 status"); ok {
		t.Error("a case absent from the corpus must not resolve")
	}
	// a doc code that does NOT exist must NOT resolve
	if _, ok := reg.ResolveScope("what does QA-99 say"); ok {
		t.Error("a doc code absent from the corpus must not resolve")
	}
	// a bare question with no explicit reference must NOT scope
	if _, ok := reg.ResolveScope("how do I change the time"); ok {
		t.Error("a bare question must not scope")
	}
	// a bare 4-digit number (year/quantity) without the `case` prefix must NOT scope
	if _, ok := reg.ResolveScope("what happened in 3300"); ok {
		t.Error("a bare number must not be read as a case reference")
	}
}

func TestScopedHits(t *testing.T) {
	rows := testCorpusRows()
	reg := NewEntityRegistry(rows)
	sc, ok := reg.ResolveScope("in memo 17, proprietary parameters")
	if !ok {
		t.Fatal("expected memo-17 scope")
	}
	// rank the memo-17 chunks by a vector nearest m1; must return ONLY memo-17 chunks, m1 first.
	hits := scopedHits(rows, sc, []float64{1, 0, 0}, 5)
	if len(hits) != 2 {
		t.Fatalf("expected the 2 memo-17 text chunks, got %d", len(hits))
	}
	if hits[0].ID != "m1" {
		t.Errorf("nearest chunk must rank first, got %s", hits[0].ID)
	}
	for _, h := range hits {
		if h.DocID != "doc:memo-17-x" {
			t.Errorf("scoped hits must all be inside the scope, got %s", h.DocID)
		}
	}
}

func TestNormalizeQueryEntities(t *testing.T) {
	rows := testCorpusRows()
	reg := NewEntityRegistry(rows)

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "case prefix with 4 digits",
			input: "what did case 3300 resolve?",
			want:  "what did Case 00003300 resolve?",
		},
		{
			name:  "hash prefix with 4 digits",
			input: "status of #3300",
			want:  "status of Case 00003300",
		},
		{
			name:  "ticket prefix with 4 digits",
			input: "check ticket 3300 notes",
			want:  "check Case 00003300 notes",
		},
		{
			name:  "field memo shorthand",
			input: "details in field memo 17 table",
			want:  "details in MEMO-17 table",
		},
		{
			name:  "memo shorthand",
			input: "parameters in memo 17",
			want:  "parameters in MEMO-17",
		},
		{
			name:  "bare existing case query",
			input: "3300",
			want:  "Case 00003300",
		},
		{
			name:  "negative control: non-existent case",
			input: "what about case 9999?",
			want:  "what about case 9999?",
		},
		{
			name:  "negative control: year and quantity",
			input: "what happened in 2024 with 5000 cells",
			want:  "what happened in 2024 with 5000 cells",
		},
		{
			name:  "negative control: non-existent memo",
			input: "check memo 99",
			want:  "check memo 99",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := reg.NormalizeQueryEntities(tc.input)
			if got != tc.want {
				t.Errorf("NormalizeQueryEntities(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestResolveExplicitScope(t *testing.T) {
	rows := testCorpusRows()
	reg := NewEntityRegistry(rows)

	t.Run("explicit case scope with padded number", func(t *testing.T) {
		sc, ok := reg.ResolveExplicitScope("case", "00003300")
		if !ok {
			t.Fatalf("expected scope to resolve for case 00003300")
		}
		if sc.Label != "Case 00003300" {
			t.Errorf("unexpected label: %s", sc.Label)
		}
		if !sc.Match(Hit{CaseNumber: "00003300"}) {
			t.Errorf("expected match on case 00003300")
		}
		if sc.Match(Hit{CaseNumber: "00009999"}) {
			t.Errorf("expected no match on case 00009999")
		}
	})

	t.Run("explicit case scope with shorthand number", func(t *testing.T) {
		sc, ok := reg.ResolveExplicitScope("case", "3300")
		if !ok {
			t.Fatalf("expected scope to resolve for case 3300")
		}
		if sc.Label != "Case 00003300" {
			t.Errorf("unexpected label: %s", sc.Label)
		}
	})

	t.Run("explicit document scope with code", func(t *testing.T) {
		sc, ok := reg.ResolveExplicitScope("document", "memo 17")
		if !ok {
			t.Fatalf("expected scope to resolve for memo 17")
		}
		if sc.Label != "MEMO-17" {
			t.Errorf("unexpected label: %s", sc.Label)
		}
		if !sc.Match(Hit{DocID: "doc:memo-17-x"}) {
			t.Errorf("expected match on doc:memo-17-x")
		}
	})

	t.Run("explicit document scope with direct docID", func(t *testing.T) {
		sc, ok := reg.ResolveExplicitScope("document", "doc:ginkgo")
		if !ok {
			t.Fatalf("expected scope to resolve for direct docID doc:ginkgo")
		}
		if !sc.Match(Hit{DocID: "doc:ginkgo"}) {
			t.Errorf("expected match on doc:ginkgo")
		}
	})

	t.Run("negative control: non-existent case and document", func(t *testing.T) {
		if _, ok := reg.ResolveExplicitScope("case", "9999"); ok {
			t.Errorf("expected non-existent case to fail resolution")
		}
		if _, ok := reg.ResolveExplicitScope("document", "memo 99"); ok {
			t.Errorf("expected non-existent document to fail resolution")
		}
		if _, ok := reg.ResolveExplicitScope("unknown", "3300"); ok {
			t.Errorf("expected unknown scope type to fail resolution")
		}
	})
}

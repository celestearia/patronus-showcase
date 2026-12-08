package rag

import (
	"context"
	"testing"
)

// sourceInScope: "" is the whole corpus; a prefix scope ("document") also matches sub-sources
// ("document.figure") but NOT a lookalike ("documentary"); an exact case scope is unchanged (backward-compat).
func TestSourceInScope(t *testing.T) {
	cases := []struct {
		source, scope string
		want          bool
	}{
		{"document", "", true},
		{"salesforce.case", "", true},
		{"document", "document", true},
		{"document.figure", "document", true},  // figures are reached by a document scope
		{"salesforce.case", "document", false}, // cases excluded from a document scope
		{"document", "salesforce.case", false}, // docs excluded from a case scope
		{"salesforce.case", "salesforce.case", true},
		{"documentary", "document", false}, // NOT a false prefix (the dot is required)
	}
	for _, c := range cases {
		if got := sourceInScope(c.source, c.scope); got != c.want {
			t.Errorf("sourceInScope(%q, %q) = %v, want %v", c.source, c.scope, got, c.want)
		}
	}
}

type fakeEmb struct{ v []float64 }

func (f fakeEmb) Embed(context.Context, string) ([]float64, error) { return f.v, nil }

type fakeGen struct{ out string }

func (f fakeGen) Generate(context.Context, string, string, string) (string, error) { return f.out, nil }

// The safety-critical bypass: ungrounded prose is REFUSED under a normal grounding floor, but a
// prose_generation QueryMode (BypassGrounding) returns it — flagged Drafted — instead of refusing. The query
// vector equals the chunk vector so the retrieval gate passes; the prose has no lexical overlap so grounding
// would otherwise fail.
func TestAnswer_ProseBypassesGrounding(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{{ID: "d0", Source: "document", Title: "Aspen Manual",
		Text: "The clock is set from the settings menu on the touchscreen.", Vector: vec}}}
	bm25 := NewBM25(store.Rows)
	emb := fakeEmb{v: vec}
	gen := fakeGen{out: "Dear customer, thank you for your patience regarding the recent service visit."}
	ctx := context.Background()

	norm, err := Answer(ctx, store, bm25, emb, gen, "draft a thank-you note", 1, QueryMode{GroundingFloor: 0.4})
	if err != nil {
		t.Fatal(err)
	}
	if !norm.Refused {
		t.Errorf("ungrounded prose must refuse WITHOUT bypass, got %+v", norm)
	}

	prose, err := Answer(ctx, store, bm25, emb, gen, "draft a thank-you note", 1, QueryMode{BypassGrounding: true})
	if err != nil {
		t.Fatal(err)
	}
	if prose.Refused {
		t.Errorf("prose bypass must NOT refuse, got %+v", prose)
	}
	if !prose.Drafted {
		t.Errorf("prose bypass must flag Drafted, got %+v", prose)
	}
	if prose.Answer == "" {
		t.Error("prose bypass should return the drafted text")
	}
}

// A document-scoped query must not retrieve case rows (and vice versa) — the scope routing actually filters.
func TestAnswer_DocumentScopeExcludesCases(t *testing.T) {
	vec := []float64{1, 0, 0}
	store := &Store{Rows: []Hit{
		{ID: "doc", Source: "document", Text: "clock settings", Vector: vec},
		{ID: "case", Source: "salesforce.case", Text: "clock settings", Vector: vec},
	}}
	hits := store.DenseSearch(vec, 5, "document")
	for _, h := range hits {
		if h.Source == "salesforce.case" {
			t.Errorf("document scope leaked a case row: %s", h.ID)
		}
	}
	if len(hits) != 1 || hits[0].ID != "doc" {
		t.Errorf("document scope should return only the doc row, got %+v", hits)
	}
}

// TestSourceInScope_CaseScopeCoversEveryTicketingSystem is the decoupling at the retrieval boundary.
//
// The scope token callers pass stays "salesforce.case" for backward compatibility, so the widening has to
// happen inside sourceInScope. The first block is the NO-OP PROOF: on the labels the shipped corpus actually
// holds, the widened function matches exactly what the literal comparison matched.
func TestSourceInScope_CaseScopeCoversEveryTicketingSystem(t *testing.T) {
	shipped := []string{"document", "document.figure", "salesforce.case"}
	for _, chunkSource := range shipped {
		legacy := chunkSource == caseScopeWhere
		if got := sourceInScope(chunkSource, caseScopeWhere); got != legacy {
			t.Errorf("case scope changed for a SHIPPED label: sourceInScope(%q, case) = %v, was %v",
				chunkSource, got, legacy)
		}
	}

	// A ticket from any other system is a case too — that is the point.
	for _, chunkSource := range []string{"zendesk.ticket", "zammad.ticket", "glpi.ticket"} {
		if !sourceInScope(chunkSource, caseScopeWhere) {
			t.Errorf("sourceInScope(%q, case) = false; a case scope must reach every ticketing system", chunkSource)
		}
	}

	// And it must not widen into documents or email, which would turn every case-scoped query into a
	// whole-corpus one and silently change what cases answer with.
	for _, chunkSource := range []string{"document", "document.figure", "outlook.email"} {
		if sourceInScope(chunkSource, caseScopeWhere) {
			t.Errorf("sourceInScope(%q, case) = true; a case scope must not reach non-cases", chunkSource)
		}
	}

	// An unknown label stays out: a corpus built elsewhere must not land in the case scope by default.
	if sourceInScope("jira.issue", caseScopeWhere) {
		t.Error("an unregistered source must not satisfy a case scope")
	}

	// The other scopes are untouched.
	if !sourceInScope("document.figure", "document") || !sourceInScope("anything", "") {
		t.Error("prefix and whole-corpus scoping regressed")
	}
	if sourceInScope("salesforce.case", "document") {
		t.Error("a case leaked into the document scope")
	}
}

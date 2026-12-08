// Brutal table over the source registry, written as "assume it is wrong".
//
// These classifications decide retrieval scope and figure attribution, so the highest-value tests here are
// the ones pinned to the REAL corpora: a registry that misclassifies a shipped source label would silently
// change what every answer is grounded in, and no happy-path test would notice.
package source

import (
	"errors"
	"strings"
	"testing"
)

// TestRegistryMatchesTheShippedCorpora pins the registry against what the production corpora actually hold,
// measured with sqlite: the primary corpus has document/document.figure under "doc:" and salesforce.case
// under "sfcase:", and the email corpus has outlook.email under "doc:". If the registry and the corpus ever
// disagree, live chunks get reclassified and figures start coming from the wrong documents.
func TestRegistryMatchesTheShippedCorpora(t *testing.T) {
	for _, tc := range []struct {
		chunkSource string
		wantKind    Kind
		wantPrefix  string
		provider    string
	}{
		{"document", KindDocument, "doc:", "document"},
		{"document.figure", KindDocument, "doc:", "document"},
		{"salesforce.case", KindCase, "sfcase:", "salesforce"},
		{"outlook.email", KindEmail, "doc:", "outlook"},
	} {
		kind, ok := KindOfSource(tc.chunkSource)
		if !ok || kind != tc.wantKind {
			t.Errorf("KindOfSource(%q) = (%q, %v), want %q", tc.chunkSource, kind, ok, tc.wantKind)
		}
		provider, ok := ProviderOfSource(tc.chunkSource)
		if !ok || provider.ID != tc.provider || provider.DocIDPrefix != tc.wantPrefix {
			t.Errorf("ProviderOfSource(%q) = %+v, want id %q prefix %q",
				tc.chunkSource, provider, tc.provider, tc.wantPrefix)
		}
	}
}

// TestUnknownSourceIsNotGuessed: a corpus built elsewhere may carry labels this build has never seen.
// Defaulting one to "document" would let it donate figures it does not own.
func TestUnknownSourceIsNotGuessed(t *testing.T) {
	for _, unknown := range []string{"", "   ", "jira.issue", "document.figures", "salesforce", "case", "DOCUMENT"} {
		if kind, ok := KindOfSource(unknown); ok {
			t.Errorf("KindOfSource(%q) = (%q, true), want it unclassified", unknown, kind)
		}
		if provider, ok := ProviderOfSource(unknown); ok {
			t.Errorf("ProviderOfSource(%q) = %q, want none", unknown, provider.ID)
		}
	}
}

// TestIsCaseDocID generalises the four `HasPrefix(docID, "sfcase:")` guards in retrieval. The live ids must
// still classify exactly as before, and the ids of a case provider that has no connector yet must classify
// as cases too — the retrieval rule is about the KIND, not about whether a fetcher exists.
func TestIsCaseDocID(t *testing.T) {
	cases := []struct {
		docID string
		want  bool
	}{
		{"sfcase:00001369", true}, // a real id from the shipped corpus
		{"sfcase:", true},         // the bare prefix is still the case namespace
		{"zdticket:12345", true},  // declared-but-unimplemented providers are still cases
		{"zmticket:99", true},
		{"glpiticket:7", true},
		{"doc:manual-003", false},   // documents own figures; they must never read as cases
		{"doc:email-thread", false}, // the EMAIL corpus also uses "doc:" — measured, and must not be a case
		{"", false},
		{"   ", false},
		{"sfcase", false},    // no colon: not the namespace
		{"xsfcase:1", false}, // prefix must be at the START
		{"SFCASE:1", false},  // ids are not case-insensitive
		{"case:1", false},
	}
	for _, tc := range cases {
		if got := IsCaseDocID(tc.docID); got != tc.want {
			t.Errorf("IsCaseDocID(%q) = %v, want %v", tc.docID, got, tc.want)
		}
	}
}

// TestCaseScopeCoversEveryCaseProvider is the decoupling in one assertion: the scope that used to be the
// literal "salesforce.case" now covers every ticketing system, so adding one does not mean finding this
// filter again.
func TestCaseScopeCoversEveryCaseProvider(t *testing.T) {
	sources := CaseChunkSources()
	for _, want := range []string{"salesforce.case", "zendesk.ticket", "zammad.ticket", "glpi.ticket"} {
		if !contains(sources, want) {
			t.Errorf("CaseChunkSources() = %v, missing %q", sources, want)
		}
	}
	// It must not sweep in documents or email — that would widen every case-scoped query to the whole corpus.
	for _, notWanted := range []string{"document", "document.figure", "outlook.email"} {
		if contains(sources, notWanted) {
			t.Errorf("CaseChunkSources() wrongly includes %q", notWanted)
		}
	}
	docs := DocumentChunkSources()
	if !contains(docs, "document") || !contains(docs, "document.figure") {
		t.Errorf("DocumentChunkSources() = %v, want both document labels", docs)
	}
	if contains(docs, "salesforce.case") {
		t.Error("DocumentChunkSources() must not include cases — cases do not own figures")
	}
}

// TestActivatable refuses a provider whose connector does not exist, AT THE MOMENT the operator asks.
func TestActivatable(t *testing.T) {
	for _, id := range []string{"salesforce", "document", "outlook"} {
		if err := Activatable(id); err != nil {
			t.Errorf("Activatable(%q) = %v, want nil", id, err)
		}
	}
	for _, id := range []string{"zendesk", "zammad", "glpi"} {
		err := Activatable(id)
		if !errors.Is(err, ErrNotImplemented) {
			t.Errorf("Activatable(%q) = %v, want ErrNotImplemented", id, err)
		}
		// The refusal must say what it would take, or the listing is just a greyed-out mystery.
		if !strings.Contains(err.Error(), "connector") {
			t.Errorf("Activatable(%q) = %q, want it to explain what is missing", id, err)
		}
	}
	for _, id := range []string{"jira", "", "  ", "SALESFORCE"} {
		if err := Activatable(id); !errors.Is(err, ErrUnknownProvider) {
			t.Errorf("Activatable(%q) = %v, want ErrUnknownProvider", id, err)
		}
	}
}

// TestRegistryIsSelfConsistent catches the mistakes that make a registry quietly wrong: a duplicate id, a
// duplicate source label claimed by two providers, an unimplemented provider with no explanation, or a case
// provider with no prefix (which would make IsCaseDocID silently miss it).
func TestRegistryIsSelfConsistent(t *testing.T) {
	seenID := map[string]bool{}
	seenSource := map[string]string{}
	caseProviders := 0
	for _, provider := range Registry() {
		if seenID[provider.ID] {
			t.Errorf("duplicate provider id %q", provider.ID)
		}
		seenID[provider.ID] = true

		if provider.Label == "" {
			t.Errorf("provider %q has no label", provider.ID)
		}
		switch provider.Kind {
		case KindDocument, KindCase, KindEmail:
		default:
			t.Errorf("provider %q has unknown kind %q", provider.ID, provider.Kind)
		}
		if len(provider.ChunkSources) == 0 {
			t.Errorf("provider %q writes no chunk source, so nothing it ingests could be classified", provider.ID)
		}
		for _, chunkSource := range provider.ChunkSources {
			if owner, taken := seenSource[chunkSource]; taken {
				t.Errorf("chunk source %q claimed by both %q and %q", chunkSource, owner, provider.ID)
			}
			seenSource[chunkSource] = provider.ID
		}
		if !provider.Implemented && strings.TrimSpace(provider.Note) == "" {
			t.Errorf("provider %q is unimplemented with no note saying what it needs", provider.ID)
		}
		if provider.Kind == KindCase {
			caseProviders++
			if provider.DocIDPrefix == "" {
				t.Errorf("case provider %q has no doc-id prefix, so IsCaseDocID can never recognise it", provider.ID)
			}
		}
	}
	if caseProviders < 4 {
		t.Errorf("want the four ticketing systems registered, got %d", caseProviders)
	}
	// Registry() must be ordered and must not expose the package's own slice for mutation.
	first := Registry()
	first[0].ID = "mutated"
	if Registry()[0].ID == "mutated" {
		t.Error("Registry() handed out the package's own backing array")
	}
}

func contains(haystack []string, needle string) bool {
	for _, value := range haystack {
		if value == needle {
			return true
		}
	}
	return false
}

// The source registry: where corpus content comes from, and what KIND of thing it is.
//
// BUSINESS PURPOSE: the gateway knows exactly one ticketing system, and it knows it as string literals
// scattered through retrieval — `source == "salesforce.case"` decides the case scope, and
// `strings.HasPrefix(docID, "sfcase:")` decides, in four places, whether a hit may donate figures. Adding
// Zendesk, Zammad or GLPI today means finding every one of those literals and hoping none was missed.
//
// THE KEY OBSERVATION, which is what makes this cheap: almost none of that code is about Salesforce. The
// `sfcase:` guards are asking "is this a CASE rather than a document that owns figures?", and the obs
// redaction is asking "does this id carry a customer identifier?". Those are questions about the KIND of
// source, not its vendor. So a Zendesk ticket and a Salesforce case are the same kind and share every
// retrieval rule; what differs is only how you fetch them.
//
// DELIBERATELY PURE — values, lookups and classification, no I/O and no HTTP. A provider's connector lives
// with the cleaner that implements it; this package is what the retrieval path asks questions of, and it
// must stay importable from anywhere without dragging a network client along.
//
// CRITICALITY: HIGH — these classifications decide retrieval scope and figure attribution.
// DEPENDENCIES: none of ours.
package source

import (
	"fmt"
	"sort"
	"strings"
)

// Kind is what a source HOLDS. Retrieval branches on this and nothing else: it is the closed vocabulary
// that the scope filter, the figure-donation guard and the provenance copy all key off.
type Kind string

const (
	// KindDocument is manuals, procedures and their figures — the only kind that OWNS figures.
	KindDocument Kind = "document"
	// KindCase is a support ticket thread from any ticketing system. Cases never donate figures (they
	// reference a document's figures without owning them) and their ids carry customer identifiers.
	KindCase Kind = "case"
	// KindEmail is correspondence, which carries its own provenance note in an answer.
	KindEmail Kind = "email"
)

// Provider is one place corpus content comes from.
type Provider struct {
	ID    string // stable slug, used in doc ids, settings and the event stream
	Label string
	Kind  Kind

	// ChunkSources are the values this provider writes to chunks.source. A slice because the document
	// provider legitimately writes two ("document" and "document.figure"), and the figure rows must
	// classify as documents rather than as an unknown source.
	ChunkSources []string

	// DocIDPrefix namespaces this provider's doc ids ("sfcase:"). NOT UNIQUE PER PROVIDER, and that is a
	// measured fact rather than an oversight: in the shipped corpora both the document provider and the
	// outlook provider use "doc:". So a prefix identifies a KIND only when no other kind shares it — which
	// is why IsCaseDocID is written against case prefixes specifically, and why KindOfSource, not the
	// prefix, is the reliable classifier. Empty means this provider does not namespace its ids.
	DocIDPrefix string

	// Implemented reports whether a connector actually exists. Declared-but-unimplemented providers are
	// listed on purpose — an operator should see what the system is designed to take — but activating one
	// is REFUSED here rather than failing later with a confusing error from a connector that is not there.
	Implemented bool

	// HostSuffixes seeds the outbound allowlist for this provider's API (see pkg/cleaner.HostPolicy).
	HostSuffixes []string

	// Note explains an unimplemented provider: what it would take, so the listing is informative instead
	// of merely greyed out.
	Note string
}

// registry is the full set. Order here is irrelevant — Registry() sorts.
//
// The three shipped providers describe the corpora that EXIST TODAY, verified against them: the primary
// corpus holds document/document.figure under "doc:" and salesforce.case under "sfcase:", and the email
// corpus holds outlook.email under "doc:". Getting these wrong would silently reclassify live chunks.
var registry = []Provider{
	{
		ID: "document", Label: "Documents and manuals", Kind: KindDocument,
		ChunkSources: []string{"document", "document.figure"}, DocIDPrefix: "doc:",
		Implemented: true,
	},
	{
		ID: "salesforce", Label: "Salesforce", Kind: KindCase,
		ChunkSources: []string{"salesforce.case"}, DocIDPrefix: "sfcase:",
		Implemented: true, HostSuffixes: []string{"salesforce.com", "force.com"},
	},
	{
		ID: "outlook", Label: "Outlook mail", Kind: KindEmail,
		ChunkSources: []string{"outlook.email"}, DocIDPrefix: "doc:",
		Implemented: true,
	},
	// Declared, not implemented. Each is the same KIND as a Salesforce case, so every retrieval rule
	// already covers them — only the fetch differs, which is the whole point of the kind/provider split.
	{
		ID: "zendesk", Label: "Zendesk", Kind: KindCase,
		ChunkSources: []string{"zendesk.ticket"}, DocIDPrefix: "zdticket:",
		HostSuffixes: []string{"zendesk.com"},
		Note:         "needs a connector: API-token auth, /api/v2/tickets plus comments, mapped to the case thread shape",
	},
	{
		ID: "zammad", Label: "Zammad", Kind: KindCase,
		ChunkSources: []string{"zammad.ticket"}, DocIDPrefix: "zmticket:",
		Note: "needs a connector: token auth, /api/v1/tickets plus articles, and a configured host (Zammad is usually self-hosted)",
	},
	{
		ID: "glpi", Label: "GLPI", Kind: KindCase,
		ChunkSources: []string{"glpi.ticket"}, DocIDPrefix: "glpiticket:",
		Note: "needs a connector: session-token auth against /apirest.php, tickets plus followups, and a configured host",
	},
}

// Registry returns every known provider, ordered by kind then id so a listing never churns.
func Registry() []Provider {
	out := append([]Provider(nil), registry...)
	rank := map[Kind]int{KindDocument: 0, KindCase: 1, KindEmail: 2}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Kind] != rank[out[j].Kind] {
			return rank[out[i].Kind] < rank[out[j].Kind]
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ByID returns one provider.
func ByID(id string) (Provider, bool) {
	for _, provider := range registry {
		if provider.ID == strings.TrimSpace(id) {
			return provider, true
		}
	}
	return Provider{}, false
}

// KindOfSource classifies a chunks.source value. THIS IS THE RELIABLE CLASSIFIER — a source label maps to
// exactly one provider, where a doc-id prefix may not.
//
// An unknown source reports false rather than guessing a kind. A corpus built elsewhere may carry labels
// this build has never heard of, and treating one as a document would let it donate figures it does not own.
func KindOfSource(chunkSource string) (Kind, bool) {
	chunkSource = strings.TrimSpace(chunkSource)
	for _, provider := range registry {
		for _, known := range provider.ChunkSources {
			if known == chunkSource {
				return provider.Kind, true
			}
		}
	}
	return "", false
}

// ProviderOfSource returns the provider that writes this chunks.source value.
func ProviderOfSource(chunkSource string) (Provider, bool) {
	chunkSource = strings.TrimSpace(chunkSource)
	for _, provider := range registry {
		for _, known := range provider.ChunkSources {
			if known == chunkSource {
				return provider, true
			}
		}
	}
	return Provider{}, false
}

// IsCaseDocID reports whether a doc id belongs to a case-kind provider.
//
// This is the generalisation of the four `strings.HasPrefix(docID, "sfcase:")` guards in retrieval. It is
// written against CASE prefixes specifically because those are the ones that are unambiguous: "doc:" is
// shared by the document and outlook providers, so a general prefix→kind lookup would be wrong, while every
// case provider has a prefix of its own.
func IsCaseDocID(docID string) bool {
	docID = strings.TrimSpace(docID)
	for _, provider := range registry {
		if provider.Kind != KindCase || provider.DocIDPrefix == "" {
			continue
		}
		if strings.HasPrefix(docID, provider.DocIDPrefix) {
			return true
		}
	}
	return false
}

// CaseChunkSources returns every source label that means "a case", for a retrieval scope filter. Sorted so
// a generated query is stable.
func CaseChunkSources() []string { return sourcesOfKind(KindCase) }

// DocumentChunkSources returns every source label that means "a document".
func DocumentChunkSources() []string { return sourcesOfKind(KindDocument) }

func sourcesOfKind(kind Kind) []string {
	out := []string{}
	for _, provider := range registry {
		if provider.Kind == kind {
			out = append(out, provider.ChunkSources...)
		}
	}
	sort.Strings(out)
	return out
}

// ErrUnknownProvider reports an id that is not registered.
var ErrUnknownProvider = fmt.Errorf("unknown source provider")

// ErrNotImplemented reports a provider that is declared but has no connector.
var ErrNotImplemented = fmt.Errorf("this source has no connector yet")

// Activatable returns nil only when a provider can actually be switched on. Refusing here, at the moment an
// operator asks, is the difference between "Zendesk is not built yet" and a connector-not-found error
// surfacing later from somewhere that cannot explain itself.
func Activatable(id string) error {
	provider, ok := ByID(id)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownProvider, id)
	}
	if !provider.Implemented {
		return fmt.Errorf("%w: %s — %s", ErrNotImplemented, provider.Label, provider.Note)
	}
	return nil
}

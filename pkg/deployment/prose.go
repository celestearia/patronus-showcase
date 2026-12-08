// Prose helpers: the few ways a prompt names the deployment, written once so every package says it the same.
//
// BUSINESS PURPOSE: the reflex ward, the clarify router, the jailbreak filter, the condense rewrite, the
// multi-path prompt and both vision prompts each named the organisation and its instruments as literals.
// They now ask here, so a deployment is a data change and the phrasing cannot drift between them.
//
// CRITICALITY: HIGH — these strings land inside security and grounding prompts, whose exact bytes are
// frozen per deployment (pkg/rag, pkg/reflex, pkg/retrieval, pkg/cleaner golden tests).
// DEPENDENCIES: Default (this package) and pkg/taxonomy for the instruments — never a second list.
package deployment

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"patronus/pkg/taxonomy"
)

// FlowInstruments is the instrument list a prompt names as the deployment's products — the taxonomy's
// shared-UI (flow-line) instruments in declared family order. Parsed once; a deployment that declares fewer
// than two panics at init, because the prompts name a FIRST one (the example manual) and a different LAST
// one (the follow-up example "and on a <last>?"), and a single instrument makes both the same.
var FlowInstruments = mustFlowInstruments(taxonomy.Default.FlowLineNames())

func mustFlowInstruments(names []string) []string {
	if len(names) < 2 {
		panic("deployment: the taxonomy declares fewer than two flow-line instruments; the prompts need two")
	}
	return names
}

// ExampleManualTitle is how a citation names a document in the prompts' examples: "the Arbor Aspen
// Operating Manual" — the product family plus the first flow-line instrument.
func ExampleManualTitle() string {
	return "the " + Default.ProductFamily.Name + " " + FlowInstruments[0] + " Operating Manual"
}

// TitleCase capitalises each word of a role ("field service engineer" -> "Field Service Engineer") for the
// prompts that address the reader as a title. Rune-safe: a role starting "é" upper-cases the rune, not a
// byte. Runs of whitespace collapse to one space, which an authored role never contains anyway.
func (r EngineerRole) TitleCase() string {
	words := strings.Fields(r.Long)
	for i, w := range words {
		first, size := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(first)) + w[size:]
	}
	return strings.Join(words, " ")
}

// The deployment's domain language: whose instruments these are, what they are called, and what the
// records are called.
//
// BUSINESS PURPOSE: one customer's domain was typed directly into the source — the organisation's name in
// six answer personas and the clarify router, the product family and instruments in a routing prompt, the
// consumable's precise term in a terminology rule, and the ticketing system in source ids. Serving a second
// organisation meant editing prompts by hand, which is the change most likely to silently alter what the
// assistant refuses to promise on a customer's behalf. It is now authored once, here, as JSON in the
// repository — the same decision, for the same reasons, as pkg/taxonomy.
//
// WHAT LIVES HERE AND WHAT DOES NOT: the WORDS a deployment needs. The instruments themselves stay in
// pkg/taxonomy (already authored, already keyed by id); this holds the product family NAME that groups
// them, never a second copy of the list. Duplicating it is the defect both packages exist to prevent.
//
// WHY A `possessive` FIELD rather than name + "'s": an organisation whose name ends in s takes a bare
// apostrophe, and a generated prompt is the wrong place to discover that. One field, authored, no rule.
//
// CRITICALITY: HIGH — it feeds the answer personas, which decide what the assistant will and will not
// commit to. DEPENDENCIES: none. Leaf package, like pkg/taxonomy, so pkg/rag may import it.
package deployment

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

// neutralVocabularyJSON is the TRACKED vocabulary: a placeholder deployment (Acme / Arbor) that names no
// real organisation. Which vocabulary a binary actually serves — this one, or a local overlay — is decided
// at BUILD time by the deployment_local tag (active_neutral.go / active_local.go), never at runtime.
//
//go:embed data/vocabulary.json
var neutralVocabularyJSON []byte

// Organisation is who the engineers work for. Possessive is authored, not derived (see the package note).
//
// ARTICLE IS AUTHORED TOO, for the same reason. The personas say "a <org> field service engineer"; built as
// "a " + Name it read "a Acme field service engineer" the first time a vowel-initial name went through the
// real code. Which article a name takes is a fact about how it is SAID ("an MRI", "a UV lamp"), so no
// spelling rule can derive it — the deployment declares it, and only "a" or "an" is accepted.
type Organisation struct {
	Name       string `json:"name"`
	Possessive string `json:"possessive"`
	Article    string `json:"article"`
}

// WithArticle renders the organisation as prose needs it before a noun: "an Acme", "a MaxGen".
func (o Organisation) WithArticle() string { return o.Article + " " + o.Name }

// EngineerRole is what the reader of an answer is called, in the four forms prose actually needs. A
// persona says "field service engineers" in one sentence and "FSE" in the next, and a deployment that
// calls them something else ("service technician") needs both.
type EngineerRole struct {
	Long        string `json:"long"`
	LongPlural  string `json:"long_plural"`
	Short       string `json:"short"`
	ShortPlural string `json:"short_plural"`
}

// ProductFamily names the line the instruments belong to. Descriptor is the phrase that says what they
// ARE, which a routing prompt needs in order to decide whether a question is instrument-specific.
type ProductFamily struct {
	Name       string `json:"name"`
	Descriptor string `json:"descriptor"`
}

// Consumable is the part an operator loads: what it is called, what else it is legitimately called, and
// what the model must NOT call it.
//
// ALSOCALLED AND WRONGTERMS ARE NOT THE SAME LIST, and conflating them was a real defect in the first
// draft of this file: "cuvette" was filed as a wrong term when the terminology rule has always listed it
// as an ACCEPTED name alongside "cassette". Telling the model never to say a word the corpus uses is how
// a grounded answer starts paraphrasing its source. The forbidden words are the GENERICS — "tube",
// "container" — which occur zero times in the corpus and which the model reaches for anyway.
//
// Qualifier is the adjective that says which kind of consumable ("electroporation"); a deployment in
// another domain has a different one, and the rule reads wrongly without it.
type Consumable struct {
	Qualifier  string   `json:"qualifier"`
	Name       string   `json:"name"`
	Short      string   `json:"short"`
	AlsoCalled []string `json:"also_called"`
	WrongTerms []string `json:"wrong_terms"`
	// PartCodeExamples are catalogue codes the terminology rule cites as examples of naming the consumable
	// by its part code. Optional: a deployment that declares none gets the rule without the example.
	PartCodeExamples []string `json:"part_code_examples"`
}

// TicketSystem is where cases come from. RecordNoun is what an answer should CALL one: retrieval already
// treats a case scope as "the ticketing systems, not Salesforce" (rag.sourceInScope), so prose should not
// be the one place that hard-codes the vendor.
type TicketSystem struct {
	Name             string `json:"name"`
	RecordNoun       string `json:"record_noun"`
	RecordNounPlural string `json:"record_noun_plural"`
}

// Vocabulary is the whole declared language of one deployment.
type Vocabulary struct {
	Organisation  Organisation  `json:"organisation"`
	EngineerRole  EngineerRole  `json:"engineer_role"`
	ProductFamily ProductFamily `json:"product_family"`
	Consumable    Consumable    `json:"consumable"`
	TicketSystem  TicketSystem  `json:"ticket_system"`
}

// Default is the embedded vocabulary, parsed and validated once at init.
//
// It PANICS on invalid data rather than degrading to a zero Vocabulary, because a zero one would not fail
// — it would build prompts with the organisation's name silently missing, and a persona that cannot name
// who it must not make promises for is worse than no gateway at all.
var Default = mustLoad()

func mustLoad() Vocabulary {
	v, err := New(activeVocabularyJSON)
	if err != nil {
		panic("deployment: embedded vocabulary is invalid: " + err.Error())
	}
	return v
}

// New parses and VALIDATES a vocabulary. Validation is not optional: every field below is interpolated
// into a prompt, and an empty one produces a grammatically broken instruction ("a  field service engineer
// may need to attend") or, worse, a rule with nothing to apply it to.
func New(data []byte) (Vocabulary, error) {
	var v Vocabulary
	if err := json.Unmarshal(data, &v); err != nil {
		return Vocabulary{}, fmt.Errorf("vocabulary: %w", err)
	}
	for _, f := range []struct{ name, value string }{
		{"organisation.name", v.Organisation.Name},
		{"organisation.possessive", v.Organisation.Possessive},
		{"organisation.article", v.Organisation.Article},
		{"engineer_role.long", v.EngineerRole.Long},
		{"engineer_role.long_plural", v.EngineerRole.LongPlural},
		{"engineer_role.short", v.EngineerRole.Short},
		{"engineer_role.short_plural", v.EngineerRole.ShortPlural},
		{"product_family.name", v.ProductFamily.Name},
		{"product_family.descriptor", v.ProductFamily.Descriptor},
		{"consumable.qualifier", v.Consumable.Qualifier},
		{"consumable.name", v.Consumable.Name},
		{"consumable.short", v.Consumable.Short},
		{"ticket_system.name", v.TicketSystem.Name},
		{"ticket_system.record_noun", v.TicketSystem.RecordNoun},
		{"ticket_system.record_noun_plural", v.TicketSystem.RecordNounPlural},
	} {
		if strings.TrimSpace(f.value) == "" {
			return Vocabulary{}, fmt.Errorf("vocabulary: %s is required", f.name)
		}
	}
	if v.Organisation.Article != "a" && v.Organisation.Article != "an" {
		return Vocabulary{}, fmt.Errorf("vocabulary: organisation.article must be \"a\" or \"an\", got %q",
			v.Organisation.Article)
	}
	for i, code := range v.Consumable.PartCodeExamples {
		if strings.TrimSpace(code) == "" {
			return Vocabulary{}, fmt.Errorf("vocabulary: consumable.part_code_examples[%d] is blank", i)
		}
	}
	// Neither list is required — a deployment may have no alias and no generic worth banning — but an
	// entry that is blank or duplicated IS a defect, because each becomes a word inside a prompt.
	accepted := map[string]bool{strings.ToLower(v.Consumable.Name): true}
	for i, alias := range v.Consumable.AlsoCalled {
		if strings.TrimSpace(alias) == "" {
			return Vocabulary{}, fmt.Errorf("vocabulary: consumable.also_called[%d] is blank", i)
		}
		if accepted[strings.ToLower(alias)] {
			return Vocabulary{}, fmt.Errorf("vocabulary: consumable.also_called repeats %q", alias)
		}
		accepted[strings.ToLower(alias)] = true
	}
	banned := map[string]bool{}
	for i, term := range v.Consumable.WrongTerms {
		if strings.TrimSpace(term) == "" {
			return Vocabulary{}, fmt.Errorf("vocabulary: consumable.wrong_terms[%d] is blank", i)
		}
		if banned[strings.ToLower(term)] {
			return Vocabulary{}, fmt.Errorf("vocabulary: consumable.wrong_terms has %q twice", term)
		}
		// THE CHECK THAT MATTERS. A word in both lists tells the model to use it and never to use it in
		// the same sentence; the first draft of this file did exactly that with "cuvette".
		if accepted[strings.ToLower(term)] {
			return Vocabulary{}, fmt.Errorf(
				"vocabulary: consumable %q is both an accepted name and a forbidden term", term)
		}
		banned[strings.ToLower(term)] = true
	}
	return v, nil
}

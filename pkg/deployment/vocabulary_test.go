package deployment

import (
	"reflect"
	"strings"
	"testing"

	"patronus/pkg/taxonomy"
)

// The shipped file must parse and validate — a malformed one panics at init, so this is the test that
// fails in CI instead of the gateway failing on a bench.
func TestTheShippedVocabularyIsValid(t *testing.T) {
	// The tracked placeholder must validate whichever vocabulary this binary serves, because it is what a
	// fresh clone and CI build.
	if _, err := New(neutralVocabularyJSON); err != nil {
		t.Fatalf("the tracked neutral vocabulary is invalid: %v", err)
	}
	v, err := New(activeVocabularyJSON)
	if err != nil {
		t.Fatalf("the active embedded vocabulary is invalid: %v", err)
	}
	// reflect.DeepEqual, not ==: Consumable holds a slice, so the struct is not comparable.
	if !reflect.DeepEqual(v, Default) {
		t.Errorf("Default does not match a fresh parse of the same bytes:\n got %+v\nwant %+v", Default, v)
	}
}

// Every field is interpolated into a prompt, so EVERY field must be refused when empty. A missing one
// does not fail loudly — it builds "a  field service engineer may need to attend", or a persona that
// cannot name the organisation it must not promise for.
func TestEveryRequiredFieldIsRefusedWhenMissing(t *testing.T) {
	// Each case blanks exactly one field in otherwise-valid JSON.
	for name, json := range map[string]string{
		"organisation.name":                `{"organisation":{"name":"","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"organisation.possessive":          `{"organisation":{"name":"X","possessive":"","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"engineer_role.short":              `{"organisation":{"name":"X","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"product_family.descriptor":        `{"organisation":{"name":"X","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":""},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"consumable.name":                  `{"organisation":{"name":"X","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"ticket_system.record_noun_plural": `{"organisation":{"name":"X","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":""}}`,
		"organisation.article":             `{"organisation":{"name":"X","possessive":"X's","article":""},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"whitespace is not a value":        `{"organisation":{"name":"   ","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`,
		"empty object":                     `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New([]byte(json)); err == nil {
				t.Errorf("a vocabulary missing %s was accepted", name)
			}
		})
	}
}

// Malformed input must be an error, never a zero Vocabulary that quietly builds nameless prompts.
func TestMalformedInputIsRefused(t *testing.T) {
	for name, data := range map[string]string{
		"not json":     `organisation: Acme`,
		"empty":        ``,
		"a json array": `[]`,
		"truncated":    `{"organisation":{"name":"Acme"`,
		"wrong types":  `{"organisation":{"name":42}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if v, err := New([]byte(data)); err == nil {
				t.Errorf("%s was accepted as %#v", name, v)
			}
		})
	}
}

// wrong_terms becomes a quoted list inside a prompt, so a blank or duplicated entry is a defect in the
// instruction itself — and the consumable's own name appearing there would tell the model never to use
// the word it is supposed to use.
func TestWrongTermsAreValidatedButOptional(t *testing.T) {
	base := func(terms string) string {
		return `{"organisation":{"name":"X","possessive":"X's","article":"a"},"engineer_role":{"long":"a","long_plural":"b",` +
			`"short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},` +
			`"consumable":{"qualifier":"electroporation","name":"Processing Assembly","short":"PA"` + terms + `},` +
			`"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`
	}
	if _, err := New([]byte(base(""))); err != nil {
		t.Errorf("a deployment that declares no wrong terms must be valid: %v", err)
	}
	if _, err := New([]byte(base(`,"wrong_terms":[]`))); err != nil {
		t.Errorf("an empty wrong-terms list must be valid: %v", err)
	}
	for name, terms := range map[string]string{
		"blank entry":             `,"wrong_terms":["tube",""]`,
		"duplicate":               `,"wrong_terms":["tube","Tube"]`,
		"the right name is wrong": `,"wrong_terms":["processing assembly"]`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New([]byte(base(terms))); err == nil {
				t.Errorf("%s was accepted", name)
			}
		})
	}
}

// NO SECOND COPY OF THE INSTRUMENTS. This package holds the family NAME; pkg/taxonomy holds the members.
// Duplicating the list is precisely the defect both packages exist to prevent, so the family declared here
// must be one the taxonomy actually knows — and the instruments must not appear in this file at all.
func TestTheProductFamilyIsOneTheTaxonomyKnows(t *testing.T) {
	var found bool
	var known []string
	for _, f := range taxonomy.Default.Families() {
		known = append(known, f.Name)
		if f.Name == Default.ProductFamily.Name {
			found = true
		}
	}
	if !found {
		t.Errorf("product_family.name = %q, which pkg/taxonomy does not know (it has %v)",
			Default.ProductFamily.Name, known)
	}
	for _, inst := range taxonomy.Default.Instruments() {
		if strings.Contains(string(activeVocabularyJSON), `"`+inst.Name+`"`) {
			t.Errorf("vocabulary.json names the instrument %q — instruments belong to pkg/taxonomy, "+
				"and a second copy is the drift this package exists to prevent", inst.Name)
		}
	}
}

// The neutral placeholder's values, pinned. They are interpolated into the personas, whose frozen golden is
// byte-exact — so a typo here would fail that test with a confusing diff about a persona. Pinning it at
// the source says plainly which words the tracked placeholder ships. Parsed from the TRACKED bytes, not
// Default, so it holds under -tags deployment_local too.
func TestTheNeutralPlaceholderValuesAreShipped(t *testing.T) {
	v, err := New(neutralVocabularyJSON)
	if err != nil {
		t.Fatal(err)
	}
	for field, got := range map[string]string{
		"organisation.name":       v.Organisation.Name,
		"organisation.possessive": v.Organisation.Possessive,
		"product_family.name":     v.ProductFamily.Name,
		"consumable.name":         v.Consumable.Name,
		"ticket_system.name":      v.TicketSystem.Name,
		"engineer_role.short":     v.EngineerRole.Short,
	} {
		if got == "" {
			t.Errorf("%s is empty", field)
		}
	}
	if v.Organisation.Name != "Acme" || v.Organisation.Possessive != "Acme's" {
		t.Errorf("organisation = %+v, want Acme / Acme's", v.Organisation)
	}
	if v.ProductFamily.Name != "Arbor" || v.Consumable.Name != "Processing Assembly" {
		t.Errorf("family/consumable = %q / %q, want Arbor / Processing Assembly",
			v.ProductFamily.Name, v.Consumable.Name)
	}
	if v.EngineerRole.Short != "FSE" || v.EngineerRole.Long != "field service engineer" {
		t.Errorf("engineer role = %+v, want FSE / field service engineer", v.EngineerRole)
	}
}

// The article is a closed set: it is spliced in front of the organisation's name in a persona, so anything
// but "a" or "an" is a broken sentence ("You are the Acme…", "You are An Acme…").
func TestTheArticleIsAOrAnAndNothingElse(t *testing.T) {
	doc := func(article string) string {
		return `{"organisation":{"name":"X","possessive":"X's","article":` + article + `},"engineer_role":` +
			`{"long":"a","long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F",` +
			`"descriptor":"d"},"consumable":{"qualifier":"q","name":"C","short":"S"},"ticket_system":` +
			`{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`
	}
	for _, ok := range []string{`"a"`, `"an"`} {
		if _, err := New([]byte(doc(ok))); err != nil {
			t.Errorf("article %s must be accepted: %v", ok, err)
		}
	}
	for _, bad := range []string{`"the"`, `"An"`, `" a"`, `"a "`, `"ann"`, `null`} {
		if _, err := New([]byte(doc(bad))); err == nil {
			t.Errorf("article %s was accepted", bad)
		}
	}
}

// Part-code examples are optional, but a blank one becomes "(e.g. , OC-100)" inside the terminology rule.
func TestABlankPartCodeExampleIsRefused(t *testing.T) {
	doc := `{"organisation":{"name":"X","possessive":"X's","article":"a"},"engineer_role":{"long":"a",` +
		`"long_plural":"b","short":"c","short_plural":"d"},"product_family":{"name":"F","descriptor":"d"},` +
		`"consumable":{"qualifier":"q","name":"C","short":"S","part_code_examples":["R-1"," "]},` +
		`"ticket_system":{"name":"T","record_noun":"case","record_noun_plural":"cases"}}`
	if _, err := New([]byte(doc)); err == nil {
		t.Error("a blank part_code_examples entry was accepted")
	}
}

func TestWithArticleAndTitleCase(t *testing.T) {
	if got := (Organisation{Name: "Acme", Article: "an"}).WithArticle(); got != "an Acme" {
		t.Errorf("WithArticle = %q", got)
	}
	for in, want := range map[string]string{
		"field service engineer": "Field Service Engineer",
		"élan  technician":       "Élan Technician",
		"x":                      "X",
		"":                       "",
	} {
		if got := (EngineerRole{Long: in}).TitleCase(); got != want {
			t.Errorf("TitleCase(%q) = %q, want %q", in, got, want)
		}
	}
}

// FlowInstruments feeds a FIRST and a different LAST example into the prompts; fewer than two must stop the
// gateway at init rather than build "the X Operating Manual … and on a X?".
func TestFewerThanTwoFlowInstrumentsPanics(t *testing.T) {
	for _, names := range [][]string{nil, {"Solo"}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%v flow instruments did not panic", names)
				}
			}()
			mustFlowInstruments(names)
		}()
	}
	if got := mustFlowInstruments([]string{"A", "B"}); len(got) != 2 {
		t.Errorf("two instruments must be accepted, got %v", got)
	}
}

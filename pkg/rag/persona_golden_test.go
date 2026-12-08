package rag

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"patronus/pkg/deployment"
)

// FROZEN GOLDEN — the exact prompt text each deployment sends, byte for byte.
//
// BUSINESS PURPOSE: the domain vocabulary (the organisation, its instruments, the consumable's name, the
// ticketing system) is declared data, not code, so Patronus can serve any organisation. That decoupling
// must be a PROVABLE NO-OP for the deployment already in service: the prompts decide whether an answer is
// grounded, who it is addressed to, and what it refuses to promise, and this project has twice shipped a
// prompt change whose unit test passed while the live answer was unchanged — or worse, changed. A
// substring assertion cannot see a reordered clause, a lost sentence, or a stray space; only the whole
// string can.
//
// TWO FREEZES, ONE TEST. testdata/persona_golden/ (tracked) freezes the neutral placeholder deployment
// that CI builds; testdata/persona_golden.local/ (git-ignored) freezes the real deployment's text, and is
// what this test reads under `-tags deployment_local` (deployment.Local). `make deployment-check` runs it.
//
// THESE FILES ARE A FIXTURE, NOT DATA. They are never regenerated and never "fixed" to match a change.
// There is deliberately NO update flag and no write path in this test: a golden you can refresh is a
// golden that gets absorbed instead of defended. If a diff appears here, either the change is wrong, or
// it is a deliberate change to what the assistant says — which is a decision to make out loud, with the
// new text reviewed and committed on purpose.
//
// CRITICALITY: HIGH (it guards the safety-critical answer path's instructions).
// DEPENDENCIES: BuildMessages + testdata/persona_golden{,.local}/*.txt + deployment.Local.
var goldenDir = goldenDirFor("testdata/persona_golden")

// goldenDirFor picks the tracked neutral freeze or, in a deployment_local build, the local one beside it.
func goldenDirFor(tracked string) string {
	if deployment.Local {
		return tracked + ".local"
	}
	return tracked
}

// goldenStyles is every PromptStyle the router can produce, plus "" and an unrecognised one — both of
// which must fall back to the procedural envelope. Enumerated rather than derived from a map, so that
// adding a style without freezing its prompt fails the set check below.
var goldenStyles = []string{
	"", "procedural", "document_qa", "case_query", "email_readout", "prose_generation", "email_draft",
	"unknown_style",
}

func goldenName(style string) string {
	if style == "" {
		return "_empty"
	}
	return style
}

// The clarify ROUTER prompt, frozen for the same reason and by the same rule. It is not a PromptStyle —
// it decides whether a question needs a specific instrument — but it names the organisation, the product
// family and every instrument, so it is the most vocabulary-dense prompt in the system and the next one
// the decoupling touches. Frozen BEFORE it is touched, which is the only moment a freeze is worth having.
const clarifyGolden = "_clarify_router"

func TestClarifyRouterPromptIsByteIdenticalToTheFrozenGolden(t *testing.T) {
	want, err := os.ReadFile(filepath.Join(goldenDir, clarifyGolden+".txt"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got := ClarifyClassifierSystemForGolden(); got != string(want) {
		t.Errorf("the clarify router prompt no longer matches the frozen text.\n%s",
			firstDifference(string(want), got))
	}
}

func TestPersonaPromptsAreByteIdenticalToTheFrozenGolden(t *testing.T) {
	for _, style := range goldenStyles {
		t.Run(goldenName(style), func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(goldenDir, goldenName(style)+".txt"))
			if err != nil {
				t.Fatalf("read golden: %v — every style must be frozen before the vocabulary refactor", err)
			}
			var got strings.Builder
			for _, m := range BuildMessages("QUESTION", "CONTEXT", style) {
				got.WriteString("=== role: " + m["role"] + " ===\n" + m["content"] + "\n")
			}
			if got.String() == string(want) {
				return
			}
			t.Errorf("the %s prompt no longer matches the frozen text.\n%s",
				goldenName(style), firstDifference(string(want), got.String()))
		})
	}
}

// firstDifference reports WHERE the two prompts diverge and shows a window around it. A full diff of a
// 7 KB prompt is unreadable in test output, and "strings differ" tells whoever broke it nothing about
// which rule they moved.
func firstDifference(want, got string) string {
	n := len(want)
	if len(got) < n {
		n = len(got)
	}
	at := n
	for i := 0; i < n; i++ {
		if want[i] != got[i] {
			at = i
			break
		}
	}
	window := func(s string) string {
		start := at - 60
		if start < 0 {
			start = 0
		}
		end := at + 90
		if end > len(s) {
			end = len(s)
		}
		return strings.ReplaceAll(s[start:end], "\n", "⏎")
	}
	if at == n && len(want) == len(got) {
		return "  (identical prefix and length — unreachable)"
	}
	return "  first difference at byte " + strconv.Itoa(at) +
		" (frozen " + strconv.Itoa(len(want)) + " bytes, built " + strconv.Itoa(len(got)) + ")\n" +
		"  frozen: …" + window(want) + "…\n" +
		"  built : …" + window(got) + "…"
}

// The set guard: a new PromptStyle that nobody froze would otherwise slip through the loop above, and
// the whole point of the freeze is that NO prompt changes unnoticed — including by addition.
func TestEveryFrozenPromptHasAStyleAndEveryStyleIsFrozen(t *testing.T) {
	entries, err := os.ReadDir(goldenDir)
	if err != nil {
		t.Fatalf("read golden dir: %v", err)
	}
	var onDisk []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".txt") {
			onDisk = append(onDisk, strings.TrimSuffix(e.Name(), ".txt"))
		}
	}
	expected := []string{clarifyGolden} // not a style; frozen alongside them
	for _, s := range goldenStyles {
		expected = append(expected, goldenName(s))
	}
	sort.Strings(onDisk)
	sort.Strings(expected)
	if strings.Join(onDisk, ",") != strings.Join(expected, ",") {
		t.Errorf("frozen prompts = %v, expected = %v — freeze the new prompt, or remove the stale file",
			onDisk, expected)
	}
}

// The ACTIVE vocabulary must be present in the prompts. This proves the deployment vocabulary is actually
// wired to the prompts rather than quietly defaulting to nothing: a prompt that lost the organisation's name
// entirely would still match no golden, but this says plainly which words a deployment depends on. Read
// from deployment.Default, so it holds for the neutral placeholder and for a local overlay alike.
func TestThePromptsCarryTheActiveDomainVocabulary(t *testing.T) {
	system, _ := systemForStyle("procedural")
	for _, word := range []string{deployment.Default.Organisation.Name, deployment.Default.Consumable.Name} {
		if !strings.Contains(system+personaProcedural, word) {
			t.Errorf("the procedural prompt no longer carries %q", word)
		}
	}
}

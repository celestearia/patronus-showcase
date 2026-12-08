// Brutal table over the registry's rules, written as "assume they are wrong".
//
// Every rule here decides which corpus answers a question or whether a user-visible provenance claim is
// true, so each case below is one an operator could actually produce by typing into the Admin surface —
// not a synthetic edge case. The path cases in particular are the ones a human gets wrong: a leading "..",
// an absolute path on another volume, a path that cleans back to the root itself.
package corpus

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// validRef is the baseline each case below breaks in exactly one way.
func validRef() Ref {
	return Ref{ID: "corpus-docs", Label: "Documents and cases", Path: "patronus_corpus.db",
		Role: RolePrimary, Kind: KindDocs}
}

func TestRefValidate_AcceptsTheShapesTheRegistryIsFor(t *testing.T) {
	for _, ref := range []Ref{
		validRef(),
		{ID: "corpus-email", Label: "Email", Path: "e.db", Role: RoleEscalation, Kind: KindEmail},
		{ID: "old_snapshot_2", Label: "Last month's export", Path: "sub/dir/old.db", Role: RoleInactive, Kind: KindDocs},
		{ID: "parked-email", Label: "Email, parked", Path: "e2.db", Role: RoleInactive, Kind: KindEmail},
		// A one-character id is legal: the shape is "starts alphanumeric", not "has a separator".
		{ID: "a", Label: "A", Path: "a.db", Role: RoleInactive, Kind: KindDocs},
	} {
		if err := ref.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", ref, err)
		}
	}
}

func TestRefValidate_RejectsEveryDegenerateField(t *testing.T) {
	long := strings.Repeat("a", 200)
	cases := []struct {
		name string
		mut  func(*Ref)
		want error
	}{
		{"empty id", func(r *Ref) { r.ID = "" }, ErrID},
		{"whitespace-only id", func(r *Ref) { r.ID = "   " }, ErrID},
		{"id with a space", func(r *Ref) { r.ID = "corpus docs" }, ErrID},
		{"uppercase id", func(r *Ref) { r.ID = "Corpus-Docs" }, ErrID},
		{"id starting with a separator", func(r *Ref) { r.ID = "-docs" }, ErrID},
		{"id with a slash", func(r *Ref) { r.ID = "corpus/docs" }, ErrID},
		{"id with a newline", func(r *Ref) { r.ID = "docs\nmore" }, ErrID},
		{"over-long id", func(r *Ref) { r.ID = long }, ErrID},
		// Unicode is not a slug. It would pass through storage and then be DROPPED by the obs allowlist at
		// emit time, which is a silent loss of the audit trail rather than a refusal someone can read.
		{"unicode id", func(r *Ref) { r.ID = "corpus-dökümente" }, ErrID},
		{"empty label", func(r *Ref) { r.Label = "" }, ErrLabel},
		{"whitespace-only label", func(r *Ref) { r.Label = " \t " }, ErrLabel},
		{"over-long label", func(r *Ref) { r.Label = strings.Repeat("x", maxLabelLen+1) }, ErrLabel},
		{"empty path", func(r *Ref) { r.Path = "" }, ErrPath},
		{"whitespace-only path", func(r *Ref) { r.Path = "  " }, ErrPath},
		{"over-long path", func(r *Ref) { r.Path = strings.Repeat("p", maxPathLen+1) }, ErrPath},
		{"unknown role", func(r *Ref) { r.Role = "secondary" }, ErrRole},
		{"empty role", func(r *Ref) { r.Role = "" }, ErrRole},
		{"role differing only in case", func(r *Ref) { r.Role = "Primary" }, ErrRole},
		{"unknown kind", func(r *Ref) { r.Kind = "pdf" }, ErrKind},
		{"empty kind", func(r *Ref) { r.Kind = "" }, ErrKind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := validRef()
			tc.mut(&ref)
			err := ref.Validate()
			if !errors.Is(err, tc.want) {
				t.Fatalf("Validate() = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestRefValidate_TheKindRulesGuardAUserVisibleClaim is the reason the kind column exists. escalateToEmail
// attaches "drawn from past email correspondence" to whatever holds the escalation slot, so a docs corpus
// there would make the gateway describe its own evidence incorrectly.
func TestRefValidate_TheKindRulesGuardAUserVisibleClaim(t *testing.T) {
	docsInEscalation := Ref{ID: "x", Label: "Docs", Path: "d.db", Role: RoleEscalation, Kind: KindDocs}
	if err := docsInEscalation.Validate(); !errors.Is(err, ErrEscalationKind) {
		t.Fatalf("a docs corpus in the escalation slot = %v, want ErrEscalationKind", err)
	}
	emailAsPrimary := Ref{ID: "x", Label: "Email", Path: "e.db", Role: RolePrimary, Kind: KindEmail}
	if err := emailAsPrimary.Validate(); !errors.Is(err, ErrPrimaryKind) {
		t.Fatalf("an email corpus as primary = %v, want ErrPrimaryKind", err)
	}
	// And the legal pairings must not be collateral damage of those two rules.
	for _, ok := range []Ref{
		{ID: "a", Label: "L", Path: "p.db", Role: RoleEscalation, Kind: KindEmail},
		{ID: "b", Label: "L", Path: "q.db", Role: RolePrimary, Kind: KindDocs},
		{ID: "c", Label: "L", Path: "r.db", Role: RoleInactive, Kind: KindEmail},
		{ID: "d", Label: "L", Path: "s.db", Role: RoleInactive, Kind: KindDocs},
	} {
		if err := ok.Validate(); err != nil {
			t.Errorf("Validate(%s/%s) = %v, want nil", ok.Role, ok.Kind, err)
		}
	}
}

func TestValidateSet_CardinalityAndCollisions(t *testing.T) {
	primary := Ref{ID: "p", Label: "P", Path: "p.db", Role: RolePrimary, Kind: KindDocs}
	email := Ref{ID: "e", Label: "E", Path: "e.db", Role: RoleEscalation, Kind: KindEmail}

	cases := []struct {
		name string
		refs []Ref
		want error
	}{
		{"primary alone is a complete registry", []Ref{primary}, nil},
		{"primary plus escalation", []Ref{primary, email}, nil},
		{"plus any number of inactive", []Ref{primary, email,
			{ID: "i1", Label: "I", Path: "i1.db", Role: RoleInactive, Kind: KindDocs},
			{ID: "i2", Label: "I", Path: "i2.db", Role: RoleInactive, Kind: KindEmail},
			{ID: "i3", Label: "I", Path: "i3.db", Role: RoleInactive, Kind: KindDocs},
		}, nil},
		{"no primary means nothing answers", []Ref{email}, ErrNoPrimary},
		{"an empty registry has no primary", []Ref{}, ErrNoPrimary},
		{"a registry of only inactive rows", []Ref{
			{ID: "i", Label: "I", Path: "i.db", Role: RoleInactive, Kind: KindDocs}}, ErrNoPrimary},
		{"two primaries", []Ref{primary,
			{ID: "p2", Label: "P2", Path: "p2.db", Role: RolePrimary, Kind: KindDocs}}, ErrManyPrimary},
		{"two escalations", []Ref{primary, email,
			{ID: "e2", Label: "E2", Path: "e2.db", Role: RoleEscalation, Kind: KindEmail}}, ErrManyEscalation},
		{"duplicate id", []Ref{primary,
			{ID: "p", Label: "Other", Path: "other.db", Role: RoleInactive, Kind: KindDocs}}, ErrDuplicateID},
		{"duplicate path", []Ref{primary,
			{ID: "p2", Label: "Other", Path: "p.db", Role: RoleInactive, Kind: KindDocs}}, ErrDuplicatePath},
		// filepath.Clean must be what compares paths, or "./p.db" and "p.db" register twice over one file.
		{"duplicate path spelled differently", []Ref{primary,
			{ID: "p2", Label: "Other", Path: "./sub/../p.db", Role: RoleInactive, Kind: KindDocs}}, ErrDuplicatePath},
		// A per-row rule must still fire from inside the set check, not be skipped by it.
		{"a per-row violation inside a set", []Ref{primary,
			{ID: "bad", Label: "B", Path: "b.db", Role: RoleEscalation, Kind: KindDocs}}, ErrEscalationKind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSet(tc.refs)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("ValidateSet = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("ValidateSet = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestResolvePath_ContainsEveryWayOut(t *testing.T) {
	root := t.TempDir() // an absolute, already-clean directory
	// The RESOLVED root: ResolvePath compares files rather than spellings, and on macOS t.TempDir() hands
	// back /var/... for a directory that is really /private/var/.... Building the expectation from the
	// unresolved spelling would test the old, wrong contract.
	absRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("accepts paths inside the root", func(t *testing.T) {
		for _, in := range []string{
			"corpus.db",
			"./corpus.db",
			"sub/corpus.db",
			"sub/../corpus.db",            // climbs, but lands back inside
			filepath.Join(root, "abs.db"), // an absolute path inside the root is fine
			"  corpus.db  ",               // surrounding whitespace is trimmed, not a refusal
		} {
			got, err := ResolvePath(root, in)
			if err != nil {
				t.Fatalf("ResolvePath(%q) = %v, want it accepted", in, err)
			}
			if !strings.HasPrefix(got, absRoot+string(filepath.Separator)) {
				t.Errorf("ResolvePath(%q) = %q, which is not inside %q", in, got, absRoot)
			}
			if got != filepath.Clean(got) {
				t.Errorf("ResolvePath(%q) = %q, which is not cleaned", in, got)
			}
		}
	})

	t.Run("refuses every escape", func(t *testing.T) {
		for _, in := range []string{
			"../outside.db",
			"../../../../etc/passwd",
			"sub/../../outside.db",
			"/etc/passwd",             // absolute, elsewhere
			"/",                       // the filesystem root
			filepath.Dir(absRoot),     // the root's own parent
			absRoot + "-sibling/x.db", // a PREFIX of the root is not inside it
		} {
			if got, err := ResolvePath(root, in); !errors.Is(err, ErrPathEscapesRoot) {
				t.Errorf("ResolvePath(%q) = (%q, %v), want ErrPathEscapesRoot", in, got, err)
			}
		}
	})

	t.Run("the root itself is not a corpus", func(t *testing.T) {
		for _, in := range []string{".", "./", root, "sub/.."} {
			if _, err := ResolvePath(root, in); !errors.Is(err, ErrPath) {
				t.Errorf("ResolvePath(%q) = %v, want ErrPath", in, err)
			}
		}
	})

	t.Run("degenerate inputs", func(t *testing.T) {
		if _, err := ResolvePath("", "corpus.db"); !errors.Is(err, ErrPathEscapesRoot) {
			t.Error("an empty root must be refused, not treated as the working directory")
		}
		if _, err := ResolvePath(root, ""); !errors.Is(err, ErrPath) {
			t.Error("an empty path must be refused")
		}
		if _, err := ResolvePath(root, "   "); !errors.Is(err, ErrPath) {
			t.Error("a whitespace-only path must be refused")
		}
	})

	// Regression: a-corpus-not-yet-exported-under-a-symlinked-root. EvalSymlinks fails on a path that does
	// not exist, so resolving only whole existing paths compared a lexical candidate against a resolved root
	// and refused a corpus that was inside it. Registering a corpus BEFORE exporting it is the normal flow,
	// which is what made this a real bug rather than a curiosity.
	t.Run("a path that does not exist yet still resolves inside a symlinked root", func(t *testing.T) {
		real := t.TempDir()
		link := filepath.Join(t.TempDir(), "link-to-root")
		if err := os.Symlink(real, link); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
		// Through the symlink, naming a file that has not been exported yet — relative and absolute.
		for _, in := range []string{"not-exported-yet.db", filepath.Join(link, "not-exported-yet.db")} {
			got, err := ResolvePath(link, in)
			if err != nil {
				t.Fatalf("ResolvePath(%q, %q) = %v, want it accepted", link, in, err)
			}
			if want := filepath.Join(mustEval(t, real), "not-exported-yet.db"); got != want {
				t.Errorf("ResolvePath(%q, %q) = %q, want %q", link, in, got, want)
			}
		}
		// An escape through the symlink must still be refused — the fallback must not become a bypass.
		if _, err := ResolvePath(link, "../outside.db"); !errors.Is(err, ErrPathEscapesRoot) {
			t.Error("the not-yet-exported fallback let a traversal through a symlinked root escape")
		}
	})

	t.Run("a relative root resolves against the working directory, not silently differently", func(t *testing.T) {
		got, err := ResolvePath("data", "corpus.db")
		if err != nil {
			t.Fatalf("a relative root must work — it is the shipped default: %v", err)
		}
		wantRoot, err := filepath.Abs("data")
		if err != nil {
			t.Fatal(err)
		}
		if got != filepath.Join(wantRoot, "corpus.db") {
			t.Errorf("ResolvePath(\"data\", \"corpus.db\") = %q, want %q", got, filepath.Join(wantRoot, "corpus.db"))
		}
	})
}

func TestRoleResolution(t *testing.T) {
	primary := Ref{ID: "p", Label: "P", Path: "p.db", Role: RolePrimary, Kind: KindDocs}
	email := Ref{ID: "e", Label: "E", Path: "e.db", Role: RoleEscalation, Kind: KindEmail}
	inactive := Ref{ID: "i", Label: "I", Path: "i.db", Role: RoleInactive, Kind: KindDocs}

	if got, ok := Primary([]Ref{inactive, email, primary}); !ok || got.ID != "p" {
		t.Errorf("Primary = (%+v, %v), want p", got, ok)
	}
	if got, ok := Escalation([]Ref{inactive, primary, email}); !ok || got.ID != "e" {
		t.Errorf("Escalation = (%+v, %v), want e", got, ok)
	}
	// Absence reports false rather than a zero Ref that would be indistinguishable from a corpus with an
	// empty path — which would resolve to the corpus root and be probed.
	if got, ok := Primary([]Ref{inactive}); ok {
		t.Errorf("Primary over no primary = (%+v, true), want false", got)
	}
	if _, ok := Escalation([]Ref{primary}); ok {
		t.Error("Escalation over no escalation must report false")
	}
	if _, ok := Primary(nil); ok {
		t.Error("Primary(nil) must report false")
	}
}

func mustEval(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// TestSorted_IsStableAndPutsTheServingCorporaFirst pins the order the Admin corpora panel renders, which is
// the order an operator reasons in: what answers, then what it escalates to, then what is parked.
func TestSorted_IsStableAndPutsTheServingCorporaFirst(t *testing.T) {
	refs := []Ref{
		{ID: "z-inactive", Role: RoleInactive},
		{ID: "email", Role: RoleEscalation},
		{ID: "a-inactive", Role: RoleInactive},
		{ID: "docs", Role: RolePrimary},
	}
	got := Sorted(refs)
	want := []string{"docs", "email", "a-inactive", "z-inactive"}
	for i, id := range want {
		if got[i].ID != id {
			ids := make([]string, 0, len(got))
			for _, ref := range got {
				ids = append(ids, ref.ID)
			}
			t.Fatalf("Sorted order = %v, want %v", ids, want)
		}
	}
	// Sorting must not mutate the caller's slice: the handler builds refs once and the boot path probes the
	// same slice it then resolves from.
	if refs[0].ID != "z-inactive" {
		t.Error("Sorted mutated its input")
	}
	// An unknown role must not be dropped or panic — a row written by a newer version sorts last, visibly.
	withUnknown := Sorted([]Ref{{ID: "mystery", Role: "future"}, {ID: "docs", Role: RolePrimary}})
	if len(withUnknown) != 2 || withUnknown[0].ID != "docs" {
		t.Errorf("an unknown role must sort last and still be listed, got %v", withUnknown)
	}
}

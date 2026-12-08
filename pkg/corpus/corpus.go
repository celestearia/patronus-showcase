// The corpus registry's value type: what a corpus IS, independent of where it is stored or how it is read.
//
// BUSINESS PURPOSE: the gateway held exactly two corpora, fixed at boot by two environment path strings
// with a hardcoded precedence. Nothing named them, nothing listed them, and nothing could be changed
// without editing the environment and restarting by hand. This package is the vocabulary that turns those
// two strings into administered data: an identified corpus with a label, a role it fills, and a kind that
// says what it actually holds.
//
// DELIBERATELY PURE. No database, no filesystem, no snapshot reading — just values, validation and role
// resolution, so the rules can be tested without a corpus on disk and so pkg/storage can stay the dumb
// key/value layer it already is (see pkg/storage/instance_settings.go for the same split). Probing a real
// snapshot lives next door in probe.go, which is the only file here that reaches the disk.
//
// CRITICALITY: HIGH — the role rules decide which corpus answers, and the kind rule is what stops the
// email escalation tier from describing a corpus that is not email.
// DEPENDENCIES: none of ours. probe.go adds pkg/rag for the shared snapshot verifier.
package corpus

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Role is the slot a corpus fills in the answer path. A closed vocabulary: the retrieval code branches on
// exactly these, so a new role is a code change, never a database value someone types.
type Role string

const (
	// RolePrimary is the corpus every question is asked of first. Exactly one, always.
	RolePrimary Role = "primary"
	// RoleEscalation is reached ONLY when the primary refuses — today the email tier (pkg/gorag/runtime.go
	// escalateToEmail). Zero or one: a second escalation tier would change answer semantics, so the
	// registry refuses one rather than quietly reordering them.
	RoleEscalation Role = "escalation"
	// RoleInactive is registered, validated, not consulted. This is how a corpus is kept without serving.
	RoleInactive Role = "inactive"
)

// Kind is what a corpus HOLDS. It exists to prevent one specific overclaim: escalateToEmail attaches the
// provenance note "drawn from past email correspondence" and email-typed citations to whatever occupies
// the escalation slot. If an arbitrary corpus could sit there, that sentence would be a lie about the
// evidence. So the kind is declared, and the role rules below enforce the pairing.
type Kind string

const (
	// KindDocs is manuals, procedures and cases — the corpus the primary answer path is written for.
	KindDocs Kind = "docs"
	// KindEmail is correspondence, whose provenance note and citation shape differ.
	KindEmail Kind = "email"
)

// Bounds and shapes. The id is the stable handle an operator and the event stream both use, so it is held
// to a slug alphabet: it appears in log attributes, and a value with whitespace or punctuation in it would
// be refused by the obs allowlist at emit time rather than here, where the reason can be explained.
const (
	maxIDLen    = 64
	maxLabelLen = 120
	maxPathLen  = 1024
)

var idShape = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Validation failures are sentinels, not strings: the Admin API turns each into a distinct, named reason,
// and the tests assert the specific rule that fired rather than matching prose.
var (
	ErrID              = errors.New("a corpus id must be a lowercase slug within the length limit")
	ErrLabel           = errors.New("a corpus needs a non-empty label within the length limit")
	ErrPath            = errors.New("a corpus needs a non-empty path within the length limit")
	ErrRole            = errors.New("unknown corpus role")
	ErrKind            = errors.New("unknown corpus kind")
	ErrEscalationKind  = errors.New("the escalation slot holds an email corpus: its provenance note says so")
	ErrPrimaryKind     = errors.New("the primary corpus is the documents corpus the answer path is written for")
	ErrDuplicateID     = errors.New("two corpora share an id")
	ErrDuplicatePath   = errors.New("two corpora point at the same file")
	ErrNoPrimary       = errors.New("no corpus holds the primary role, so nothing would answer")
	ErrManyPrimary     = errors.New("more than one corpus holds the primary role")
	ErrManyEscalation  = errors.New("more than one corpus holds the escalation role")
	ErrPathEscapesRoot = errors.New("a corpus path must resolve inside the corpus root")
)

// Ref is one registered corpus.
//
// NOTE what is deliberately ABSENT: an expected embedding model. A snapshot already records the model it
// was built with in its own meta table, and the gateway already refuses a snapshot whose model is not the
// one it queries with. A column holding a SECOND opinion about the embedder is a second place for it to
// drift — the exact failure (one latent space searched with another's query vectors, silently) that the
// embed-model guard was built to close. The snapshot states the model; the gateway states the expectation;
// Probe compares them. Three values would be two too many.
type Ref struct {
	ID    string
	Label string
	Path  string // as REGISTERED — relative to the corpus root, or absolute inside it; resolve with ResolvePath
	Role  Role
	Kind  Kind
}

// Validate checks everything about one corpus that does not need the disk or its neighbours.
func (ref Ref) Validate() error {
	id := strings.TrimSpace(ref.ID)
	if id == "" || len(id) > maxIDLen || !idShape.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrID, ref.ID)
	}
	if label := strings.TrimSpace(ref.Label); label == "" || len(label) > maxLabelLen {
		return fmt.Errorf("%w: %d bytes", ErrLabel, len(strings.TrimSpace(ref.Label)))
	}
	if path := strings.TrimSpace(ref.Path); path == "" || len(path) > maxPathLen {
		return fmt.Errorf("%w: %d bytes", ErrPath, len(strings.TrimSpace(ref.Path)))
	}
	switch ref.Role {
	case RolePrimary, RoleEscalation, RoleInactive:
	default:
		return fmt.Errorf("%w: %q", ErrRole, ref.Role)
	}
	switch ref.Kind {
	case KindDocs, KindEmail:
	default:
		return fmt.Errorf("%w: %q", ErrKind, ref.Kind)
	}
	// The two pairings that carry user-visible claims. Stated as rules here so there is one place to read
	// them, and so a generalisation later has to come with the copy change it implies.
	if ref.Role == RoleEscalation && ref.Kind != KindEmail {
		return fmt.Errorf("%w: %q is %s", ErrEscalationKind, id, ref.Kind)
	}
	if ref.Role == RolePrimary && ref.Kind != KindDocs {
		return fmt.Errorf("%w: %q is %s", ErrPrimaryKind, id, ref.Kind)
	}
	return nil
}

// ValidateSet checks the invariants that only exist ACROSS rows. Storage enforces the two cardinality
// rules again with partial unique indexes; this is the layer that can say why.
func ValidateSet(refs []Ref) error {
	seenID := map[string]bool{}
	seenPath := map[string]bool{}
	primaries, escalations := 0, 0
	for _, ref := range refs {
		if err := ref.Validate(); err != nil {
			return err
		}
		id := strings.TrimSpace(ref.ID)
		if seenID[id] {
			return fmt.Errorf("%w: %q", ErrDuplicateID, id)
		}
		seenID[id] = true
		// Two rows over one file is not a cardinality error but it is never intended: it lets the same
		// corpus be both served and "kept", and makes a role change ambiguous to an operator reading the list.
		path := filepath.Clean(strings.TrimSpace(ref.Path))
		if seenPath[path] {
			return fmt.Errorf("%w: %q", ErrDuplicatePath, path)
		}
		seenPath[path] = true
		switch ref.Role {
		case RolePrimary:
			primaries++
		case RoleEscalation:
			escalations++
		}
	}
	if primaries == 0 {
		return ErrNoPrimary
	}
	if primaries > 1 {
		return fmt.Errorf("%w: %d", ErrManyPrimary, primaries)
	}
	if escalations > 1 {
		return fmt.Errorf("%w: %d", ErrManyEscalation, escalations)
	}
	return nil
}

// ResolvePath turns a registered path into an absolute one, refusing anything that lands outside root.
//
// WHAT THIS IS AND IS NOT: it is accident-proofing and backup locality — corpora belong where the backup
// and the .gitignore already expect them, and a mistyped "../../etc/passwd" should be a named refusal
// rather than a confusing SQLite error. It is NOT a privilege boundary: the only caller able to register a
// corpus is an elevated admin, and that same admin has a real PTY shell on the same surface. Claiming this
// contains a hostile operator would be an overclaim, so it does not.
//
// Symlinks inside the root are deliberately followed: a corpus large enough to live on another volume is a
// legitimate deployment, and refusing it would be hostile for no gain given the above.
func ResolvePath(root, path string) (string, error) {
	root = strings.TrimSpace(root)
	path = strings.TrimSpace(path)
	if root == "" {
		return "", fmt.Errorf("%w: no corpus root configured", ErrPathEscapesRoot)
	}
	if path == "" {
		return "", fmt.Errorf("%w: empty", ErrPath)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: resolving root %q: %v", ErrPathEscapesRoot, root, err)
	}
	// Compare the FILES, not two spellings of them. A root reached through a symlink (/data ->
	// /Volumes/big/data, or macOS's /var -> /private/var) and a corpus path spelled the other way are the
	// same place, and refusing that pair would be a false containment failure for a legitimate deployment.
	// EvalSymlinks needs the path to exist, so each side falls back to its lexical form when it does not —
	// a corpus about to be exported has no file yet, and must still be registrable.
	absRoot = evalSymlinks(absRoot)
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absRoot, candidate)
	}
	candidate = evalSymlinks(filepath.Clean(candidate))
	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil {
		return "", fmt.Errorf("%w: %q is not relatable to %q", ErrPathEscapesRoot, path, root)
	}
	// ".." alone, or any leading "../", means the cleaned path climbed out. An absolute path on another
	// volume produces a rel that starts with "..", so this one check covers both shapes.
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q resolves outside %q", ErrPathEscapesRoot, path, absRoot)
	}
	if rel == "." {
		return "", fmt.Errorf("%w: %q is the corpus root itself, not a corpus", ErrPath, path)
	}
	return candidate, nil
}

// Sorted returns the refs in the order the answer path consults them — the primary first, then the tier it
// escalates to, then everything parked, each group by id so a listing never churns between reads. The Admin
// corpora panel renders rows in the order it receives them, and that order is the one an operator reasons in.
func Sorted(refs []Ref) []Ref {
	order := map[Role]int{RolePrimary: 0, RoleEscalation: 1, RoleInactive: 2}
	out := append([]Ref(nil), refs...)
	sort.SliceStable(out, func(i, j int) bool {
		if order[out[i].Role] != order[out[j].Role] {
			return order[out[i].Role] < order[out[j].Role]
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Primary returns the corpus that answers. Reports false rather than an error so a caller mid-degradation
// (an empty or unreadable registry) has one shape to handle.
func Primary(refs []Ref) (Ref, bool) { return withRole(refs, RolePrimary) }

// Escalation returns the corpus reached only on a primary refusal, if one is registered.
func Escalation(refs []Ref) (Ref, bool) { return withRole(refs, RoleEscalation) }

func withRole(refs []Ref, role Role) (Ref, bool) {
	for _, ref := range refs {
		if ref.Role == role {
			return ref, true
		}
	}
	return Ref{}, false
}

// evalSymlinks resolves a path through any symlinks. When the path itself does not exist it resolves the
// longest prefix that DOES and re-attaches the rest lexically.
//
// That fallback is the whole point, not a nicety: a corpus is routinely registered before it is exported,
// so the common case is a filename that is not on disk yet. Resolving only whole existing paths would
// compare a lexical candidate against a symlink-resolved root and refuse a perfectly good corpus for being
// "outside" the root it is inside — found exactly that way, by an absolute path under a symlinked root.
func evalSymlinks(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	// Dir() is idempotent at the filesystem root and at ".", which is what bounds this recursion.
	if parent == path {
		return path
	}
	return filepath.Join(evalSymlinks(parent), filepath.Base(path))
}

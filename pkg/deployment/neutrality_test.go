package deployment

import (
	"bytes"
	"hash/fnv"
	"os"
	"os/exec"
	"strings"
	"testing"
	"unicode"
)

// VENDOR-NEUTRALITY GUARD. Patronus names no real organisation or product in its tracked tree: the
// deployment's words are declared data, the tracked data is a fictional placeholder, and a real deployment
// lives in git-ignored *.local.* files (Docs/plans/design/deployment-vocabulary-decoupling.md §8). This test
// fails CI the moment a name the repository was cleaned of comes back — a pasted prompt, a fixture copied
// from a real corpus, a screenshot caption, a local overlay committed by mistake.
//
// THE NAMES ARE NOT WRITTEN HERE. A denylist that spelled them out would itself be the reference it exists to
// forbid, so it holds FNV-64a hashes and the scan hashes what it reads. That hides nothing from anyone who
// guesses the names; it only keeps them out of the tree.
//
// Two rules, matching the clean-up's scope:
//   - the ORGANISATION is refused everywhere, case-insensitively and inside longer tokens ("checkX", "X_GT");
//   - its PRODUCT names are refused outside the historical records (Docs/spikes, Docs/evidence, Docs/archive),
//     which keep product names with only the organisation redacted — case-sensitively as whole tokens, also
//     split at camelCase seams ("hwQRz").
//     Case-sensitive because the same letters in other casings are ordinary English or PC jargon.
//
// CRITICALITY: MED. DEPENDENCIES: git (to list the tree; the test skips if it is unavailable).

// organisationHashes are hashes of forbidden organisation names, lowercased, keyed by length.
var organisationHashes = map[int][]uint64{
	7: {0xf9c8b17077784b82},
}

// productHashes are hashes of forbidden product tokens, exact case.
var productHashes = map[uint64]bool{
	0xfa51c719a090fb70: true, 0x980aad19fa69ac6e: true, 0xeab1811998320aaa: true, 0x7c093c19e9fa11c5: true,
	0xe00356199192f547: true, 0x973a4339b7b3b58b: true, 0xc7bcaf9eac1aa591: true, 0xbd55e108938f5913: true,
}

func fnv64(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// containsForbiddenOrganisation slides a window of each forbidden length over every lowercased token.
func containsForbiddenOrganisation(text string) bool {
	for _, token := range strings.FieldsFunc(strings.ToLower(text), notAlnum) {
		for n, hashes := range organisationHashes {
			for i := 0; i+n <= len(token); i++ {
				h := fnv64(token[i : i+n])
				for _, want := range hashes {
					if h == want {
						return true
					}
				}
			}
		}
	}
	return false
}

// forbiddenProductToken returns the first forbidden product token, or "".
func forbiddenProductToken(text string) string {
	for _, token := range strings.FieldsFunc(text, notAlnum) {
		for _, part := range append(camelParts(token), token) {
			if productHashes[fnv64(part)] {
				return part
			}
		}
	}
	return ""
}

func notAlnum(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }

// camelParts splits "hwQRzFoo" at each lower->Upper seam: ["hw", "QRz", "Foo"].
func camelParts(token string) []string {
	var parts []string
	start := 0
	runes := []rune(token)
	for i := 1; i < len(runes); i++ {
		if unicode.IsLower(runes[i-1]) && unicode.IsUpper(runes[i]) {
			parts = append(parts, string(runes[start:i]))
			start = i
		}
	}
	return append(parts, string(runes[start:]))
}

func TestTheTreeNamesNoRealVendor(t *testing.T) {
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	dir := strings.TrimSpace(string(root))
	// Tracked files plus new ones not yet ignored — a file you are about to `git add` is checked too.
	out, err := exec.Command("git", "-C", dir, "ls-files", "-co", "--exclude-standard").Output()
	if err != nil {
		t.Skipf("git ls-files: %v", err)
	}
	scanned := 0
	for _, path := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if path == "" {
			continue
		}
		inRecords := strings.HasPrefix(path, "Docs/spikes/") || strings.HasPrefix(path, "Docs/evidence/") ||
			strings.HasPrefix(path, "Docs/archive/")
		if containsForbiddenOrganisation(path) {
			t.Errorf("%s: the PATH names a real organisation", path)
		}
		if !inRecords {
			if tok := forbiddenProductToken(path); tok != "" {
				t.Errorf("%s: the PATH names a real product", path)
			}
		}
		data, err := os.ReadFile(dir + "/" + path)
		if err != nil || bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 {
			continue // deleted in the working tree, or binary
		}
		scanned++
		for n, line := range strings.Split(string(data), "\n") {
			if containsForbiddenOrganisation(line) {
				t.Errorf("%s:%d names a real organisation — use the deployment vocabulary, or keep it in a "+
					"git-ignored *.local.* file", path, n+1)
			}
			if !inRecords && forbiddenProductToken(line) != "" {
				t.Errorf("%s:%d names a real product — use the taxonomy, or keep it in a git-ignored "+
					"*.local.* file", path, n+1)
			}
		}
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d text files — the guard is not actually looking at the tree", scanned)
	}
}

// The detectors themselves, proven on synthetic names hashed at test time — so this test never spells a
// forbidden name either, yet shows the window, the case rules and the camelCase split all work.
func TestNeutralityDetectorsCatchWhatTheyClaim(t *testing.T) {
	savedOrg, savedProd := organisationHashes, productHashes
	t.Cleanup(func() { organisationHashes, productHashes = savedOrg, savedProd })
	organisationHashes = map[int][]uint64{6: {fnv64("zorbix")}}
	productHashes = map[uint64]bool{fnv64("QRz"): true}

	for _, hit := range []string{"Zorbix", "ZORBIX field service", "checkZorbix()", "MAN_1_Zorbix_GT", "x@zorbix.com"} {
		if !containsForbiddenOrganisation(hit) {
			t.Errorf("organisation not caught in %q", hit)
		}
	}
	if containsForbiddenOrganisation("zorbi x") {
		t.Error("a split name must not match")
	}
	for _, hit := range []string{"the QRz manual", "hwQRz", "QRz/ABx", "QRz_2nd_Gen"} {
		if forbiddenProductToken(hit) == "" {
			t.Errorf("product not caught in %q", hit)
		}
	}
	for _, miss := range []string{"QRZ power supply", "qrz", "QRzz", "aQRZ"} {
		if tok := forbiddenProductToken(miss); tok != "" {
			t.Errorf("%q matched %q — product tokens are exact-case whole tokens", miss, tok)
		}
	}
}

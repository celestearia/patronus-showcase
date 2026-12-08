// The instance-settings catalog: what an operator may change, and — more importantly — what they may not.
//
// CRITICALITY LEVEL: CRITICAL - the locked-floor test is what proves a row in the database cannot turn
// off a deployment's own protections.
package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestApplyInstanceSettings_AppliesAWritableKey(t *testing.T) {
	cfg := Config{HierTextK: 0}
	resolved, outcomes := ApplyInstanceSettings(cfg, map[string]string{SettingHierTextK: "6"})
	if resolved.HierTextK != 6 {
		t.Errorf("HierTextK = %d, want 6", resolved.HierTextK)
	}
	if len(outcomes) != 1 || !outcomes[0].Applied {
		t.Fatalf("want one applied outcome, got %+v", outcomes)
	}
}

// TestApplyInstanceSettings_IgnoresLockedFloors is the security test. A stored row for a key that is not
// in the writable catalog must not take effect — that is what stops an Admin surface (which hosts a real
// PTY) from being able to switch off contact-PII scrubbing, widen the network guard, or silence the audit
// sink. It must also be REPORTED, because a silently dropped row is one a UI will happily misreport.
func TestApplyInstanceSettings_IgnoresLockedFloors(t *testing.T) {
	cfg := Config{Audience: "external", AdminPasscode: "", NetworkZone: "strict", BindAddress: "127.0.0.1:8000",
		CorpusRoot: "data", GoRAGSnapshot: "data/patronus_corpus.db", EmailsSnapshot: "data/patronus_emails_qwen.db"}
	locked := map[string]string{
		"Audience":                   "internal",
		"audience":                   "internal",
		"PATRONUS_AUDIENCE":          "internal",
		"AdminPasscode":              "hunter2",
		"NetworkZone":                "trusted",
		"BindAddress":                "0.0.0.0:8000",
		"AdminTrustedCIDRs":          "0.0.0.0/0",
		"ObsSocket":                  "off",
		"obs.file":                   "/dev/null",
		"retrieval.hier_text_k.evil": "99",
		// The corpus containment root. It is only containment if it cannot be edited through the surface it
		// contains, so a stored row for it must be inert like the rest.
		"CorpusRoot":           "/",
		"corpus_root":          "/",
		"PATRONUS_CORPUS_ROOT": "/",
		// The corpus paths are the registry's business, never a settings row: a row here would be a second,
		// undiscoverable way to change which corpus answers.
		"GoRAGSnapshot":  "/tmp/other.db",
		"EmailsSnapshot": "/tmp/other-emails.db",
	}
	resolved, outcomes := ApplyInstanceSettings(cfg, locked)

	if !reflect.DeepEqual(resolved, cfg) {
		t.Errorf("a locked key changed the config: %+v became %+v", cfg, resolved)
	}
	if len(outcomes) != len(locked) {
		t.Fatalf("every stored row must produce an outcome; got %d for %d rows", len(outcomes), len(locked))
	}
	for _, outcome := range outcomes {
		if outcome.Applied {
			t.Errorf("locked key %q was APPLIED — the admin surface could change a deployment floor", outcome.Key)
		}
		if !strings.Contains(outcome.Detail, "not operator-writable") {
			t.Errorf("key %q should be reported as not writable, got %q", outcome.Key, outcome.Detail)
		}
	}
}

// TestApplyInstanceSettings_BoundsBothSides walks the threshold rather than one happy value, and asserts
// a rejected value leaves the previous one in place — never clamped into range, because a silently
// clamped setting is one the UI will report incorrectly.
func TestApplyInstanceSettings_BoundsBothSides(t *testing.T) {
	cases := []struct {
		raw     string
		want    int
		applied bool
	}{
		{raw: "0", want: 0, applied: true},   // 0 is meaningful: "use the retrieval default"
		{raw: "1", want: 1, applied: true},   // lower edge
		{raw: "32", want: 32, applied: true}, // upper edge
		{raw: "33", want: 5, applied: false}, // just over
		{raw: "-1", want: 5, applied: false}, // just under
		{raw: "", want: 5, applied: false},
		{raw: "   ", want: 5, applied: false},
		{raw: "six", want: 5, applied: false},
		{raw: "6.5", want: 5, applied: false},
		{raw: "0x10", want: 5, applied: false},
		{raw: "99999999999999999999", want: 5, applied: false},
		{raw: " 7 ", want: 7, applied: true}, // surrounding space is tolerated, the value is not mangled
	}
	for _, c := range cases {
		t.Run("value "+c.raw, func(t *testing.T) {
			cfg := Config{HierTextK: 5} // a distinctive prior value, so a rejection is visible
			resolved, outcomes := ApplyInstanceSettings(cfg, map[string]string{SettingHierTextK: c.raw})
			if resolved.HierTextK != c.want {
				t.Errorf("HierTextK = %d, want %d", resolved.HierTextK, c.want)
			}
			if len(outcomes) != 1 {
				t.Fatalf("want one outcome, got %+v", outcomes)
			}
			if outcomes[0].Applied != c.applied {
				t.Errorf("Applied = %v, want %v (detail: %s)", outcomes[0].Applied, c.applied, outcomes[0].Detail)
			}
			if !c.applied && !strings.Contains(outcomes[0].Detail, "rejected") {
				t.Errorf("a refusal must say so; got %q", outcomes[0].Detail)
			}
		})
	}
}

// TestApplyInstanceSettings_ReportsShadowingOfAnExportedEnvVar covers the footgun this precedence creates:
// an operator exports PATRONUS_HIER_TEXT_K, nothing changes, and nothing explains why.
func TestApplyInstanceSettings_ReportsShadowingOfAnExportedEnvVar(t *testing.T) {
	t.Setenv("PATRONUS_HIER_TEXT_K", "4")
	_, outcomes := ApplyInstanceSettings(Config{HierTextK: 4}, map[string]string{SettingHierTextK: "9"})
	if len(outcomes) != 1 || !outcomes[0].Applied {
		t.Fatalf("want one applied outcome, got %+v", outcomes)
	}
	if !strings.Contains(outcomes[0].Detail, "SHADOWING PATRONUS_HIER_TEXT_K") {
		t.Errorf("an applied value overriding an exported env var must say so; got %q", outcomes[0].Detail)
	}
}

func TestApplyInstanceSettings_EmptyStoreChangesNothing(t *testing.T) {
	cfg := Config{HierTextK: 5, Audience: "external"}
	resolved, outcomes := ApplyInstanceSettings(cfg, map[string]string{})
	if !reflect.DeepEqual(resolved, cfg) || len(outcomes) != 0 {
		t.Errorf("an empty store must be a no-op; got %+v / %+v", resolved, outcomes)
	}
	resolved, outcomes = ApplyInstanceSettings(cfg, nil)
	if !reflect.DeepEqual(resolved, cfg) || len(outcomes) != 0 {
		t.Errorf("a nil store must be a no-op; got %+v / %+v", resolved, outcomes)
	}
}

// TestWritableSettingKeys_AreStableAndSelfConsistent keeps the catalog and its accessors from drifting:
// the API and UI render from these, and a key that lists as writable but is not (or vice versa) misreports
// what the operator is allowed to do.
func TestWritableSettingKeys_AreStableAndSelfConsistent(t *testing.T) {
	keys := WritableSettingKeys()
	if len(keys) == 0 {
		t.Fatal("the writable catalog is empty, so every test above is vacuous")
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1] >= keys[i] {
			t.Errorf("WritableSettingKeys must be sorted; %q precedes %q", keys[i-1], keys[i])
		}
	}
	for _, key := range keys {
		if !IsWritableSetting(key) {
			t.Errorf("%q is listed as writable but IsWritableSetting says otherwise", key)
		}
		if _, ok := DescribeWritableSetting(key); !ok {
			t.Errorf("%q has no description, so a UI cannot explain it", key)
		}
	}
	for _, locked := range []string{"Audience", "AdminPasscode", "NetworkZone", "", "   "} {
		if IsWritableSetting(locked) {
			t.Errorf("%q must NOT be operator-writable", locked)
		}
	}
}

// CRITICALITY LEVEL: HIGH - this is the contract the Admin surface's locked-floor list is built on.
//
// The Admin surface groups the locked floors BY REASON and prints the reason once per group, then prints
// each row's Note. That only reads as structure while Reason is drawn from the small closed set of
// categories: one row carrying a bespoke sentence in Reason becomes its own group of one, and the list is
// back to a wall of fourteen near-identical paragraphs — which is exactly the state this split fixed.
func TestLockedSettings_ReasonIsACategoryAndNoteCarriesWhatVaries(t *testing.T) {
	categories := map[string]bool{LockSecurityFloor: true, LockBootTime: true}
	locked := LockedSettings(Default())
	if len(locked) == 0 {
		t.Fatal("no locked settings — the surface would claim nothing is locked")
	}
	seen := map[string]bool{}
	notes := map[string]string{}
	for _, row := range locked {
		if !categories[row.Reason] {
			t.Errorf("%s: Reason must be one of the shared categories, not a row-specific sentence; got %q",
				row.Key, row.Reason)
		}
		if row.Note == row.Reason {
			t.Errorf("%s: Note repeats the category verbatim, so the row adds nothing", row.Key)
		}
		if strings.Contains(row.Note, LockSecurityFloor) || strings.Contains(row.Note, LockBootTime) {
			t.Errorf("%s: Note embeds the category, which the surface already prints once: %q", row.Key, row.Note)
		}
		if seen[row.Key] {
			t.Errorf("%s: duplicate key — the surface renders rows keyed by it", row.Key)
		}
		seen[row.Key] = true
		if row.Note != "" {
			if other, dup := notes[row.Note]; dup {
				t.Errorf("%s and %s share the Note %q — one of them is not explaining itself", other, row.Key, row.Note)
			}
			notes[row.Note] = row.Key
		}
	}
	// Both categories must actually be in use. A list that collapsed to one category would render as a
	// single group, and the grouping would be decoration rather than information.
	used := map[string]bool{}
	for _, row := range locked {
		used[row.Reason] = true
	}
	for category := range categories {
		if !used[category] {
			t.Errorf("category %q is declared but unused — either a row belongs in it or it should be deleted", category)
		}
	}
}

// The four facts the Security-posture card on the same page already states must not ALSO be listed as locked
// rows: the card now names their env var, so a second copy is the duplication the operator reported. This
// test pins the join so a new posture row cannot silently re-create it. The keys here are mirrored by
// POSTURE_OWNED_FLOORS in apps/web/src/AdminSurface.tsx.
func TestLockedSettings_CoversEveryFloorThePostureCardCites(t *testing.T) {
	postureOwned := []string{"network_zone", "bind_address", "admin_trusted_cidrs", "audience"}
	have := map[string]bool{}
	for _, row := range LockedSettings(Default()) {
		have[row.Key] = true
	}
	for _, key := range postureOwned {
		if !have[key] {
			t.Errorf("the posture card cites %q and names its env var from this list, but no locked row "+
				"supplies it — the card would print an env var this package no longer declares", key)
		}
	}
}

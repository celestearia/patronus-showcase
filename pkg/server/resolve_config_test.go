// The config resolver: persisted settings meeting env-resolved config at the composition point.
//
// BUSINESS PURPOSE: this is the join that makes a setting real. These tests go through the ACTUAL storage
// layer rather than a map, because the thing worth proving is not that ApplyInstanceSettings works (that is
// unit-tested in pkg/config) but that a row an operator wrote reaches the running config — and that a row
// naming a deployment floor does NOT, however it got into the table.
// CRITICALITY LEVEL: CRITICAL - the locked-floor case is the Admin surface's blast radius.
package server

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"patronus/pkg/api"
	"patronus/pkg/config"
	"patronus/pkg/storage"

	_ "modernc.org/sqlite"
)

func storeWithSettings(t *testing.T, settings map[string]string) (*storage.SQLiteChatSessionStore, config.Config) {
	t.Helper()
	cfg := testConfig(t)
	store := openStore(cfg)
	if store == nil {
		t.Fatal("the test store failed to open")
	}
	t.Cleanup(func() { _ = store.Close() })
	for key, value := range settings {
		if err := store.SetInstanceSetting(context.Background(), key, value); err != nil {
			t.Fatalf("seed %q: %v", key, err)
		}
	}
	return store, cfg
}

func TestResolveConfig_AppliesAStoredSetting(t *testing.T) {
	store, cfg := storeWithSettings(t, map[string]string{config.SettingHierTextK: "6"})
	cfg.HierTextK = 0

	resolved := resolveConfig(cfg, store)
	if resolved.HierTextK != 6 {
		t.Errorf("HierTextK = %d, want 6 — a saved setting did not reach the running config", resolved.HierTextK)
	}
}

// TestResolveConfig_ALockedFloorInTheDatabaseIsIgnored is the security test, run end to end: the storage
// layer is a dumb key/value store by design and will happily hold a row named "Audience", so the refusal
// has to come from the catalog. Audience gates contact-PII redaction; if a database row could flip it, the
// Admin surface — which hosts a real PTY — would be able to turn off the deployment's own scrubbing.
func TestResolveConfig_ALockedFloorInTheDatabaseIsIgnored(t *testing.T) {
	events, logs := captureBoth(t)
	store, cfg := storeWithSettings(t, map[string]string{
		"Audience":          "internal",
		"AdminPasscode":     "hunter2",
		"AdminTrustedCIDRs": "0.0.0.0/0",
		"NetworkZone":       "trusted",
	})
	cfg.Audience = "external"
	cfg.AdminPasscode = ""
	cfg.NetworkZone = "strict"

	resolved := resolveConfig(cfg, store)
	if resolved.Audience != "external" {
		t.Errorf("Audience became %q — a database row changed a deployment floor", resolved.Audience)
	}
	if resolved.AdminPasscode != "" || resolved.NetworkZone != "strict" {
		t.Errorf("a locked floor changed: passcode=%q zone=%q", resolved.AdminPasscode, resolved.NetworkZone)
	}
	if len(resolved.AdminTrustedCIDRs) != 0 {
		t.Errorf("the admin network guard was widened from the database: %v", resolved.AdminTrustedCIDRs)
	}
	// Ignored must not mean invisible: a silent skip is how an Admin UI ends up showing a value that is
	// not in force.
	emitted := events.String()
	if !strings.Contains(emitted, "settings.ignored") || !strings.Contains(emitted, "reason=not_writable") {
		t.Errorf("each refused row should be announced with its reason; got:\n%s", emitted)
	}
	if !strings.Contains(logs.String(), "not operator-writable") {
		t.Errorf("the operator log should explain the refusal; got:\n%s", logs.String())
	}
}

func TestResolveConfig_AnInvalidValueLeavesTheEnvValueInPlace(t *testing.T) {
	events, _ := captureBoth(t)
	store, cfg := storeWithSettings(t, map[string]string{config.SettingHierTextK: "999"})
	cfg.HierTextK = 5 // as if PATRONUS_HIER_TEXT_K=5 had been exported

	resolved := resolveConfig(cfg, store)
	if resolved.HierTextK != 5 {
		t.Errorf("HierTextK = %d, want the env value 5 kept — a rejected value must not clamp or zero it",
			resolved.HierTextK)
	}
	if !strings.Contains(events.String(), "reason=invalid_value") {
		t.Errorf("a rejected value should say why; got:\n%s", events.String())
	}
}

// TestResolveConfig_NilStoreFallsBackSilently pairs with the degraded-store alarm: openStore has already
// raised it, so resolving must not raise a second one, and must not refuse to run.
func TestResolveConfig_NilStoreFallsBackSilently(t *testing.T) {
	events, _ := captureBoth(t)
	cfg := testConfig(t)
	cfg.HierTextK = 7

	resolved := resolveConfig(cfg, nil)
	if resolved.HierTextK != 7 {
		t.Errorf("HierTextK = %d, want 7 — a missing store must fall back to env/defaults", resolved.HierTextK)
	}
	if strings.Contains(events.String(), "settings.") {
		t.Errorf("a nil store should emit no settings events (openStore already alarmed); got:\n%s",
			events.String())
	}
}

// TestResolveConfig_AnUnreadableTableAlarmsAndFallsBack covers the store that opened but cannot answer —
// a downgrade that dropped the table, or corruption. The gateway must still boot.
func TestResolveConfig_AnUnreadableTableAlarmsAndFallsBack(t *testing.T) {
	events, _ := captureBoth(t)
	store, cfg := storeWithSettings(t, map[string]string{config.SettingHierTextK: "6"})
	cfg.HierTextK = 3
	// Remove the table out from under the resolver, on a SEPARATE connection — faithful to the real
	// failure (a downgrade or corruption that leaves the file readable but the table gone), and it keeps
	// pkg/storage free of an exported method that exists only for a test.
	side, err := sql.Open("sqlite", cfg.SQLitePath)
	if err != nil {
		t.Fatal(err)
	}
	defer side.Close()
	if _, err := side.ExecContext(context.Background(), `DROP TABLE instance_settings`); err != nil {
		t.Fatalf("drop table: %v", err)
	}

	resolved := resolveConfig(cfg, store)
	if resolved.HierTextK != 3 {
		t.Errorf("HierTextK = %d, want the env value 3 kept", resolved.HierTextK)
	}
	emitted := events.String()
	if !strings.Contains(emitted, "component=instance_settings") || !strings.Contains(emitted, "state=unavailable") {
		t.Errorf("an unreadable settings table must raise a subsystem alarm; got:\n%s", emitted)
	}
}

// TestResolveConfig_AppliedSettingsAreAnnounced keeps the applied path observable too: an operator asking
// "is my saved value in effect" should be able to answer it from the stream.
func TestResolveConfig_AppliedSettingsAreAnnounced(t *testing.T) {
	events, _ := captureBoth(t)
	store, cfg := storeWithSettings(t, map[string]string{config.SettingHierTextK: "6"})

	resolveConfig(cfg, store)
	emitted := events.String()
	for _, want := range []string{"settings.applied", "setting=retrieval.hier_text_k", "reason=applied"} {
		if !strings.Contains(emitted, want) {
			t.Errorf("the applied setting should be announced with %q; got:\n%s", want, emitted)
		}
	}
}

// TestComposition_ResolvesStoredSettings proves the resolver is WIRED, not merely correct. Every bug
// found in this programme so far has been of exactly this shape — a function that works, reached by
// nothing (an unreachable migration call, a migration chained behind an early return). Asserting
// resolveConfig in isolation would not have caught any of them.
func TestComposition_ResolvesStoredSettings(t *testing.T) {
	cfg := testConfig(t)
	seed := openStore(cfg)
	if seed == nil {
		t.Fatal("the test store failed to open")
	}
	if err := seed.SetInstanceSetting(context.Background(), config.SettingHierTextK, "6"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	events, _ := captureBoth(t)
	// Build the handler the way production does. The event is the observable: it can only be emitted from
	// inside the composition path.
	_ = NewWithRuntime(cfg, api.UnavailableChatRuntime{})

	emitted := events.String()
	if !strings.Contains(emitted, "settings.applied") || !strings.Contains(emitted, "setting=retrieval.hier_text_k") {
		t.Errorf("composing the handler did not resolve stored settings — resolveConfig is not wired in; got:\n%s",
			emitted)
	}
}

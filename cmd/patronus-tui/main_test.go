// Tests for the TUI command's own glue.
//
// The key decoder moved to pkg/tui when the shell pane needed one stdin reader serving both modes; its
// tests moved with it (pkg/tui/keys_test.go), including the split-sequence cases the shell depends on.
// What is only testable here is what the command itself owns.
package main

import (
	"testing"
)

func TestColourHonoursNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, level := range []string{"ERROR", "WARN", "INFO", ""} {
		if got := colour(level); got != "" {
			t.Errorf("colour(%q) = %q with NO_COLOR set, want no escape codes", level, got)
		}
	}
	t.Setenv("NO_COLOR", "")
	if colour("ERROR") == "" {
		t.Error("colour is disabled even without NO_COLOR")
	}
	// An unknown level must not colour: an unrecognised event should look plain, not alarming.
	if colour("CHATTY") != "" {
		t.Error("an unknown level was coloured")
	}
}

func TestEnvOr(t *testing.T) {
	t.Setenv("PATRONUS_TUI_PROBE", "  from-env  ")
	if got := envOr("PATRONUS_TUI_PROBE", "fallback"); got != "from-env" {
		t.Errorf("envOr = %q, want the trimmed env value", got)
	}
	t.Setenv("PATRONUS_TUI_PROBE", "   ")
	if got := envOr("PATRONUS_TUI_PROBE", "fallback"); got != "fallback" {
		t.Errorf("envOr = %q; a whitespace-only value must fall back, not configure an empty address", got)
	}
	if got := envOr("PATRONUS_TUI_ABSENT", "fallback"); got != "fallback" {
		t.Errorf("envOr = %q, want the fallback", got)
	}
}

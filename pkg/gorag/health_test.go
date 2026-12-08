// Health reporting, and specifically whether the console can be TRUSTED about warding.
//
// BUSINESS PURPOSE: Health() had no tests, which is how a component named "injection_ward" came to report
// `disabled` on a deployment that was fully warded — the reflex's nociception pass does the screening, and
// `injection_ward` named only the opt-in classifier that the reflex superseded. An operator reading the
// console saw "the ward is off" and was wrong. These pin the vocabulary and the derived verdict.
// CRITICALITY LEVEL: HIGH - an observability surface that misreports security posture is worse than none.
package gorag

import (
	"context"
	"strings"
	"testing"

	"patronus/pkg/reflex"
)

func subsystemByName(t *testing.T, subsystems []Subsystem, name string) Subsystem {
	t.Helper()
	for _, s := range subsystems {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no subsystem named %q in %+v", name, subsystems)
	return Subsystem{}
}

// TestHealth_ThreatScreenReportsTheEffectiveMechanism is the regression for the misleading console line:
// whichever subsystem provides the screen, threat_screen must say it is active.
func TestHealth_ThreatScreenReportsTheEffectiveMechanism(t *testing.T) {
	noopClassifier := func(context.Context, string) (bool, bool) { return false, false }

	cases := []struct {
		name       string
		runtime    *Runtime
		wantStatus string
		wantDetail string
	}{
		{
			name:       "the reflex screens, so the deployment IS warded",
			runtime:    &Runtime{reflex: &reflex.Client{}},
			wantStatus: statusActive,
			wantDetail: "reflex",
		},
		{
			name:       "the opt-in classifier screens when the reflex is off",
			runtime:    &Runtime{jailbreak: noopClassifier},
			wantStatus: statusActive,
			wantDetail: "classifier",
		},
		{
			name:       "both wired is still active, not double-counted",
			runtime:    &Runtime{reflex: &reflex.Client{}, jailbreak: noopClassifier},
			wantStatus: statusActive,
			wantDetail: "reflex",
		},
		{
			// The state nothing surfaced before: reachable purely by configuration
			// (PATRONUS_REFLEX_MODEL=off with no PATRONUS_JAILBREAK_MODEL), and previously
			// indistinguishable from a screened deployment.
			name:       "NEITHER is wired, which is the alarming case",
			runtime:    &Runtime{},
			wantStatus: statusUnavailable,
			wantDetail: "NO pre-generation screen",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			screen := subsystemByName(t, c.runtime.Health(), "threat_screen")
			if screen.Status != c.wantStatus {
				t.Errorf("threat_screen status = %q, want %q", screen.Status, c.wantStatus)
			}
			if !strings.Contains(screen.Detail, c.wantDetail) {
				t.Errorf("threat_screen detail = %q, want it to mention %q", screen.Detail, c.wantDetail)
			}
		})
	}
}

// TestHealth_TheClassifierIsNamedForWhatItIs pins the rename. "injection_ward" claimed to be THE ward;
// it is one optional implementation of it, and the name is the most prominent thing the console shows.
func TestHealth_TheClassifierIsNamedForWhatItIs(t *testing.T) {
	subsystems := (&Runtime{}).Health()
	for _, s := range subsystems {
		if s.Name == "injection_ward" {
			t.Error("the component is named \"injection_ward\", which reads as THE ward being off when the " +
				"reflex may well be screening; it is the opt-in classifier and should say so")
		}
	}
	classifier := subsystemByName(t, subsystems, "jailbreak_classifier")
	if classifier.Status != statusDisabled {
		t.Errorf("with no jailbreak model the classifier is %q, want %q", classifier.Status, statusDisabled)
	}
	if !strings.Contains(classifier.Detail, "PATRONUS_JAILBREAK_MODEL") {
		t.Errorf("the detail should name the env var that enables it; got %q", classifier.Detail)
	}
}

// TestHealth_ANilRuntimeDoesNotPanic covers the degraded boot: when the Go RAG runtime is absent the
// gateway serves from the Python worker, and the console still asks for health.
func TestHealth_ANilRuntimeDoesNotPanic(t *testing.T) {
	var runtime *Runtime
	subsystems := runtime.Health()
	if len(subsystems) != 1 || subsystems[0].Status != statusUnavailable {
		t.Errorf("a nil runtime should report one unavailable subsystem; got %+v", subsystems)
	}
}

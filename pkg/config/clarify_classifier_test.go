package config

import (
	"os"
	"testing"
)

// The clarify general-vs-specific router is ON. It shipped off after spike_22's A/B came back
// byte-identical, but that A/B did not cover TECHNIQUE questions: a general question about protocol
// technique was answered with "which instrument — Aspen, Spruce, Ginkgo, Vine?" plus a hardware-fault checklist,
// because applicationScienceRe blocks the shared-platform suppression for any protocol content.
//
// This fails loudly if someone empties it, rather than silently restoring that behaviour.
func TestTheClarifyClassifierIsOnByDefault(t *testing.T) {
	_ = os.Unsetenv("PATRONUS_CLASSIFIER_MODEL")
	got := Default().ClassifierModel
	if got == "" {
		t.Fatal("ClassifierModel is empty: a general technique question will be answered with " +
			"\"which instrument?\" and a hardware-fault checklist. See the field comment.")
	}
	// The reflex already keeps this model resident, which is why enabling the router costs no footprint.
	if got != Default().ReflexModel {
		t.Errorf("ClassifierModel %q is not the reflex's model %q — that makes a second model resident "+
			"for one short call per would-clarify question", got, Default().ReflexModel)
	}
}

// Still overridable, including back to off.
func TestTheClarifyClassifierCanBeOverridden(t *testing.T) {
	t.Setenv("PATRONUS_CLASSIFIER_MODEL", "qwen2.5:3b")
	if got := Default().ClassifierModel; got != "qwen2.5:3b" {
		t.Errorf("override ignored: got %q", got)
	}
	t.Setenv("PATRONUS_CLASSIFIER_MODEL", "")
	if got := Default().ClassifierModel; got != "ministral-3:3b" {
		t.Errorf("an empty env var should leave the default in place, got %q", got)
	}
}

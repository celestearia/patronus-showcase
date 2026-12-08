package config

import (
	"testing"
	"time"
)

func TestDefaultUsesStrictLocalDefaults(t *testing.T) {
	cfg := Default()

	if cfg.BindAddress != "127.0.0.1:8000" {
		t.Fatalf("bind address = %q, want loopback default", cfg.BindAddress)
	}
	if cfg.NetworkZone != "strict" {
		t.Fatalf("network zone = %q, want strict default", cfg.NetworkZone)
	}
	if cfg.WorkerAuthToken != "" {
		t.Fatalf("worker auth token = %q, want empty (no auth) default", cfg.WorkerAuthToken)
	}
}

func TestDefaultAppliesEnvironmentOverrides(t *testing.T) {
	t.Setenv("PATRONUS_BIND_ADDRESS", "0.0.0.0:9000")
	t.Setenv("PATRONUS_WORKER_ENDPOINT", "http://127.0.0.1:7000")
	t.Setenv("PATRONUS_WORKER_AUTH_TOKEN", "shared-secret")
	t.Setenv("PATRONUS_NETWORK_ZONE", "trusted")

	cfg := Default()

	if cfg.BindAddress != "0.0.0.0:9000" {
		t.Fatalf("bind address override = %q", cfg.BindAddress)
	}
	if cfg.WorkerEndpoint != "http://127.0.0.1:7000" {
		t.Fatalf("worker endpoint override = %q", cfg.WorkerEndpoint)
	}
	if cfg.WorkerAuthToken != "shared-secret" {
		t.Fatalf("worker auth token override = %q", cfg.WorkerAuthToken)
	}
	if cfg.NetworkZone != "trusted" {
		t.Fatalf("network zone override = %q", cfg.NetworkZone)
	}
}

func TestStringFromEnvFallsBackWhenUnset(t *testing.T) {
	t.Setenv("PATRONUS_TEST_ABSENT", "")
	if got := stringFromEnv("PATRONUS_TEST_ABSENT", "fallback"); got != "fallback" {
		t.Fatalf("empty env should fall back, got %q", got)
	}
}

// spike_29: the reflex pulse is 1170–1225ms warm, so a 1200ms timeout clipped it and dropped deictic rewrites
// ("what caused it?") to a fallback that can't resolve case numbers. The default must give headroom.
func TestDefaultReflexTimeoutHasHeadroom(t *testing.T) {
	if got := Default().ReflexTimeout; got < 1500*time.Millisecond {
		t.Errorf("ReflexTimeout default too tight for the warm pulse (~1.2s): got %v, want >= 1500ms", got)
	}
}

// AllowContactPII is true ONLY for "internal" (case-insensitive, trimmed); every other value — including the
// unset default — is external and scrubs, so a misconfigured deploy fails closed.
func TestAllowContactPII(t *testing.T) {
	cases := []struct {
		audience string
		want     bool
	}{
		{"internal", true}, {"INTERNAL", true}, {" internal ", true},
		{"external", false}, {"", false}, {"customer", false}, {"public", false}, {"intern", false},
	}
	for _, c := range cases {
		if got := (Config{Audience: c.audience}).AllowContactPII(); got != c.want {
			t.Errorf("Audience=%q: AllowContactPII()=%v, want %v", c.audience, got, c.want)
		}
	}
}

// The unset default must fail closed (external/scrubbed); an explicit PATRONUS_AUDIENCE=internal opts in.
func TestAudienceDefaultFailsClosedEnvOptsIn(t *testing.T) {
	t.Setenv("PATRONUS_AUDIENCE", "")
	if Default().AllowContactPII() {
		t.Error("default audience must fail closed (external)")
	}
	t.Setenv("PATRONUS_AUDIENCE", "internal")
	if !Default().AllowContactPII() {
		t.Error("PATRONUS_AUDIENCE=internal must allow contact PII")
	}
}

package config_test

import (
	"testing"

	"patronus/pkg/config"
)

// REGRESSION: three cmd/ tools each carried a private `envOr` and the copies DRIFTED — cmd/rag and
// cmd/ingest compared the raw value against "" (so a whitespace-only env var produced an empty
// endpoint), while cmd/upsert_doc trimmed first (so the same input fell back to the default). One
// helper now, and this pins the whitespace behaviour that separated them.
func TestStringFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name, set, want string
		unset           bool
	}{
		{name: "unset falls back", unset: true, want: "default"},
		{name: "empty falls back", set: "", want: "default"},
		{name: "whitespace only falls back", set: "   ", want: "default"},
		{name: "tab and newline fall back", set: "\t\n ", want: "default"},
		{name: "a real value wins", set: "http://host:1", want: "http://host:1"},
		{name: "surrounding whitespace is trimmed", set: "  http://host:1  ", want: "http://host:1"},
		{name: "interior whitespace is preserved", set: "two words", want: "two words"},
		{name: "a value that is literally 'default'", set: "default", want: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = "PATRONUS_TEST_ENV_HELPER"
			if !tc.unset {
				t.Setenv(key, tc.set)
			}
			if got := config.StringFromEnv(key, "default"); got != tc.want {
				t.Errorf("StringFromEnv(%q) = %q, want %q", tc.set, got, tc.want)
			}
		})
	}
}

func TestStringFromEnvWithAnEmptyFallback(t *testing.T) {
	t.Setenv("PATRONUS_TEST_ENV_HELPER2", "   ")
	if got := config.StringFromEnv("PATRONUS_TEST_ENV_HELPER2", ""); got != "" {
		t.Errorf("want an empty fallback to stay empty, got %q", got)
	}
}

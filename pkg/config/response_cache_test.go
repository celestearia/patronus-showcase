package config

import (
	"os"
	"testing"
)

// The switch exists so that iterating on how an answer is FORMATTED is not fought by a 30-minute TTL
// serving the previous shape back.
func TestResponseCacheSwitch(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want bool
	}{
		{"", true},       // unset: the cache is the normal, useful behaviour
		{"off", false},   // the documented idiom, matching the snapshot and obs socket
		{"OFF", false},   // case-insensitive, like every other "off" in this file
		{" off ", false}, // trimmed
		{"on", true},     // anything that is not "off" leaves it on...
		{"false", true},  // ...including words that LOOK disabling: only "off" disables, as documented
		{"0", true},
	} {
		t.Setenv("PATRONUS_RESPONSE_CACHE", tc.env)
		if tc.env == "" {
			_ = os.Unsetenv("PATRONUS_RESPONSE_CACHE")
		}
		if got := Default().ResponseCacheEnabled; got != tc.want {
			t.Errorf("PATRONUS_RESPONSE_CACHE=%q gave ResponseCacheEnabled=%v, want %v", tc.env, got, tc.want)
		}
	}
}

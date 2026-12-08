package server

import (
	"testing"

	"patronus/pkg/config"
)

func TestCorsOriginAllowed(t *testing.T) {
	cfg := config.Config{
		ChatOrigin:          "http://localhost:5173",
		AdminOrigin:         "http://localhost:5174",
		ExtraAllowedOrigins: []string{"http://192.168.1.20:5173"}, // one explicitly-configured LAN tester
	}

	cases := []struct {
		origin string
		allow  bool
	}{
		{"http://localhost:5173", true},    // ChatOrigin
		{"http://localhost:5174", true},    // AdminOrigin
		{"http://192.168.1.20:5173", true}, // explicit ExtraAllowedOrigins entry
		// Strict: NO IP-range, mDNS, or alternate-loopback widening. A LAN attacker can spoof a private IP or
		// register a *.local name, so range/suffix membership is not a trust signal — only an exact match.
		{"http://127.0.0.1:5173", false},    // loopback, but not a configured origin string
		{"http://192.168.0.20:5173", false}, // other private IP — not allowlisted
		{"http://10.0.0.5:5173", false},
		{"http://172.16.0.2:5173", false},
		{"http://my-pc.local:5173", false},  // mDNS name — attacker-registerable on the LAN
		{"http://192.168.1.20:9999", false}, // right host, wrong port: exact match only
		{"http://evil.com:5173", false},
		{"http://8.8.8.8:5173", false},
		{"", false},
	}

	for _, tc := range cases {
		got := corsOriginAllowed(cfg, tc.origin)
		if got != tc.allow {
			t.Errorf("corsOriginAllowed(%q) = %v, want %v", tc.origin, got, tc.allow)
		}
	}
}

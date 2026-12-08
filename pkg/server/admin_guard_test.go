package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"patronus/pkg/config"
)

func TestRemoteIsLocalOrTrusted(t *testing.T) {
	cfg := config.Config{AdminTrustedCIDRs: []string{"192.168.1.0/24"}}
	cases := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:5555", true},     // IPv4 loopback
		{"[::1]:5555", true},         // IPv6 loopback
		{"192.168.1.20:5555", true},  // inside the trusted CIDR
		{"192.168.2.20:5555", false}, // outside the CIDR (adjacent /24)
		{"10.0.0.5:5555", false},     // other private range, not trusted
		{"8.8.8.8:5555", false},      // public
		{"127.0.0.1", true},          // bare host, no port
		{"garbage", false},           // unparseable -> fail closed
		{"", false},                  // empty -> fail closed
	}
	for _, c := range cases {
		if got := remoteIsLocalOrTrusted(cfg, c.addr); got != c.want {
			t.Errorf("remoteIsLocalOrTrusted(%q) = %v, want %v", c.addr, got, c.want)
		}
	}
	// With NO trusted CIDR configured, admin is loopback-only: a LAN IP must be rejected.
	if remoteIsLocalOrTrusted(config.Config{}, "192.168.1.20:5555") {
		t.Error("with no trusted CIDR, a LAN IP must be rejected (loopback-only)")
	}
}

func TestWithAdminNetworkGuard(t *testing.T) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reached = true; w.WriteHeader(http.StatusOK) })
	guard := withAdminNetworkGuard(config.Config{}, next) // loopback-only (no trusted CIDR)

	serve := func(path, remote string) *httptest.ResponseRecorder {
		reached = false
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		return rec
	}

	// The PTY shell from a LAN peer: 403 BEFORE the handler runs.
	if rec := serve("/api/v1/admin/shell/input", "192.168.1.50:4444"); rec.Code != http.StatusForbidden || reached {
		t.Errorf("admin route from LAN: code=%d reached=%v; want 403, handler not reached", rec.Code, reached)
	}
	// Same route from loopback: passes through.
	if serve("/api/v1/admin/shell/input", "127.0.0.1:4444"); !reached {
		t.Error("admin route from loopback should reach the handler")
	}
	// A non-admin route from the LAN passes through (chat may bind wider than loopback).
	if serve("/api/chat", "192.168.1.50:4444"); !reached {
		t.Error("non-admin route from LAN should pass through the admin guard")
	}
}

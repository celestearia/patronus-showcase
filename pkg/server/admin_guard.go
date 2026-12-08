// Network guard for the Admin surface.
//
// BUSINESS PURPOSE: the Admin routes expose a real interactive PTY shell on the gateway host (RCE by design),
// so permission/passcode gating alone is not a sufficient boundary. This restricts every /api/v1/admin/* route
// to the LOCAL HOST (plus any explicitly-configured trusted CIDR) regardless of the bind address, so binding
// 0.0.0.0 for LAN chat testing can never expose admin/shell to a LAN peer even if they learn the passcode.
// CRITICALITY: HIGH — the network boundary for an RCE-capable surface. DEPENDS ON: pkg/config, pkg/httpx.
package server

import (
	"net"
	"net/http"
	"strings"

	"patronus/pkg/config"
	"patronus/pkg/httpx"
)

const adminRoutePrefix = "/api/v1/admin/"

// remoteIsLocalOrTrusted reports whether a request's source IP is loopback or inside a configured trusted CIDR.
// A missing or unparseable RemoteAddr is treated as UNTRUSTED (fail closed).
func remoteIsLocalOrTrusted(cfg config.Config, remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr // RemoteAddr without a port (rare) — try it as a bare host
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	for _, c := range cfg.AdminTrustedCIDRs {
		if _, network, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

// withAdminNetworkGuard 403s any /api/v1/admin/* request whose source is not local-or-trusted, BEFORE it
// reaches the route's permission check. Non-admin routes pass straight through.
func withAdminNetworkGuard(cfg config.Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, adminRoutePrefix) && !remoteIsLocalOrTrusted(cfg, request.RemoteAddr) {
			_ = httpx.WriteError(response, request, http.StatusForbidden, httpx.ErrorDetail{
				Code:           "admin_local_only",
				Message:        "Admin routes are restricted to the local host.",
				SafeNextAction: "Use the Admin surface on the gateway host, or set PATRONUS_ADMIN_TRUSTED_CIDRS for a trusted network.",
			})
			return
		}
		next.ServeHTTP(response, request)
	})
}

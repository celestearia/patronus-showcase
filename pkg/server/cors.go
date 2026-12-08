// CORS policy for the gateway.
//
// Business purpose: allow only the configured Chat/Admin SPA origins to call the
// browser-reachable routes, reflecting no other origin. In the intended deployment the SPA is
// same-origin with the gateway (dev: the Vite proxy forwards /api to the gateway; prod: the
// gateway serves the built SPA), so CORS is a defensive fallback for a genuinely cross-origin
// deployment rather than the primary path.
// Criticality: HIGH - a wildcard or over-broad origin/route grant would widen the trust boundary.
// Interconnections: composed in server.New around the mux; reads config origins.
package server

import (
	"net/http"

	"patronus/pkg/config"
)

// corsAllowedRoutes maps each browser-reachable route to its allowed methods. Any route not in
// this set gets no CORS grant and no preflight acceptance.
var corsAllowedRoutes = map[string]string{
	"/api/chat":          "POST, OPTIONS",
	"/api/chat/sessions": "GET, POST, OPTIONS",
	"/api/entity":        "POST, OPTIONS",
	"/healthz":           "GET, OPTIONS",
}

func corsOriginAllowed(cfg config.Config, origin string) bool {
	if origin == "" {
		return false
	}
	if origin == cfg.ChatOrigin || origin == cfg.AdminOrigin {
		return true
	}
	// Explicit LAN-tester origins only — EXACT match, never a prefix/suffix/CIDR/mDNS pattern (an attacker on
	// the LAN can register a *.local name or spoof a private IP, so range-membership is not a trust signal).
	for _, allowed := range cfg.ExtraAllowedOrigins {
		if origin == allowed {
			return true
		}
	}
	return false
}

// withCORS applies a strict, origin-allowlisted CORS policy to the browser-reachable routes only.
// It reflects only configured origins (never a wildcard), allows credentials because the local
// session rides a cookie, sets Vary: Origin for correct caching, and scopes preflight acceptance
// to allowlisted routes.
func withCORS(cfg config.Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		origin := request.Header.Get("Origin")
		methods, routeAllowed := corsAllowedRoutes[request.URL.Path]
		if routeAllowed && corsOriginAllowed(cfg, origin) {
			response.Header().Set("Access-Control-Allow-Origin", origin)
			response.Header().Set("Access-Control-Allow-Methods", methods)
			response.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			response.Header().Set("Access-Control-Allow-Credentials", "true")
			response.Header().Add("Vary", "Origin")
		}
		if request.Method == http.MethodOptions {
			if routeAllowed {
				response.WriteHeader(http.StatusNoContent)
			} else {
				// Preflight for a non-CORS route is not accepted; route it normally (404).
				next.ServeHTTP(response, request)
			}
			return
		}
		next.ServeHTTP(response, request)
	})
}

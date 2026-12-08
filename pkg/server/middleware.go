// Security-header and panic-recovery middleware for the gateway.
//
// Business purpose: make the gateway the enforcement point for the Content-Security-Policy
// (Docs/security/content-security.md) and turn any handler panic into a sanitized, logged error
// rather than a leaked stack trace or a silently truncated stream.
// Criticality: HIGH - CSP is the defense-in-depth backstop behind escape-at-render; recovery keeps
// the edge from leaking internals.
// Interconnections: composed in server.New; uses httpx for request id + error envelopes.
package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log"
	"net/http"
	"strings"

	"patronus/pkg/httpx"
)

type cspNonceKey struct{}

// contentSecurityPolicy is the gateway CSP (content-security.md §3). script/style carry a
// per-response nonce so the gateway-served SPA can opt in; everything else is 'self' or 'none'.
func contentSecurityPolicy(nonce string) string {
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self' 'nonce-" + nonce + "'",
		"style-src 'self' 'nonce-" + nonce + "'",
		"img-src 'self' data:",
		"font-src 'self'",
		"connect-src 'self'",
		"object-src 'none'",
		"base-uri 'none'",
		"frame-ancestors 'none'",
		"form-action 'self'",
	}, "; ")
}

// withSecurityHeaders sets the CSP + companion hardening headers on every response and exposes the
// per-response nonce via context for future HTML rendering.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		nonce := newCSPNonce()
		header := response.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy(nonce))
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		ctx := context.WithValue(request.Context(), cspNonceKey{}, nonce)
		next.ServeHTTP(response, request.WithContext(ctx))
	})
}

// CSPNonce returns the per-response CSP nonce (for a future gateway-served HTML document).
func CSPNonce(request *http.Request) string {
	nonce, _ := request.Context().Value(cspNonceKey{}).(string)
	return nonce
}

func newCSPNonce() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(raw[:])
}

// recoveringWriter tracks whether a status/body was written so recovery knows if it may still send
// a sanitized error, and preserves Flusher so SSE keeps working.
type recoveringWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (writer *recoveringWriter) WriteHeader(code int) {
	writer.wroteHeader = true
	writer.ResponseWriter.WriteHeader(code)
}

func (writer *recoveringWriter) Write(data []byte) (int, error) {
	writer.wroteHeader = true
	return writer.ResponseWriter.Write(data)
}

func (writer *recoveringWriter) Flush() {
	if flusher, ok := writer.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// withRecover converts a handler panic into a logged (request-id-tagged, no PII) entry and, if no
// response has been written yet, a sanitized 500 — instead of a leaked stack trace or a truncated
// mid-SSE stream.
func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		wrapped := &recoveringWriter{ResponseWriter: response}
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("gateway: recovered panic (request %s): %v", httpx.RequestID(request), recovered)
				if !wrapped.wroteHeader {
					_ = httpx.WriteError(wrapped, request, http.StatusInternalServerError, httpx.ErrorDetail{
						Code:           "internal_error",
						Message:        "The gateway hit an unexpected error.",
						DataChanged:    false,
						SafeNextAction: "Try again; if it persists, check the gateway logs.",
					})
				}
			}
		}()
		next.ServeHTTP(wrapped, request)
	})
}

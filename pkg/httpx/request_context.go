// Package httpx contains shared HTTP boundary helpers for the Go gateway.
//
// Business purpose: centralize request identity and response envelopes so Chat
// and Admin routes share one observable edge contract.
// Criticality: HIGH - request ids and sanitized errors are foundational for
// audit, debugging, and support without leaking sensitive data.
// Interconnections: used by pkg/server, pkg/api, and future audit middleware.
package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

// RequestIDHeader is the authoritative gateway-generated request id header.
const RequestIDHeader = "X-Request-ID"

type requestIDContextKey struct{}

var fallbackRequestCounter uint64

// WithRequestID assigns a gateway-generated request id to each request.
func WithRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestID := NewRequestID()
		response.Header().Set(RequestIDHeader, requestID)
		ctx := context.WithValue(request.Context(), requestIDContextKey{}, requestID)
		next.ServeHTTP(response, request.WithContext(ctx))
	})
}

// RequestID returns the gateway-generated request id from the request context.
func RequestID(request *http.Request) string {
	requestID, ok := request.Context().Value(requestIDContextKey{}).(string)
	if !ok {
		return ""
	}
	return requestID
}

// NewRequestID creates an opaque local request id.
func NewRequestID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "req_" + hex.EncodeToString(raw[:])
	}
	counter := atomic.AddUint64(&fallbackRequestCounter, 1)
	return fmt.Sprintf("req_%d_%d", time.Now().UTC().UnixNano(), counter)
}

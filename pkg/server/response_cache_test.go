package server

import (
	"testing"

	"patronus/pkg/config"
)

// REGRESSION: "disabled" has to mean a NIL INTERFACE, not an interface holding a nil pointer. The chat
// handler gates on `cache != nil`, so a typed nil would pass that gate and then panic on the nil receiver
// (Configure dereferences it). This asserts the distinction that an `== nil` in the wiring cannot express
// by accident.
func TestADisabledResponseCacheIsAnUntypedNil(t *testing.T) {
	cfg := config.Default()
	cfg.ResponseCacheEnabled = false
	got := responseCacheFor(cfg)
	if got != nil {
		t.Fatalf("a disabled cache returned a non-nil interface (%T) — every cache != nil guard will pass", got)
	}

	cfg.ResponseCacheEnabled = true
	if responseCacheFor(cfg) == nil {
		t.Error("an enabled cache returned nil")
	}
}

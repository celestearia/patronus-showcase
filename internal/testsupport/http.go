// Package testsupport provides small helpers for gateway tests.
//
// Business purpose: keep contract tests readable without hiding production
// behavior behind broad mocks.
// Criticality: MEDIUM - test helpers support security boundary regression tests.
// Interconnections: imported only by tests under pkg and future integration
// harnesses.
package testsupport

import (
	"encoding/json"
	"testing"
)

// DecodeJSON decodes a JSON test response into target.
func DecodeJSON(t *testing.T, body []byte, target any) {
	t.Helper()
	if err := json.Unmarshal(body, target); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
}

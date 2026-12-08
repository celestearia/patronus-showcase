package shell

import (
	"os"
	"testing"
)

// requirePTY decides what an unavailable PTY means.
//
// Two tests spawn a real PTY and used to call t.Skipf when that failed. A skip is right on a machine
// that genuinely cannot allocate one — but in CI it turns the only coverage of the live shell path
// into a silent pass, which is exactly the failure mode the dunk test exists to prevent. CI sets
// PATRONUS_REQUIRE_PTY=1, and there an unavailable PTY is a failure.
func requirePTY(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	if os.Getenv("PATRONUS_REQUIRE_PTY") != "" {
		t.Fatalf("PATRONUS_REQUIRE_PTY is set but no PTY could be allocated: %v", err)
	}
	t.Skipf("PTY unavailable in this environment (set PATRONUS_REQUIRE_PTY=1 to make this a failure): %v", err)
}

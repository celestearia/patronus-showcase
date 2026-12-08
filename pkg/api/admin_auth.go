// The claim passcode: the one job PATRONUS_ADMIN_PASSCODE still has.
//
// BUSINESS PURPOSE: this file used to hold the whole admin authorization model -- a TTL-bounded
// elevation record per session, with the passcode as the thing that conferred the Admin role. ADR-0017
// replaced that: the role is a property of a users row, so a second mechanism answering "is this an
// operator?" would be the same fact stored twice. What remains is bootstrap only. On an unclaimed
// instance -- no users at all -- the passcode is what proves the person at the browser is the one who
// installed the gateway, and lets them create the first Admin account.
//
// WHAT WAS DELETED, so the absence reads as a decision rather than an oversight: Escalate, IsElevated,
// ElevationExpiresIn, Revoke, pruneLocked, the 30-minute TTL, the 256-session cap and the in-memory
// map. Three of those were latent defects rather than features -- a gateway restart silently
// de-elevated every operator, the session cap refused a NEW escalation at the limit in a way
// indistinguishable from a wrong passcode, and Revoke had no caller because a cookie with no
// server-side record could not be revoked.
//
// CRITICALITY LEVEL: CRITICAL - it guards the creation of the first administrator. After that it
// guards nothing, which is why ClaimFirstUser refuses once any user exists.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Config: pkg/config supplies AdminPasscode (empty => claiming is disabled, fail closed).
//   - pkg/api/auth.go: the only caller, on POST /api/v1/auth/claim.
//   - pkg/storage: ClaimFirstUser settles the "exactly one admin" race in SQL.
package api

import (
	"crypto/sha256"
	"crypto/subtle"
)

// ClaimPasscode holds the configured bootstrap secret.
//
// The zero value is not usable; construct with NewClaimPasscode. An empty passcode means claiming is
// disabled, which is the fail-closed direction: an operator who has not set a passcode has not opted
// into letting a browser create the first administrator.
type ClaimPasscode struct {
	passcodeHash [32]byte // sha256 of the configured passcode; the zero-array case is handled via `enabled`
	enabled      bool
}

// NewClaimPasscode builds the gate. An empty passcode yields a disabled one.
func NewClaimPasscode(passcode string) *ClaimPasscode {
	gate := &ClaimPasscode{}
	if passcode != "" {
		gate.passcodeHash = sha256.Sum256([]byte(passcode))
		gate.enabled = true
	}
	return gate
}

// Enabled reports whether a passcode is configured. When false, an unclaimed instance cannot be
// claimed through the browser at all, and the login screen says so rather than offering a form that
// cannot succeed.
func (c *ClaimPasscode) Enabled() bool { return c != nil && c.enabled }

// Verify compares a candidate against the configured passcode in constant time.
//
// Both sides are hashed to a fixed 32 bytes first, which makes the comparison length-independent --
// otherwise the time taken would leak the passcode's length.
func (c *ClaimPasscode) Verify(candidate string) bool {
	if !c.Enabled() {
		return false
	}
	got := sha256.Sum256([]byte(candidate))
	return subtle.ConstantTimeCompare(c.passcodeHash[:], got[:]) == 1
}

// Password hashing and verification for the local (pre-SSO) auth path.
//
// BUSINESS PURPOSE: ADR-0017 replaced an anonymous cookie with named accounts, which means this
// deployment now stores credentials. This file is the only place a password is turned into something
// storable, and the only place a candidate is checked against it.
// CRITICALITY: CRITICAL - every defect here is an authentication defect. The failure direction is
// chosen deliberately in each function: anything unparseable, out of range, or unexpected verifies
// FALSE rather than being treated as "no password set".
// INTERCONNECTIONS: upstream - pkg/api/auth.go (login and claim) and pkg/api/admin_users.go (admin-set
// passwords). Downstream - the users.password_hash column written by pkg/storage/users.go.
//
// WHY PBKDF2 AND NOT ARGON2ID. argon2id is the better primitive on paper: memory-hardness defeats GPU
// and ASIC attackers in a way PBKDF2 structurally cannot. Two things decided against it here. First,
// cost: it is a sixth direct dependency on a repository that has five, and 64 MiB of allocation per
// login attempt on a machine that is also running Ollama is a denial-of-service surface in its own
// right. Second, and more honestly: an attacker who can read users.password_hash already has
// filesystem access to a host whose admin surface serves a real PTY, so memory-hardness is protecting
// the attacker's SLOWEST remaining option. PBKDF2-HMAC-SHA256 at 600k iterations is OWASP's current
// recommendation for this construction and is permitted by NIST SP 800-63B. If this ever stops being a
// single-machine deployment, revisit — the encoded hash carries its own parameters precisely so that
// the algorithm label can gain a second value without a flag day.
package auth

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Hash parameters. The iteration count is also written INTO each hash, so changing this constant
// raises the cost for new and re-hashed passwords without invalidating existing ones.
const (
	// pbkdf2Iterations is OWASP's current figure for PBKDF2-HMAC-SHA256.
	pbkdf2Iterations = 600_000
	// pbkdf2SaltBytes is 128 bits, per user, from crypto/rand. Also the minimum crypto/pbkdf2 accepts
	// under FIPS-140-only mode, so going lower would break on a FIPS build.
	pbkdf2SaltBytes = 16
	// pbkdf2KeyBytes matches SHA-256's output size; a longer derived key buys nothing here.
	pbkdf2KeyBytes = 32
	// algorithmLabel is the first field of the encoded hash. A second KDF would add a second label
	// rather than changing this one.
	algorithmLabel = "pbkdf2-sha256"
)

// Password length bounds, enforced before any hashing happens.
const (
	// MinPasswordBytes is 12 rather than 8 because this credential reaches a surface that hosts a real
	// PTY, and because the first slice ships with no account lockout. Fewer characters would be a
	// guessable secret in front of remote code execution.
	MinPasswordBytes = 12
	// MaxPasswordBytes bounds the KDF input. HMAC-SHA256 pre-hashes any key longer than its 64-byte
	// block, so a longer password adds no entropy to the derivation — it only adds CPU. Unlike bcrypt
	// there is no silent truncation at 72 bytes, so this bound is about cost, not correctness.
	MaxPasswordBytes = 256
)

// Iteration bounds applied when READING a stored hash. A row that claims 1 iteration would be
// instantly crackable; one that claims a billion is a one-request denial of service. Neither can be
// produced by this package, so either means the row is corrupt or hostile, and both are rejected.
const (
	minStoredIterations = 100_000
	maxStoredIterations = 10_000_000
)

// Sentinel errors. ErrWeakPassword and ErrPasswordTooLong are safe to surface to a client; the others
// describe a corrupt stored value and must not be, because they would tell a caller something about
// the row rather than about their input.
var (
	ErrWeakPassword         = fmt.Errorf("password must be at least %d characters", MinPasswordBytes)
	ErrPasswordTooLong      = fmt.Errorf("password must be at most %d characters", MaxPasswordBytes)
	ErrMalformedHash        = errors.New("stored password hash is malformed")
	ErrUnsupportedKDF       = errors.New("stored password hash uses an unsupported algorithm")
	ErrIterationsOutOfRange = errors.New("stored password hash declares an implausible iteration count")
)

// encoding is base64url without padding: "$" is the field delimiter and "=" would add a character
// class to the format for no benefit.
var encoding = base64.RawURLEncoding

// ValidatePassword bounds a candidate password. Called before hashing, and before verifying, so an
// oversized input can never reach the KDF.
//
// It deliberately checks LENGTH ONLY — no character-class rules. Composition requirements are known to
// push people toward predictable substitutions and a sticky note, and with a 12-character floor the
// entropy argument does not need them.
func ValidatePassword(password string) error {
	if len(password) < MinPasswordBytes {
		return ErrWeakPassword
	}
	if len(password) > MaxPasswordBytes {
		return ErrPasswordTooLong
	}
	return nil
}

// HashPassword derives a storable hash from a plaintext password.
//
// The returned string is self-describing — "$pbkdf2-sha256$i=<n>$<salt>$<key>" — so Verify can use the
// parameters the hash was MADE with rather than whatever the constants happen to say today. Without
// that, raising pbkdf2Iterations would lock out every existing account.
func HashPassword(password string) (string, error) {
	return hashPasswordWith(password, pbkdf2Iterations)
}

// hashPasswordWith is HashPassword with the cost supplied rather than assumed.
//
// IT EXISTS FOR THE TESTS, and the reason is worth stating: one derivation at the production count
// costs over a second under the race detector, so a test that needs a dozen hashes to check something
// unrelated to cost -- that salts differ, say, or that the package is race-free -- would add minutes to
// the suite. A suite that slow gets skipped, and a skipped test protects nothing.
//
// It is unexported and takes the cost as an ARGUMENT rather than reading a mutable package variable,
// because a settable global is the bug class this repository has already been bitten by (see the
// package-global cookie policy that pkg/api/admin_cleaner.go deliberately avoided). Production has
// exactly one caller, passing exactly one value, and TestHashPassword_CostIsInTheIntendedBand pins
// what that value costs.
func hashPasswordWith(password string, iterations int) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt, err := randomBytes(pbkdf2SaltBytes)
	if err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, pbkdf2KeyBytes)
	if err != nil {
		return "", fmt.Errorf("derive password key: %w", err)
	}
	return fmt.Sprintf("$%s$i=%d$%s$%s", algorithmLabel, iterations,
		encoding.EncodeToString(salt), encoding.EncodeToString(key)), nil
}

// VerifyPassword checks a candidate against a stored hash.
//
// IT RETURNS (false, nil) FOR EVERY BAD OUTCOME THE CALLER SHOULD TREAT AS "WRONG PASSWORD", including
// an empty, truncated, or otherwise unparseable stored hash. A malformed row must never be mistaken for
// "this account has no password", because that reading authenticates. The error return exists only so a
// caller that wants to LOG a corrupt row can; it must not change the authentication decision, and
// pkg/api/auth.go ignores it for exactly that reason.
//
// The second return also means a nil error with false is the ordinary wrong-password case, so there is
// no branch a timing attack can distinguish on that axis.
func VerifyPassword(stored, candidate string) (bool, error) {
	params, salt, want, err := parseHash(stored)
	if err != nil {
		return false, err
	}
	// Bound the candidate before spending the KDF on it. Note this runs AFTER parseHash so that a
	// malformed row and an oversized candidate cost the same negligible amount — neither reveals
	// anything about the other.
	if err := ValidatePassword(candidate); err != nil {
		return false, nil
	}
	got, err := pbkdf2.Key(sha256.New, candidate, salt, params, pbkdf2KeyBytes)
	if err != nil {
		return false, fmt.Errorf("derive candidate key: %w", err)
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// NeedsRehash reports whether a stored hash was made with fewer iterations than the current setting.
//
// The caller re-hashes on a SUCCESSFUL login, which is the only moment the plaintext is available. A
// hash that cannot be parsed returns false: it is not a candidate for an upgrade, it is a row to be
// replaced deliberately.
func NeedsRehash(stored string) bool {
	params, _, _, err := parseHash(stored)
	if err != nil {
		return false
	}
	return params < pbkdf2Iterations
}

// parseHash splits and validates an encoded hash.
//
// STRICT BY DESIGN. Every field is checked for presence, shape and exact length, and the iteration
// count is range-bounded. The alternative — being permissive and letting a short salt or a one-byte key
// through — turns a corrupt row into a weak credential rather than a rejected one.
func parseHash(stored string) (iterations int, salt, key []byte, err error) {
	if stored == "" {
		return 0, nil, nil, ErrMalformedHash
	}
	// A leading "$" means the first field is empty: "", algo, i=n, salt, key.
	fields := strings.Split(stored, "$")
	if len(fields) != 5 || fields[0] != "" {
		return 0, nil, nil, ErrMalformedHash
	}
	if fields[1] != algorithmLabel {
		return 0, nil, nil, ErrUnsupportedKDF
	}
	rawIterations, ok := strings.CutPrefix(fields[2], "i=")
	if !ok {
		return 0, nil, nil, ErrMalformedHash
	}
	iterations, convErr := strconv.Atoi(rawIterations)
	if convErr != nil {
		return 0, nil, nil, ErrMalformedHash
	}
	if iterations < minStoredIterations || iterations > maxStoredIterations {
		return 0, nil, nil, ErrIterationsOutOfRange
	}
	if salt, err = encoding.DecodeString(fields[3]); err != nil || len(salt) != pbkdf2SaltBytes {
		return 0, nil, nil, ErrMalformedHash
	}
	if key, err = encoding.DecodeString(fields[4]); err != nil || len(key) != pbkdf2KeyBytes {
		return 0, nil, nil, ErrMalformedHash
	}
	return iterations, salt, key, nil
}

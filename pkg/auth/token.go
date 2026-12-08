// Credential minting: session bearer tokens and the randomness every secret in this package needs.
//
// BUSINESS PURPOSE: a signed-in session is carried by a bearer token in a cookie. This file is the only
// place that token is created, so the properties it must have are stated and enforced once.
// CRITICALITY: CRITICAL - a predictable session token is a complete authentication bypass, with no
// password needed and nothing in the logs to show for it.
// INTERCONNECTIONS: upstream - pkg/api/auth.go mints a token on login and claim. Downstream -
// pkg/storage/auth_sessions.go stores only its SHA-256 digest, never the token itself.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// Session token shape.
const (
	// SessionTokenPrefix lets a malformed cookie be rejected on shape, before it becomes a database
	// query. It is never logged, with or without the prefix.
	SessionTokenPrefix = "pas_"
	// sessionTokenBytes is 32 (256 bits). Sixteen would already be far beyond brute force; this is the
	// sole credential for an entire authenticated session in front of a surface that serves a real
	// PTY, and the extra sixteen bytes cost nothing.
	sessionTokenBytes = 32
	// sessionTokenLength is the exact length of a well-formed token: the prefix plus hex of the raw
	// bytes. Checked before use so a multi-megabyte cookie never reaches the store.
	sessionTokenLength = len(SessionTokenPrefix) + sessionTokenBytes*2
)

// NewSessionToken mints a session bearer token.
//
// IT RETURNS AN ERROR AND HAS NO FALLBACK PATH, which is a deliberate break from every other id
// generator in this codebase. newChatSessionID and the old newLocalSessionID both fall back to a
// counter plus a timestamp when crypto/rand fails, and for them that is right: those ids are NAMES, and
// the only risk of a predictable name is a collision.
//
// This is a CREDENTIAL. A counter-based fallback would be guessable by anyone who knew it had fired —
// recompute the nanosecond timestamp and the counter and you have minted someone else's session. A
// failing CSPRNG means the machine is broken, and the correct response to a broken machine is to refuse
// to issue credentials, not to issue weak ones.
func NewSessionToken() (string, error) {
	raw, err := randomBytes(sessionTokenBytes)
	if err != nil {
		return "", err
	}
	return SessionTokenPrefix + hex.EncodeToString(raw), nil
}

// LooksLikeSessionToken reports whether a value is shaped like a token this package minted.
//
// It is a CHEAP PRE-FILTER, not an authentication check: a well-shaped token is still looked up, and an
// unknown one still fails. Its job is to keep a hostile or merely stale cookie from turning into a
// database round-trip, and to bound the input length at the edge (NASA rule 4) before anything hashes
// it.
func LooksLikeSessionToken(token string) bool {
	if len(token) != sessionTokenLength || !strings.HasPrefix(token, SessionTokenPrefix) {
		return false
	}
	// The body must be lowercase hex, which is what hex.EncodeToString produces. Decoding is the
	// cheapest exact check and rejects any other character class.
	_, err := hex.DecodeString(strings.TrimPrefix(token, SessionTokenPrefix))
	return err == nil
}

// randomBytes reads n cryptographically random bytes, or fails.
//
// Go 1.24 made crypto/rand.Read panic rather than return an error on a broken CSPRNG, so in practice
// this error path is unreachable. It is written anyway: it costs one branch, it documents that failing
// is the intended behaviour rather than an oversight, and it means this function reads correctly if the
// standard library's contract ever changes back.
func randomBytes(n int) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("read %d random bytes: %w", n, err)
	}
	return buf, nil
}

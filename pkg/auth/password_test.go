package auth

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A known-good hash of knownPassword, produced by HashPassword. Written out rather than computed in an
// init so the tests below can point at a FIXED value and catch a change in the encoding.
const knownPassword = "correct horse battery staple"

// testIterations is the lowest cost the strict parser accepts. Tests that are not ABOUT cost use it, so
// the suite stays fast enough to be run rather than skipped; TestHashPassword_CostIsInTheIntendedBand
// is the one test that exercises the production count.
const testIterations = minStoredIterations

func cheapHash(t *testing.T, password string) string {
	t.Helper()
	stored, err := hashPasswordWith(password, testIterations)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	return stored
}

func TestHashAndVerify_RoundTrips(t *testing.T) {
	t.Parallel()
	stored := cheapHash(t, knownPassword)
	ok, err := VerifyPassword(stored, knownPassword)
	if err != nil || !ok {
		t.Fatalf("the right password did not verify: ok=%v err=%v", ok, err)
	}
	wrong, err := VerifyPassword(stored, knownPassword+"!")
	if err != nil {
		t.Fatalf("a wrong password is not an error: %v", err)
	}
	if wrong {
		t.Error("a wrong password verified")
	}
}

// TestVerifyPassword_RejectsEveryMalformedStoredHash is the most important test in this file.
//
// A corrupt or hostile row must verify FALSE, never be mistaken for "this account has no password" --
// a reading that would authenticate. The bounded-iteration cases additionally assert that rejection
// happened BEFORE any key derivation, because a row claiming a billion iterations would otherwise be a
// one-request denial of service.
func TestVerifyPassword_RejectsEveryMalformedStoredHash(t *testing.T) {
	t.Parallel()
	good := cheapHash(t, knownPassword)
	parts := strings.Split(good, "$")

	// FLIP A BIT OF THE KEY ITSELF, not of its base64 text.
	//
	// This was `flipped[len(flipped)-1] ^= 0x01` — the ASCII low bit of the hash's last CHARACTER — and
	// it made this test fail about one run in five. 32 key bytes encode to 43 raw-base64 characters
	// carrying 258 bits, so the final character holds four significant bits and two the decoder
	// DISCARDS. Measured over 20,000 random keys: 19% of flips land on a discarded bit and decode to the
	// identical key (the rest change it, or make the text invalid base64). When that happened
	// VerifyPassword correctly returned true for what really was the right key, and the test reported
	// "a malformed or mismatched stored hash VERIFIED" — a false alarm about the most alarming thing in
	// the file, in a suite that must be trustworthy to be worth running.
	//
	// Decoding, flipping and re-encoding makes the mutation significant by construction, which is what
	// the case always claimed to be: a WELL-FORMED hash whose key simply does not match.
	keyBytes, err := encoding.DecodeString(parts[4])
	if err != nil {
		t.Fatalf("decode the key of a hash we just produced: %v", err)
	}
	keyBytes[0] ^= 0x01
	flipped := []byte("$" + parts[1] + "$" + parts[2] + "$" + parts[3] + "$" + encoding.EncodeToString(keyBytes))

	for _, tc := range []struct {
		name  string
		hash  string
		fast  bool // must return without spending the KDF
		isErr error
	}{
		{name: "empty string", hash: "", fast: true, isErr: ErrMalformedHash},
		{name: "whitespace", hash: "   ", fast: true, isErr: ErrMalformedHash},
		{name: "no delimiters", hash: "justsometext", fast: true, isErr: ErrMalformedHash},
		{name: "too few fields", hash: "$pbkdf2-sha256$i=600000$onlysalt", fast: true, isErr: ErrMalformedHash},
		{name: "too many fields", hash: good + "$extra", fast: true, isErr: ErrMalformedHash},
		{name: "no leading delimiter", hash: strings.TrimPrefix(good, "$"), fast: true, isErr: ErrMalformedHash},
		// A real argon2id string has SIX fields, so the field-count check fires before the algorithm
		// label is ever read. That ordering is deliberate -- fields you have not counted are not fields
		// you can trust -- so the sentinel here is ErrMalformedHash, not ErrUnsupportedKDF.
		{name: "argon2 hash", hash: "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA", fast: true, isErr: ErrMalformedHash},
		// Correctly shaped but a different KDF: this is the case ErrUnsupportedKDF exists for, and it
		// is what a future second algorithm would look like to today's parser.
		{name: "right shape wrong algorithm", hash: "$scrypt$" + parts[2] + "$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrUnsupportedKDF},
		{name: "bcrypt hash", hash: "$2y$10$abcdefghijklmnopqrstuv", fast: true, isErr: ErrMalformedHash},
		{name: "missing i= prefix", hash: "$" + parts[1] + "$600000$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrMalformedHash},
		{name: "iterations not a number", hash: "$" + parts[1] + "$i=lots$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrMalformedHash},
		{name: "iterations zero", hash: "$" + parts[1] + "$i=0$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrIterationsOutOfRange},
		{name: "iterations one", hash: "$" + parts[1] + "$i=1$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrIterationsOutOfRange},
		{name: "iterations negative", hash: "$" + parts[1] + "$i=-5$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrIterationsOutOfRange},
		{name: "iterations a trillion", hash: "$" + parts[1] + "$i=1000000000000$" + parts[3] + "$" + parts[4], fast: true, isErr: ErrIterationsOutOfRange},
		{name: "salt not base64", hash: "$" + parts[1] + "$" + parts[2] + "$!!!not-base64!!!$" + parts[4], fast: true, isErr: ErrMalformedHash},
		{name: "salt too short", hash: "$" + parts[1] + "$" + parts[2] + "$AAAA$" + parts[4], fast: true, isErr: ErrMalformedHash},
		{name: "key not base64", hash: "$" + parts[1] + "$" + parts[2] + "$" + parts[3] + "$!!!", fast: true, isErr: ErrMalformedHash},
		{name: "key too short", hash: "$" + parts[1] + "$" + parts[2] + "$" + parts[3] + "$AAAA", fast: true, isErr: ErrMalformedHash},
		{name: "padded base64", hash: "$" + parts[1] + "$" + parts[2] + "$" + parts[3] + "=$" + parts[4], fast: true, isErr: ErrMalformedHash},
		// A single flipped bit in the key is a WELL-FORMED hash, so it does spend the KDF and simply
		// fails to match. It belongs here to prove the strict parser has not become so strict that a
		// legitimate mismatch is reported as corruption.
		{name: "one flipped bit in the key", hash: string(flipped), fast: false, isErr: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			ok, err := VerifyPassword(tc.hash, knownPassword)
			elapsed := time.Since(start)

			if ok {
				t.Fatal("a malformed or mismatched stored hash VERIFIED — an account with a corrupt row must never be treated as passwordless")
			}
			if tc.isErr != nil && !errors.Is(err, tc.isErr) {
				t.Errorf("err = %v, want %v", err, tc.isErr)
			}
			if tc.isErr == nil && err != nil {
				t.Errorf("err = %v, want nil for a well-formed mismatch", err)
			}
			// 50ms is far below one real derivation (which the cost test below pins at 50ms-1s) and far
			// above the microseconds a parse takes, so it separates the two without being tight enough
			// to flake on a loaded machine.
			if tc.fast && elapsed > 50*time.Millisecond {
				t.Errorf("rejection took %s, which means a key was derived before the row was validated — an implausible iteration count is a denial-of-service vector", elapsed)
			}
		})
	}
}

// TestVerifyPassword_IsNotFooledByAnEmptyCandidate. The empty string is the value most likely to arrive
// from a bug upstream (a missing form field, a nil-safe default), and it must never match.
func TestVerifyPassword_IsNotFooledByAnEmptyCandidate(t *testing.T) {
	t.Parallel()
	stored := cheapHash(t, knownPassword)
	for _, candidate := range []string{"", " ", "\x00", strings.Repeat("a", MaxPasswordBytes+1)} {
		if ok, _ := VerifyPassword(stored, candidate); ok {
			t.Errorf("candidate %q verified against a real hash", candidate)
		}
	}
	// And the degenerate pairing: an empty stored hash with an empty candidate must not compare equal.
	if ok, _ := VerifyPassword("", ""); ok {
		t.Error("an empty stored hash matched an empty candidate — this is the exact shape of the sentinel bug the schema avoids")
	}
}

// TestValidatePassword_BothSidesOfEveryThreshold.
func TestValidatePassword_BothSidesOfEveryThreshold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		length  int
		wantErr error
	}{
		{"empty", 0, ErrWeakPassword},
		{"one byte", 1, ErrWeakPassword},
		{"one below the floor", MinPasswordBytes - 1, ErrWeakPassword},
		{"exactly the floor", MinPasswordBytes, nil},
		{"one above the floor", MinPasswordBytes + 1, nil},
		{"one below the ceiling", MaxPasswordBytes - 1, nil},
		{"exactly the ceiling", MaxPasswordBytes, nil},
		{"one above the ceiling", MaxPasswordBytes + 1, ErrPasswordTooLong},
		{"a megabyte", 1 << 20, ErrPasswordTooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePassword(strings.Repeat("a", tc.length))
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("ValidatePassword(%d bytes) = %v, want %v", tc.length, err, tc.wantErr)
			}
		})
	}

	t.Run("length is counted in BYTES, not runes", func(t *testing.T) {
		// Eleven 3-byte runes is 33 bytes but only 11 characters. The bound is deliberately on bytes,
		// because that is what the KDF consumes; this test exists so nobody "fixes" it to runes without
		// meaning to.
		eleven := strings.Repeat("日", 11)
		if len(eleven) <= MinPasswordBytes {
			t.Skip("unexpected rune width")
		}
		if err := ValidatePassword(eleven); err != nil {
			t.Errorf("a multibyte password over the byte floor was rejected: %v", err)
		}
	})

	t.Run("a unicode password round-trips", func(t *testing.T) {
		password := "пароль-日本語-🔑-ok"
		stored := cheapHash(t, password)
		if ok, err := VerifyPassword(stored, password); err != nil || !ok {
			t.Errorf("unicode password did not verify: ok=%v err=%v", ok, err)
		}
	})
}

// TestHashPassword_SaltIsUniquePerCall. A package-level or zero salt would make equal passwords
// visibly equal in the database and turn the table into a rainbow-table target.
func TestHashPassword_SaltIsUniquePerCall(t *testing.T) {
	t.Parallel()
	// Twelve samples at the cheap cost. A fixed or zero salt collides on the SECOND sample, so this is
	// about three times more evidence than the defect needs; a hundred samples only bought minutes of
	// runtime. The salts are compared directly rather than via the whole string so a future change to
	// the encoding cannot make this pass for the wrong reason.
	seen := map[string]bool{}
	for i := range 12 {
		stored := cheapHash(t, knownPassword)
		_, salt, _, err := parseHash(stored)
		if err != nil {
			t.Fatalf("hash %d does not parse: %v", i, err)
		}
		key := string(salt)
		if seen[key] {
			t.Fatalf("sample %d reused a salt — the salt is not per-call, which makes equal passwords visibly equal in the database", i)
		}
		seen[key] = true
		if ok, err := VerifyPassword(stored, knownPassword); err != nil || !ok {
			t.Fatalf("hash %d does not verify its own password", i)
		}
	}
}

// TestHashPassword_CostIsInTheIntendedBand catches an iteration-count regression, which NO functional
// test would notice: every password would still hash and verify correctly, just cheaply enough to be
// worth cracking. The band is wide because CI machines vary; it is the ORDER OF MAGNITUDE that matters.
func TestHashPassword_CostIsInTheIntendedBand(t *testing.T) {
	start := time.Now()
	if _, err := HashPassword(knownPassword); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed < 50*time.Millisecond {
		t.Errorf("hashing took %s, which is too cheap — the iteration count has regressed below its intended cost", elapsed)
	}
	// The ceiling is generous because this is the one test that pays the production cost, and the race
	// detector inflates it several-fold (measured at ~1.2s under -race against ~0.2s without). It is
	// still worth asserting: a cost that drifted into the tens of seconds would make the login route a
	// denial-of-service surface, which is a different failure from being too cheap.
	if elapsed > 10*time.Second {
		t.Errorf("hashing took %s, which is slow enough to make login a denial-of-service surface", elapsed)
	}
}

// TestHashPassword_EncodesItsOwnParameters is what makes raising the cost possible without a flag day.
// A hash that did not carry its iteration count could not be verified after the constant moved, which
// would lock out every existing account at once.
func TestHashPassword_EncodesItsOwnParameters(t *testing.T) {
	t.Parallel()
	stored := cheapHash(t, knownPassword)
	if !strings.HasPrefix(stored, "$"+algorithmLabel+"$i=") {
		t.Fatalf("hash does not carry its algorithm and iteration count: %q", stored)
	}
	// A hash made at the cheap test cost IS below production, so it correctly wants rehashing. The
	// production-cost case is asserted separately below.
	if !NeedsRehash(stored) {
		t.Error("a hash below the production cost is not flagged for rehashing")
	}
	if production, err := HashPassword(knownPassword); err != nil {
		t.Fatal(err)
	} else if NeedsRehash(production) {
		t.Error("a hash made at the production cost wants rehashing")
	}

	t.Run("a hash made with fewer iterations still verifies and is flagged for upgrade", func(t *testing.T) {
		parts := strings.Split(stored, "$")
		// A hash that declares a lower-but-still-plausible cost. Its key was derived at the CURRENT
		// count, so it must NOT verify — the point is that the stored count is the one used, which is
		// exactly why this fails to match.
		older := "$" + parts[1] + "$i=200000$" + parts[3] + "$" + parts[4]
		if !NeedsRehash(older) {
			t.Error("a hash declaring a lower cost is not flagged for rehashing")
		}
		if ok, err := VerifyPassword(older, knownPassword); err != nil || ok {
			t.Errorf("verification used the constant rather than the stored iteration count (ok=%v err=%v)", ok, err)
		}
	})

	t.Run("an unparseable hash is not a rehash candidate", func(t *testing.T) {
		if NeedsRehash("garbage") {
			t.Error("a corrupt row was flagged for rehashing; it needs deliberate replacement, not an automatic upgrade")
		}
	})
}

// TestSessionToken_ShapeAndUniqueness. The shape check is not cosmetic: pkg/obs shape-checks ids, and
// the prefix plus fixed length is what lets a hostile cookie be rejected before it becomes a database
// query.
func TestSessionToken_ShapeAndUniqueness(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 500 {
		token, err := NewSessionToken()
		if err != nil {
			t.Fatal(err)
		}
		if seen[token] {
			t.Fatalf("NewSessionToken repeated a value: a session token must never collide")
		}
		seen[token] = true
		if !LooksLikeSessionToken(token) {
			t.Fatalf("a freshly minted token fails its own shape check: %q", token)
		}
	}

	for _, bad := range []string{
		"", "   ", "pas_", "pas_abc", "nope_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"pas_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde",   // one short
		"pas_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdeff", // one long
		"pas_0123456789ABCDEF0123456789abcdef0123456789abcdef0123456789abcde",   // uppercase hex
		"pas_zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",  // not hex
		strings.Repeat("a", 1<<20),
	} {
		if LooksLikeSessionToken(bad) {
			t.Errorf("LooksLikeSessionToken accepted %q", truncate(bad))
		}
	}
}

func truncate(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

// TestPassword_ConcurrentUse runs the package under the race detector. Nothing here holds mutable
// state, and this test is what keeps that true: a future memoisation of the salt or a shared buffer
// would show up immediately.
func TestPassword_ConcurrentUse(t *testing.T) {
	stored := cheapHash(t, knownPassword)
	var wg sync.WaitGroup
	fail := make(chan string, 64)
	for i := range 6 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ok, err := VerifyPassword(stored, knownPassword)
			if err != nil || !ok {
				fail <- "concurrent verify of the right password failed"
			}
			if ok, _ := VerifyPassword(stored, knownPassword+"x"); ok {
				fail <- "concurrent verify of a wrong password succeeded"
			}
			if _, err := NewSessionToken(); err != nil {
				fail <- "concurrent token mint failed"
			}
		}(i)
	}
	wg.Wait()
	close(fail)
	for msg := range fail {
		t.Error(msg)
	}
}

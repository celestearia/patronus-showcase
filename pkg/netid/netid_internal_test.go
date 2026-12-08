package netid

import (
	"net"
	"sync"
	"testing"
	"time"
)

// TestProbeTargetIsUnroutable guards the zero-egress claim, which is a ratified decision (threat model
// D4, README "there is no cloud call on any path"), not a preference.
//
// THE WHOLE SAFETY OF THIS PACKAGE RESTS ON THIS ONE CONSTANT. A UDP "connect" transmits nothing, so
// the address is never contacted — but if somebody "fixed" this to 8.8.8.8 or 1.1.1.1 to make it look
// more realistic, the dial would still send no packet while the code now names a third party in a file
// that runs on every authenticated request. TEST-NET-1 is reserved for documentation and is not
// routable anywhere, which makes the no-egress property checkable rather than argued.
func TestProbeTargetIsUnroutable(t *testing.T) {
	host, port, err := net.SplitHostPort(probeTarget)
	if err != nil {
		t.Fatalf("probeTarget %q is not host:port: %v", probeTarget, err)
	}
	if port == "" {
		t.Error("probeTarget has no port")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		t.Fatalf("probeTarget host %q is not a literal IP — a hostname here would be a DNS lookup, "+
			"which IS egress", host)
	}
	// 192.0.2.0/24, RFC 5737 TEST-NET-1.
	_, testNet1, err := net.ParseCIDR("192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if !testNet1.Contains(ip) {
		t.Errorf("probeTarget = %s, want an address in TEST-NET-1 (192.0.2.0/24): a routable address "+
			"here would put a third party on the path of every authenticated request", ip)
	}
}

// TestPrefixOf_SameNetworkSameAnswer is the semantic the whole feature rests on: two addresses on one
// network must fingerprint identically, and addresses on different networks must not.
//
// The cases use addresses that are on NO interface of the test machine, so they exercise the /24 and
// /64 fallback deterministically rather than depending on the host's configuration.
func TestPrefixOf_SameNetworkSameAnswer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		left, righ string
		wantSame   bool
	}{
		{"two hosts on one /24", "203.0.113.7", "203.0.113.200", true},
		{"the network address itself", "203.0.113.0", "203.0.113.9", true},
		{"the broadcast address", "203.0.113.255", "203.0.113.9", true},
		{"adjacent /24s", "203.0.113.7", "203.0.114.7", false},
		{"a different RFC1918 block", "192.168.1.5", "10.20.30.5", false},
		// The classic field false negative, asserted so it is a recorded property rather than a
		// surprise: two customer sites both using 192.168.1.0/24 are indistinguishable. This is why
		// netid is a convenience boundary and nothing in the trust model may rest on it.
		{"two sites on the commonest prefix are indistinguishable", "192.168.1.10", "192.168.1.10", true},
		{"two hosts in one /64", "2001:db8::1", "2001:db8::ffff", true},
		{"different /64s", "2001:db8:0:1::1", "2001:db8:0:2::1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left, righ := net.ParseIP(tc.left), net.ParseIP(tc.righ)
			if left == nil || righ == nil {
				t.Fatalf("bad test addresses %q %q", tc.left, tc.righ)
			}
			gotLeft, gotRigh := prefixOf(left), prefixOf(righ)
			if gotLeft == "" || gotRigh == "" {
				t.Fatalf("prefixOf returned an empty string (%q, %q) — an empty fingerprint reads as "+
					"\"cannot tell\" and would silently disable the feature", gotLeft, gotRigh)
			}
			if same := gotLeft == gotRigh; same != tc.wantSame {
				t.Errorf("prefixOf(%s)=%s prefixOf(%s)=%s: same=%v, want %v",
					tc.left, gotLeft, tc.righ, gotRigh, same, tc.wantSame)
			}
		})
	}
}

// TestPrefixOf_IsStableAcrossCalls. A fingerprint that varied between two calls on an unchanged machine
// would sign people out at random, and the symptom — "it logs me out sometimes" — is close to
// undiagnosable in the field. Includes an IPv4-in-IPv6 form, where a To4()/16-byte mix-up would produce
// two different strings for one address.
func TestPrefixOf_IsStableAcrossCalls(t *testing.T) {
	for _, literal := range []string{"203.0.113.7", "2001:db8::1", "::ffff:203.0.113.7"} {
		ip := net.ParseIP(literal)
		first := prefixOf(ip)
		for i := 0; i < 50; i++ {
			if got := prefixOf(net.ParseIP(literal)); got != first {
				t.Fatalf("prefixOf(%s) = %q on call %d, was %q on the first", literal, got, i, first)
			}
		}
	}
	// The two spellings of one IPv4 address must agree, or a machine would appear to move when nothing
	// but the parse path changed.
	if dotted, mapped := prefixOf(net.ParseIP("203.0.113.7")), prefixOf(net.ParseIP("::ffff:203.0.113.7")); dotted != mapped {
		t.Errorf("the same address spelled two ways fingerprints differently: %q vs %q", dotted, mapped)
	}
}

// TestFingerprint_StableAndConsistentWithCurrent. Whether a route exists is a property of the machine
// running the test, so neither outcome is asserted as correct — what is asserted is that the answer
// does not change under repetition, and that Current agrees with Fingerprint. A Current that reported
// something different from Fingerprint would store one network at login and compare another per
// request, refusing every session immediately.
func TestFingerprint_StableAndConsistentWithCurrent(t *testing.T) {
	first, known := Fingerprint()
	for i := 0; i < 20; i++ {
		got, gotKnown := Fingerprint()
		if got != first || gotKnown != known {
			t.Fatalf("Fingerprint() = (%q,%v) on call %d, was (%q,%v): an unstable fingerprint signs "+
				"people out at random", got, gotKnown, i, first, known)
		}
	}
	if known && first == "" {
		t.Error("Fingerprint reported ok with an empty value, which every caller reads as \"cannot tell\"")
	}
	if !known && first != "" {
		t.Errorf("Fingerprint reported not-ok with a value %q, which a caller might still use", first)
	}

	switch current := Current(); {
	case known && current != first:
		t.Errorf("Current() = %q but Fingerprint() = %q — login would store one and every request "+
			"would compare the other", current, first)
	case !known && current != "":
		t.Errorf("Current() = %q with no determinable network, want \"\"", current)
	}
}

// TestCurrent_IsConcurrencySafe. Current is read by every authenticated request and guards a single
// package-level cache, so it is shared mutable state on the hot path. Run under -race this is the only
// thing standing between that cache and a data race nobody would reproduce locally.
//
// It also asserts the answers AGREE. A cache that raced could hand two simultaneous requests different
// networks, which for a session that is bound to one network means intermittent, unexplainable 401s.
func TestCurrent_IsConcurrencySafe(t *testing.T) {
	// A cold cache, so the goroutines race on the fill rather than all hitting a warm value.
	cache.Lock()
	cache.at = time.Time{}
	cache.Unlock()

	const goroutines = 64
	answers := make([]string, goroutines)
	var start sync.WaitGroup
	var done sync.WaitGroup
	start.Add(1)
	for i := 0; i < goroutines; i++ {
		done.Add(1)
		go func(idx int) {
			defer done.Done()
			start.Wait()
			for j := 0; j < 20; j++ {
				answers[idx] = Current()
			}
		}(i)
	}
	start.Done()
	done.Wait()

	for i, got := range answers {
		if got != answers[0] {
			t.Fatalf("goroutine %d saw %q, goroutine 0 saw %q — a racing cache means intermittent 401s",
				i, got, answers[0])
		}
	}
}

// TestCurrent_CachesTheProbe. The cache exists so a burst of authenticated requests costs one routing
// lookup rather than one each. It is observed through the cache's own timestamp, because the syscall
// count is not visible from here: a Current() that did not consult the cache would leave `at` moving
// on every call.
func TestCurrent_CachesTheProbe(t *testing.T) {
	_ = Current() // fill

	cache.Lock()
	filledAt := cache.at
	cache.Unlock()
	if filledAt.IsZero() {
		t.Fatal("Current did not record when it probed, so the cache can never hit")
	}

	for i := 0; i < 100; i++ {
		_ = Current()
	}
	cache.Lock()
	stillAt := cache.at
	cache.Unlock()
	if !stillAt.Equal(filledAt) {
		t.Errorf("the cache was refilled during a burst (%v -> %v): every authenticated request would "+
			"pay for a routing-table lookup", filledAt, stillAt)
	}

	// Past the window it must probe again, or a machine that moved would never be noticed.
	cache.Lock()
	cache.at = time.Now().Add(-cacheFor - time.Second)
	cache.Unlock()
	_ = Current()
	cache.Lock()
	refilled := cache.at
	cache.Unlock()
	if !refilled.After(stillAt) {
		t.Error("the cache was not refilled after its window expired — a machine that changed network " +
			"would keep reporting the old one forever")
	}
}

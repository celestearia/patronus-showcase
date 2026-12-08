// Which network this machine is on.
//
// BUSINESS PURPOSE: a session is kept for as long as the machine stays on the network it signed in
// from, and ended when it is seen to have moved. An FSE working a site should not be asked to sign in
// again mid-job; a laptop that has left that site should not still be holding an open session.
//
// CRITICALITY: MEDIUM. It decides session lifetime, so a fingerprint that flapped would log people out
// mid-answer, and one that could not tell two sites apart would keep a session it should have ended.
// Both failure directions are real and both are documented below rather than papered over.
//
// INTERCONNECTIONS: pkg/api/auth_session.go reads it per request; pkg/storage stores it alongside a
// session and compares it on lookup. Nothing else should: this is the only place that does network I/O
// to answer a question about identity.
package netid

import (
	"net"
	"sync"
	"time"
)

// Fingerprint names the network this machine would reach the outside world through.
//
// HOW, AND WHY NOT THE OBVIOUS WAY. The obvious implementation — hash every address on every
// interface — flaps badly, measured on the development machine: it picks up VM and container bridges
// (bridge100 172.16.81.0/24, bridge101 192.168.148.0/24) that appear and vanish when a VM or Docker
// starts, and three IPv6 privacy addresses on one interface that rotate every few hours by default.
// Any of those changing would end a session although the machine had not moved an inch.
//
// Instead it asks the ROUTING TABLE. A UDP "connect" to an unroutable test address sends no packet but
// makes the kernel choose a source address, which is exactly "which network am I on"; that address's
// interface prefix is the answer. A DHCP renewal on the same LAN keeps the same prefix. A VM bridge
// does not affect it. Bringing up a VPN does change it, which is correct — that IS a different network.
//
// TWO LIMITS, BOTH REAL:
//
//   - FALSE NEGATIVES ARE LIKELY IN THE FIELD. 192.168.1.0/24 is the most common small-network prefix
//     there is, so two different customer sites can easily present the same one and a move between
//     them will not be detected. This is a convenience boundary, not a security boundary, and nothing
//     in the trust model may be made to rest on it.
//   - IT CANNOT ALWAYS TELL. With no route at all — an FSE in a server room with the Wi-Fi off — there
//     is no answer. It returns ok=false, and the caller treats "cannot tell" as "no change detected",
//     because being signed out because Wi-Fi blipped is the common case and the machine is physically
//     trusted either way. That is also what was asked for: the session ends when a change is DETECTED.
func Fingerprint() (string, bool) {
	conn, err := net.Dial("udp", probeTarget)
	if err != nil {
		return "", false // no route: cannot tell which network this is
	}
	defer func() { _ = conn.Close() }()

	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil || !addr.IP.IsGlobalUnicast() {
		return "", false
	}
	return prefixOf(addr.IP), true
}

// probeTarget is in TEST-NET-1 (RFC 5737), which is reserved for documentation and is never routable.
// Connecting a UDP socket to it transmits nothing; it exists only to make the kernel consult its
// routing table, so this cannot leak a packet to a customer's network.
const probeTarget = "192.0.2.1:9"

// prefixOf reduces an address to the network it sits on.
//
// The interface's own mask is preferred, because that is the real prefix and it survives a DHCP
// renewal. When the address cannot be matched to an interface — which should not happen, but a
// fingerprint that panicked or returned an empty string would be worse than a coarse one — it falls
// back to a /24 for IPv4 and a /64 for IPv6, the usual allocation sizes.
func prefixOf(ip net.IP) string {
	if interfaces, err := net.Interfaces(); err == nil {
		for _, iface := range interfaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				ipnet, ok := addr.(*net.IPNet)
				if ok && ipnet.IP.Equal(ip) {
					return (&net.IPNet{IP: ipnet.IP.Mask(ipnet.Mask), Mask: ipnet.Mask}).String()
				}
			}
		}
	}
	if v4 := ip.To4(); v4 != nil {
		return (&net.IPNet{IP: v4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}).String()
	}
	return (&net.IPNet{IP: ip.Mask(net.CIDRMask(64, 128)), Mask: net.CIDRMask(64, 128)}).String()
}

// cacheFor bounds how often the routing table is consulted.
//
// Every authenticated request asks which network this is, and although a connectionless UDP dial is
// cheap it is still two syscalls and an interface enumeration. Five seconds is short enough that a
// move is noticed effectively immediately by a person's standards and long enough that a burst of
// requests costs one lookup.
const cacheFor = 5 * time.Second

var cache struct {
	sync.Mutex
	value string
	known bool
	at    time.Time
}

// Current is Fingerprint with a short cache, for the per-request path.
//
// It returns the empty string when the network cannot be determined, which every caller must read as
// "no change detected" rather than "a different network". Collapsing both into one string is
// deliberate: a caller that had to distinguish them would eventually get it the wrong way round, and
// the wrong way round signs everybody out whenever the Wi-Fi drops.
func Current() string {
	cache.Lock()
	defer cache.Unlock()
	if time.Since(cache.at) < cacheFor {
		if !cache.known {
			return ""
		}
		return cache.value
	}
	value, known := Fingerprint()
	cache.value, cache.known, cache.at = value, known, time.Now()
	if !known {
		return ""
	}
	return value
}

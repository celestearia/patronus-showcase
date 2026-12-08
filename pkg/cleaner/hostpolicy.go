// Package cleaner — outbound host allow-listing for the remote fetchers.
//
// BUSINESS PURPOSE: Stop SSRF + bearer-token exfiltration. The remote document fetcher and the
// Salesforce client both accept a caller-supplied URL and forward an Authorization/Bearer token to
// it. Without an allow-list, a caller can point them at an internal host (169.254.169.254, an
// internal service, localhost) and steal the token or read internal responses. HostPolicy constrains
// every outbound target to https + an allow-listed domain suffix, rejecting IP literals and loopback
// unless a test explicitly opts in.
//
// CRITICALITY LEVEL: HIGH - the only guard on where credentials are sent.
//
// INTERCONNECTIONS & DEPENDENCIES:
//   - Enforced by ReadOnlySFClient.DoExecute (salesforce.go) and fetchAndCleanURL (cleaner.go).
package cleaner

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// ErrBlockedHost is returned when an outbound URL is not permitted by policy.
var ErrBlockedHost = errors.New("outbound host blocked by SSRF policy")

// HostPolicy allow-lists outbound destinations by domain suffix. AllowLoopback is a test/dev seam:
// production policies leave it false so loopback and IP literals are refused.
type HostPolicy struct {
	AllowedSuffixes []string // e.g. "salesforce.com" matches host == suffix or *.suffix
	AllowLoopback   bool     // permit http(s)://localhost / 127.0.0.1 (tests, local mocks)
}

// DefaultSalesforceHostPolicy restricts Salesforce traffic to Salesforce-owned domains.
func DefaultSalesforceHostPolicy() HostPolicy {
	return HostPolicy{AllowedSuffixes: []string{"salesforce.com", "force.com"}}
}

// DefaultRemoteDocPolicy restricts remote document intake to Microsoft 365 / SharePoint domains.
func DefaultRemoteDocPolicy() HostPolicy {
	return HostPolicy{AllowedSuffixes: []string{"sharepoint.com", "microsoft.com", "office.com", "office365.com", "1drv.ms"}}
}

// Validate returns nil only when rawURL is a permitted outbound target. It rejects non-http(s)
// schemes, IP literals (unless a loopback IP with AllowLoopback), private/link-local ranges, and any
// hostname whose registrable suffix is not in the allow-list. Note: this is a suffix allow-list, not
// active DNS-rebinding defense — an allow-listed domain that resolves to an internal IP is a residual
// risk mitigated by the narrowness of the allow-list.
func (p HostPolicy) Validate(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("%w: unparseable url", ErrBlockedHost)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: scheme %q not allowed", ErrBlockedHost, u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("%w: empty host", ErrBlockedHost)
	}

	// IP literals: only an explicit loopback in a loopback-permitting policy is allowed. Everything
	// else (private, link-local incl. the 169.254.169.254 metadata address, public IPs) is refused.
	if ip := net.ParseIP(host); ip != nil {
		if p.AllowLoopback && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("%w: ip literal %s not permitted", ErrBlockedHost, host)
	}

	// Loopback hostnames for local mocks.
	if p.AllowLoopback && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return nil
	}

	// Real hosts must be https and match an allow-listed suffix.
	if u.Scheme != "https" {
		return fmt.Errorf("%w: https required for %s", ErrBlockedHost, host)
	}
	for _, suffix := range p.AllowedSuffixes {
		s := strings.ToLower(strings.TrimPrefix(suffix, "."))
		if host == s || strings.HasSuffix(host, "."+s) {
			return nil
		}
	}
	return fmt.Errorf("%w: host %s not in allow-list", ErrBlockedHost, host)
}

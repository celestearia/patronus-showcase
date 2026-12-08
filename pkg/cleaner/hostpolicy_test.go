// Package cleaner_test — adversarial coverage for the SSRF host allow-list.
//
// CRITICALITY LEVEL: HIGH - proves credentials cannot be redirected to internal/attacker hosts.
package cleaner_test

import (
	"errors"
	"testing"

	"patronus/pkg/cleaner"
)

func TestHostPolicy_Validate_Salesforce(t *testing.T) {
	p := cleaner.DefaultSalesforceHostPolicy()
	cases := []struct {
		name    string
		url     string
		allowed bool
	}{
		{"exact salesforce.com", "https://salesforce.com/x", true},
		{"subdomain my.salesforce.com", "https://acme.my.salesforce.com/services/data", true},
		{"force.com site", "https://acme.force.com/a", true},
		{"metadata IP literal", "http://169.254.169.254/latest/meta-data/", false},
		{"loopback literal", "http://127.0.0.1:9999", false},
		{"private IP literal", "https://10.0.0.5", false},
		{"wrong public domain", "https://evil.example.com", false},
		{"lookalike suffix trick", "https://salesforce.com.evil.com", false},
		{"http not https for real host", "http://acme.my.salesforce.com", false},
		{"non-http scheme", "file:///etc/passwd", false},
		{"empty", "", false},
		{"scheme-relative garbage", "://nope", false},
	}
	for _, c := range cases {
		err := p.Validate(c.url)
		if c.allowed && err != nil {
			t.Errorf("%s: expected allowed, got %v", c.name, err)
		}
		if !c.allowed && err == nil {
			t.Errorf("%s: expected blocked, got allowed", c.name)
		}
		if !c.allowed && err != nil && !errors.Is(err, cleaner.ErrBlockedHost) {
			t.Errorf("%s: expected ErrBlockedHost, got %v", c.name, err)
		}
	}
}

func TestHostPolicy_AllowLoopbackSeam(t *testing.T) {
	p := cleaner.HostPolicy{AllowedSuffixes: []string{"salesforce.com"}, AllowLoopback: true}
	for _, u := range []string{"http://127.0.0.1:8080", "http://localhost:9000", "http://sub.localhost"} {
		if err := p.Validate(u); err != nil {
			t.Errorf("loopback %q should be allowed with AllowLoopback, got %v", u, err)
		}
	}
	// Even with AllowLoopback, a non-loopback private IP is still refused.
	if err := p.Validate("http://192.168.1.10"); err == nil {
		t.Error("private non-loopback IP must remain blocked even with AllowLoopback")
	}
}

func TestHostPolicy_RemoteDocDefaults(t *testing.T) {
	p := cleaner.DefaultRemoteDocPolicy()
	if err := p.Validate("https://contoso.sharepoint.com/sites/x/doc.docx"); err != nil {
		t.Errorf("sharepoint should be allowed, got %v", err)
	}
	if err := p.Validate("https://internal.corp.local/secret"); err == nil {
		t.Error("internal host must be blocked for remote doc intake")
	}
}

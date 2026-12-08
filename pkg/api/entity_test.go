package api

import (
	"strings"
	"testing"
)

func TestValidEntityRequest(t *testing.T) {
	cases := []struct {
		name   string
		typ    string
		ref    string
		wantOK bool
	}{
		{"case digits ok", "case", "00003398", true},
		{"case too short", "case", "12", false},
		{"case non-digit rejected", "case", "12ab", false},
		{"document doc-id ok", "document", "doc:sw3-1-upgrade-instructions", true},
		{"document with dots/underscores ok", "document", "doc:BIO_50038.rev_1", true},
		{"document empty rejected", "document", "", false},
		{"document quote rejected (filter injection)", "document", "doc:x' OR '1'='1", false},
		{"document backslash rejected", "document", "doc:x\\y", false},
		{"document slash rejected (traversal)", "document", "doc:../../etc", false},
		{"document oversize rejected", "document", "doc:" + strings.Repeat("a", 200), false},
		{"unknown type rejected", "instrument", "SN613", false},
		{"empty type rejected", "", "x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validEntityRequest(EntityDiscloseRequest{Type: tc.typ, Ref: tc.ref}); got != tc.wantOK {
				t.Fatalf("validEntityRequest(%q,%q) = %v, want %v", tc.typ, tc.ref, got, tc.wantOK)
			}
		})
	}
}

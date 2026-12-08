// Package cleaner white-box tests for validateSOQL.
//
// CRITICALITY LEVEL: MEDIUM - the guard is internal-only now (no HTTP route accepts raw SOQL), but it
// must still reject non-SELECT statements AND stop falsely rejecting legitimate SELECTs whose field
// names contain substrings like "Update" (the bug in the old substring blocklist).
package cleaner

import (
	"strings"
	"testing"
)

func TestValidateSOQL(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		wantErr bool
	}{
		{"plain select", "SELECT Id, Subject FROM Case", false},
		{"lowercase select", "select id from case", false},
		// Regression: legitimate field names containing DML-ish substrings must NOT be rejected.
		{"field named Update_Status__c", "SELECT Id, Update_Status__c FROM Case", false},
		{"where value DROP SHIP", "SELECT Id FROM Case WHERE Name = 'DROP SHIP'", false},
		{"field LastAltered__c", "SELECT LastAltered__c FROM Account", false},
		// Real rejections.
		{"update dml", "UPDATE Case SET Status = 'Closed'", true},
		{"delete dml", "DELETE FROM Case WHERE Id = '500'", true},
		{"insert dml", "INSERT INTO Case (Subject) VALUES ('x')", true},
		{"statement chaining", "SELECT Id FROM Case; DROP TABLE Case", true},
		{"empty", "", true},
		{"whitespace only", "   ", true},
		{"not a select", "DESCRIBE Case", true},
		{"select prefix without space", "SELECTED FROM Case", true},
		{"over length", "SELECT " + strings.Repeat("a", maxSOQLLength), true},
	}
	for _, c := range cases {
		err := validateSOQL(c.query)
		if c.wantErr && err == nil {
			t.Errorf("%s: expected error, got nil", c.name)
		}
		if !c.wantErr && err != nil {
			t.Errorf("%s: expected no error, got %v", c.name, err)
		}
	}
}

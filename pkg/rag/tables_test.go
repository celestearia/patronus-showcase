package rag

import "testing"

func TestParseMarkdownTable(t *testing.T) {
	text := "## Troubleshooting\n\n| Symptom | Possible causes | Remedy |\n|---|---|---|\n| No power | Fuse blown | Replace fuse |\n| No display | Cable loose | Reseat the cable |\n\nSome trailing prose."
	headers, rows, title := parseMarkdownTable(text)
	if len(headers) != 3 || headers[0] != "Symptom" || headers[2] != "Remedy" {
		t.Fatalf("headers = %v", headers)
	}
	if len(rows) != 2 || rows[0][0] != "No power" || rows[1][2] != "Reseat the cable" {
		t.Fatalf("rows = %v", rows)
	}
	if title != "Troubleshooting" {
		t.Errorf("title = %q, want Troubleshooting", title)
	}

	// A "Table N: X" caption is stripped to X.
	_, _, capt := parseMarkdownTable("### Table 3: Default Settings\n| Setting | Value |\n|---|---|\n| NTP | On |")
	if capt != "Default Settings" {
		t.Errorf("caption = %q, want Default Settings", capt)
	}

	// Degenerate inputs -> no table.
	for _, bad := range []string{
		"",
		"just prose with no pipes",
		"| a | b |\n| c | d |",       // pipes but NO separator row -> not a table
		"one | pipe only\nnext line", // single pipe per line
	} {
		if h, _, _ := parseMarkdownTable(bad); h != nil {
			t.Errorf("parseMarkdownTable(%q) should be nil, got %v", bad, h)
		}
	}
}

func TestIsBoilerplateTable(t *testing.T) {
	boiler := [][]string{
		{"CR No.", "Revision", "Description of Change", "Release Date"}, // revision history
		{"Timestamp", "Event ID", "Event Type", "Severity"},             // event log
		{"0", "1", "2", "3"},                                              // numeric-only (mis-parsed)
		{"Approvals (Signature & Date):", "Col 2"},                        // SOP approval/sign-off block
		{"Col 1", "Col 2", "Col 3"},                                       // all cleaner-placeholder columns
		{"Column 1", "Column 2"},                                          // "Column N" variant
		{"Company or Institute Name:", "Click or tap here to enter text"}, // empty Word form template
	}
	for _, h := range boiler {
		if !isBoilerplateTable(h) {
			t.Errorf("expected boilerplate: %v", h)
		}
	}
	useful := [][]string{
		{"Symptom", "Possible causes", "Remedy"},
		{"Setting", "Default Aspen", "Default Spruce", "Default Ginkgo"},
		{"Message", "Indication", "What to do"},
		{"Reagent", "Vendor"},      // materials list is real reference data
		{"Reagent", "Col 2"},       // one real header => not all-degenerate, keep
		{"Collector", "Flow rate"}, // "Col"-prefixed word that is NOT the generic placeholder
	}
	for _, h := range useful {
		if isBoilerplateTable(h) {
			t.Errorf("expected NOT boilerplate: %v", h)
		}
	}
}

func TestExtractGroundedTable(t *testing.T) {
	// store == nil -> the hit-scan fallback. Hits have no DocID, so no top-doc restriction applies and the scan
	// skips the figure + the revision-history boilerplate and returns the first USEFUL table.
	hits := []Hit{
		{Source: "document.figure", Text: "| Symptom | X |\n|---|---|\n| a | b |", Title: "Figure doc"},                                                              // figures skipped
		{Source: "document", Text: "| CR No. | Revision | Description of Change | Release Date |\n|---|---|---|---|\n| 1 | A | init | 2020 |", Title: "Rev doc"},     // boilerplate skipped
		{Source: "document", Text: "## Troubleshooting\n\n| Symptom | Cause | Remedy |\n|---|---|---|\n| No power | Fuse | Replace |", Title: "GT Operation Manual"}, // first USEFUL -> returned
	}
	tbl := extractGroundedTable(nil, hits)
	if tbl == nil {
		t.Fatal("want the troubleshooting table, got nil")
	}
	if tbl.Source != "GT Operation Manual" || len(tbl.Headers) != 3 || tbl.Headers[0] != "Symptom" || tbl.Title != "Troubleshooting" {
		t.Fatalf("extracted = %+v", tbl)
	}

	// No useful table anywhere -> nil (a plain-prose answer shows no table). Also nil for no hits.
	if got := extractGroundedTable(nil, []Hit{{Source: "document", Text: "just a prose chunk with numbers 3x10^7"}}); got != nil {
		t.Errorf("want nil, got %+v", got)
	}
	if got := extractGroundedTable(nil, nil); got != nil {
		t.Errorf("want nil for no hits, got %+v", got)
	}

	// Top-doc rule: the top hit's doc (docA) has NO useful table in its retrieved chunk, but a lower-ranked hit
	// (docB) does. We must NOT surface docB's table — the canvas is scoped to the answer's primary document.
	topDocNoTable := []Hit{
		{Source: "document", DocID: "docA", Text: "prose only, no table here", Title: "Primary Doc"},
		{Source: "document", DocID: "docB", Text: "| Symptom | Cause |\n|---|---|\n| x | y |", Title: "Other Doc"},
	}
	if got := extractGroundedTable(nil, topDocNoTable); got != nil {
		t.Errorf("cross-doc leak: want nil (docA has no table), got %+v from %q", got, got.Source)
	}
}

// TestExtractGroundedTableStore exercises the production path: the top doc's table lives in a chunk that did not
// retrieve, and is preceded in its chunk by an approval block (the same-chunk multi-table bug).
func TestExtractGroundedTableStore(t *testing.T) {
	store := &Store{Rows: []Hit{
		// docA: the retrieved chunk is prose; a LATER chunk holds [approval block || reagents] in one text.
		{Source: "document", DocID: "docA", Title: "BIO Production of mRNA", Text: "Step 1: thaw the reagents and prepare the bench."},
		{Source: "document.figure", DocID: "docA", Title: "BIO Production of mRNA", Text: "| Reagent | Vendor |\n|---|---|\n| figure table | ignore |"}, // figures skipped even if they parse
		{Source: "document", DocID: "docA", Title: "BIO Production of mRNA",
			Text: "### Table 1\n| Approvals (Signature & Date): | Col 2 |\n|---|---|\n| QA | 2024 |\n\n### Table 3\n| Reagent | Vendor |\n|---|---|\n| T7 polymerase | NEB |\n| mRNA cap | TriLink |"},
		// docB has a useful table too, but a docA query must never reach it.
		{Source: "document", DocID: "docB", Title: "Other", Text: "| Symptom | Cause |\n|---|---|\n| x | y |"},
	}}
	hits := []Hit{{Source: "document", DocID: "docA", Title: "BIO Production of mRNA", Text: "Step 1: thaw the reagents and prepare the bench."}}
	tbl := extractGroundedTable(store, hits)
	if tbl == nil {
		t.Fatal("want the reagents table from docA, got nil")
	}
	if tbl.Headers[0] != "Reagent" || tbl.Title != "Table 3" || tbl.Source != "BIO Production of mRNA" || len(tbl.Rows) != 2 {
		t.Fatalf("want docA reagents table (skipping the approval block in the SAME chunk), got %+v", tbl)
	}
	// Unknown / empty doc -> nil.
	if got := store.FirstUsefulTableForDoc("nope"); got != nil {
		t.Errorf("want nil for unknown doc, got %+v", got)
	}
	if got := store.FirstUsefulTableForDoc(""); got != nil {
		t.Errorf("want nil for empty docID, got %+v", got)
	}
}

func TestParseMarkdownTables(t *testing.T) {
	// Two tables in one text, back to back with a heading each — both must be returned, in order, intact.
	text := "### Table 1\n| Approvals | Col 2 |\n|---|---|\n| QA | 2024 |\n\n### Table 3\n| Reagent | Vendor |\n|---|---|\n| T7 | NEB |\n| cap | TriLink |"
	tables := parseMarkdownTables(text)
	if len(tables) != 2 {
		t.Fatalf("want 2 tables, got %d: %+v", len(tables), tables)
	}
	if tables[0].Headers[0] != "Approvals" || tables[0].Title != "Table 1" || len(tables[0].Rows) != 1 {
		t.Errorf("table 0 = %+v", tables[0])
	}
	if tables[1].Headers[0] != "Reagent" || tables[1].Title != "Table 3" || len(tables[1].Rows) != 2 {
		t.Errorf("table 1 = %+v (resume logic must not merge/skip rows)", tables[1])
	}
	if got := parseMarkdownTables("no tables, just prose"); got != nil {
		t.Errorf("want nil, got %+v", got)
	}
}

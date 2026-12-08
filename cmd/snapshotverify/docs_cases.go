// The docs+cases profile: domain invariants, kept OUT of pkg/ on purpose.
//
// BUSINESS PURPOSE: these are facts about one corpus — that it carries Salesforce cases, a populated
// structured-table container, and the instrument/part taxonomy mirror. They are exactly the assertions
// that would fail a corpus from another domain, so they live beside the command (and will travel with the
// domain pack) rather than inside the engine. Each check and its wording is PORTED from the inline Python
// that `make snapshot-verify` used to run, so the gate's verdicts do not change.
// CRITICALITY: HIGH. DEPENDS ON: cmd/tables (--sync, --sync-taxonomy) having run after an export.
package main

import (
	"database/sql"
	"fmt"
)

// checkDocsCases applies the nine domain invariants and returns the summary lines the old gate printed.
func checkDocsCases(db *sql.DB) (problems, summary []string) {
	sources := sourceCounts(db)
	if sources["salesforce.case"] == 0 {
		problems = append(problems, "salesforce.case chunks = 0 (expected >0; cmd/ingest alone destroys these)")
	}
	if sources["document"] == 0 {
		problems = append(problems, "document chunks = 0")
	}

	// The table container and the taxonomy mirror are added AFTER the export by cmd/tables, so a missing
	// table means a step was skipped — report that instead of crashing, which is what the Python did.
	tables, tablesOK := scalar(db, `SELECT COUNT(*) FROM doc_tables`)
	rows, rowsOK := scalar(db, `SELECT COUNT(*) FROM doc_table_rows`)
	switch {
	case !tablesOK || !rowsOK:
		problems = append(problems, "the doc_tables container is missing entirely (expected >0; "+
			"export-snapshot leaves it empty, so run: make tables)")
	default:
		if tables == 0 {
			problems = append(problems, "doc_tables = 0 (expected >0; export-snapshot alone leaves this empty)")
		}
		if rows == 0 {
			problems = append(problems, "doc_table_rows = 0")
		}
	}
	summary = append(summary, fmt.Sprintf("  tables: %d / rows: %d", tables, rows))

	taxonomyProblems, taxonomySummary := checkTaxonomyMirror(db)
	return append(problems, taxonomyProblems...), append(summary, taxonomySummary...)
}

// checkTaxonomyMirror verifies the derived instrument/part mirror: present, non-empty, internally
// consistent, and pointing only at images this corpus actually holds.
func checkTaxonomyMirror(db *sql.DB) (problems, summary []string) {
	present, _ := scalar(db, `SELECT COUNT(*) FROM sqlite_master WHERE type='table'
		AND name IN ('parts','part_figures','instruments')`)
	if present != 3 {
		return []string{"taxonomy mirror missing (run: make taxonomy)"},
			[]string{"  taxonomy: 0 parts / 0 figures"}
	}
	parts, _ := scalar(db, `SELECT COUNT(*) FROM parts`)
	figures, _ := scalar(db, `SELECT COUNT(*) FROM part_figures`)
	summary = append(summary, fmt.Sprintf("  taxonomy: %d parts / %d figures", parts, figures))
	if parts == 0 || figures == 0 {
		return append(problems, fmt.Sprintf("taxonomy mirror is empty: %d parts, %d figures", parts, figures)), summary
	}
	if orphans, _ := scalar(db, `SELECT COUNT(*) FROM part_figures f
		LEFT JOIN parts p ON p.id = f.part_id WHERE p.id IS NULL`); orphans > 0 {
		problems = append(problems, fmt.Sprintf("%d part_figures rows name a part that does not exist", orphans))
	}
	if ungeneric, _ := scalar(db, `SELECT COUNT(*) FROM parts p WHERE NOT EXISTS (
		SELECT 1 FROM part_figures f WHERE f.part_id = p.id AND f.instrument_id = '')`); ungeneric > 0 {
		problems = append(problems, fmt.Sprintf(
			"%d parts have no generic figure, so an unscoped question shows nothing", ungeneric))
	}
	if ghosts, _ := scalar(db, `SELECT COUNT(*) FROM part_figures f WHERE NOT EXISTS (
		SELECT 1 FROM chunks c WHERE c.image = f.image)`); ghosts > 0 {
		problems = append(problems, fmt.Sprintf(
			"%d taxonomy figures name an image that is NOT in this corpus (the Canvas would open on nothing)", ghosts))
	}
	return problems, summary
}

// scalar runs a single-value query. ok=false means the query could not run at all — almost always a
// missing table, which callers report as a skipped build step rather than treating 0 as a real count.
func scalar(db *sql.DB, query string, args ...any) (value int, ok bool) {
	if err := db.QueryRow(query, args...).Scan(&value); err != nil {
		return 0, false
	}
	return value, true
}

// sourceCounts returns chunk counts per source label, empty when the table cannot be read.
func sourceCounts(db *sql.DB) map[string]int {
	counts := map[string]int{}
	rows, err := db.Query(`SELECT source, COUNT(*) FROM chunks GROUP BY source`)
	if err != nil {
		return counts
	}
	defer rows.Close()
	for rows.Next() {
		var source string
		var count int
		if err := rows.Scan(&source, &count); err != nil {
			return counts
		}
		counts[source] = count
	}
	return counts
}

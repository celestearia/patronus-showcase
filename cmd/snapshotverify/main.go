// cmd/snapshotverify — assert the invariants a bad corpus refresh would break.
//
//	snapshotverify --db data/patronus_corpus.db [--embed-model <model>] [--profile universal|docs-cases]
//
// BUSINESS PURPOSE: replace the 25-line inline Python that `make snapshot-verify` used to run. That
// version duplicated part of the loader's checks, omitted the rest, and crashed with a raw traceback when
// pointed at a corpus that merely lacked an optional table (measured on the email snapshot). This calls
// rag.VerifySnapshot — the SAME function the gateway's loader and the Admin registry use — so the gate
// cannot bless a snapshot the gateway will refuse.
//
// PROFILES. The universal invariants live in pkg/rag and hold for any corpus. The domain-specific ones
// live HERE, as a named profile, deliberately NOT in pkg/: they are facts about a docs+cases
// corpus (a Salesforce case count, the instrument/part taxonomy mirror), so they must travel with the
// domain pack rather than being compiled into the engine. A corpus from another domain runs
// --profile universal and is held only to what is actually universal.
//
// CRITICALITY: HIGH — the last gate before a corpus starts answering questions.
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"patronus/pkg/config"
	"patronus/pkg/rag"

	_ "modernc.org/sqlite"
)

// profile adds domain-specific invariants on top of the universal ones, plus the summary lines that make
// a passing run informative rather than silent.
type profile struct {
	describe string
	check    func(*sql.DB) (problems, summary []string)
}

func profiles() map[string]profile {
	return map[string]profile{
		"universal":  {describe: "schema, embedder and row integrity only — any domain", check: nil},
		"docs-cases": {describe: "a docs+cases corpus: cases, table container, part taxonomy", check: checkDocsCases},
	}
}

func main() {
	fs := flag.NewFlagSet("snapshotverify", flag.ExitOnError)
	db := fs.String("db", "data/patronus_corpus.db", "SQLite snapshot to verify")
	embedModel := fs.String("embed-model", config.StringFromEnv("EMBED_MODEL", ""),
		"embedder the snapshot must be stamped with (empty skips the check)")
	profileName := fs.String("profile", "docs-cases", "invariant profile: "+strings.Join(profileNames(), " | "))
	_ = fs.Parse(os.Args[1:])

	selected, known := profiles()[*profileName]
	if !known {
		// A misspelled profile that silently verified nothing would be worse than having no gate, so this
		// is a hard error rather than a fallback to universal.
		fmt.Fprintf(os.Stderr, "error: unknown profile %q; known profiles: %s\n", *profileName, strings.Join(profileNames(), ", "))
		os.Exit(2)
	}

	report, err := rag.VerifySnapshot(*db, *embedModel)
	if err != nil {
		fmt.Fprintln(os.Stderr, "REFRESH INVARIANT BROKEN:\n  - "+err.Error())
		os.Exit(1)
	}
	problems := report.Problems
	summary := []string{"  chunks: " + sourceSummary(report)}
	// Never let a pass overclaim. With no expected embedder this gate is WEAKER than the gateway's loader,
	// so it could bless a snapshot the gateway then refuses at boot — the exact disagreement this command
	// exists to prevent. Say so rather than printing a bare "invariants OK".
	summary = append(summary, embedderSummaryLine(*embedModel, report))

	if selected.check != nil {
		handle, openErr := rag.OpenSnapshotReadOnly(*db)
		if openErr != nil {
			fmt.Fprintln(os.Stderr, "REFRESH INVARIANT BROKEN:\n  - "+openErr.Error())
			os.Exit(1)
		}
		defer handle.Close()
		domainProblems, domainSummary := selected.check(handle)
		problems = append(problems, domainProblems...)
		summary = append(summary, domainSummary...)
	}

	fmt.Printf("  profile: %s (%s)\n", *profileName, selected.describe)
	for _, line := range summary {
		fmt.Println(line)
	}
	if len(problems) > 0 {
		fmt.Fprintln(os.Stderr, "REFRESH INVARIANT BROKEN:\n  - "+strings.Join(problems, "\n  - "))
		os.Exit(1)
	}
	fmt.Println("  invariants OK")
}

// embedderSummaryLine reports what the embedder check actually did. Pure, so the no-overclaim property is
// testable: with no expected model this gate is WEAKER than the gateway's loader and must say so, or a
// bare "invariants OK" would imply a check that never ran.
func embedderSummaryLine(expectedModel string, report rag.SnapshotReport) string {
	if strings.TrimSpace(expectedModel) == "" {
		return "  embedder: NOT CHECKED (no --embed-model / EMBED_MODEL) — " +
			"the gateway checks it at boot, so this run is weaker than the gateway"
	}
	return fmt.Sprintf("  embedder: %s", report.EmbeddingModel)
}

func profileNames() []string {
	names := make([]string, 0, len(profiles()))
	for name := range profiles() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sourceSummary(report rag.SnapshotReport) string {
	parts := make([]string, 0, len(report.SourceCounts))
	for _, source := range report.Sources() {
		count := report.SourceCounts[source]
		// chunks/docs, not a bare number: "salesforce.case=315" was read as 315 cases for a corpus holding 128.
		parts = append(parts, fmt.Sprintf("%s=%d chunks/%d docs", source, count.Chunks, count.Docs))
	}
	if len(parts) == 0 {
		return "(none)"
	}
	return strings.Join(parts, ", ")
}

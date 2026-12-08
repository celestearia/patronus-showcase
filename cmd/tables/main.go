// tables — inspect and repair the corpus's structured-table container.
//
// BUSINESS PURPOSE: an FSE looks a table up by a VALUE ("what is alert code 4060?"). `--lookup` answers
// that against doc_tables, returning the matching ROW with enough provenance to cite it. `--sync` rebuilds
// the container from the cleaned sidecars without a full re-ingest — the recovery path after a snapshot
// was exported by a writer that did not populate it (notably the Python exporter). `--sync-taxonomy`
// refreshes the instrument/part MIRROR from pkg/taxonomy, which exists so curation can join hardware
// against the corpus in SQL; nothing at runtime reads it, and a fresh snapshot simply has none until this
// runs.
//
// This is NOT the primary producer. Extraction runs inside pkg/ingest.IngestDocuments so that a plain
// `go run ./cmd/ingest` can never ship an empty container; this tool exists for query and repair.
//
// CRITICALITY: LOW (offline CLI). DEPENDENCIES: pkg/ingest, modernc.org/sqlite.
package main

import (
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"patronus/pkg/ingest"
	"patronus/pkg/taxonomy"

	_ "modernc.org/sqlite"
)

func main() {
	dbPath := flag.String("db", "data/patronus_corpus.db", "corpus snapshot")
	lookup := flag.String("lookup", "", "find table rows matching every term (e.g. \"4060\")")
	sync := flag.String("sync", "", "rebuild the container from the cleaned .md/.json sidecars in this dir")
	syncTax := flag.Bool("sync-taxonomy", false, "refresh the derived instrument/part mirror from pkg/taxonomy")
	docID := flag.String("doc", "", "restrict to one doc_id")
	quality := flag.String("quality", "", "restrict to a quality class (default: ALL classes)")
	kind := flag.String("kind", "", "restrict to a source_kind (vision_image|vision_page|docx|xlsx)")
	limit := flag.Int("limit", 50, "max rows to return")
	asJSON := flag.Bool("json", false, "emit JSON")
	stats := flag.Bool("stats", false, "summarise the container and exit")
	flag.Parse()

	if *lookup == "" && *sync == "" && !*stats && !*syncTax {
		fmt.Fprintln(os.Stderr,
			"usage: tables --lookup <terms> | --sync <cleaned-dir> | --sync-taxonomy | --stats")
		os.Exit(2)
	}

	db, err := sql.Open("sqlite", "file:"+*dbPath)
	if err != nil {
		fail("open %s: %v", *dbPath, err)
	}
	defer db.Close()

	switch {
	case *syncTax:
		runSyncTaxonomy(db)
	case *sync != "":
		runSync(db, *sync)
	case *stats:
		runStats(db)
	default:
		runLookup(db, *lookup, *docID, *quality, *kind, *limit, *asJSON)
	}
}

// runSync re-extracts every cleaned document's tables and replaces them, reporting what actually changed
// rather than a bare success — an unchanged corpus must be visibly unchanged.
func runSync(db *sql.DB, dir string) {
	if err := ingest.EnsureTableSchema(db); err != nil {
		fail("creating the table container: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		fail("scanning %s: %v", dir, err)
	}
	slices.Sort(files)
	if len(files) == 0 {
		fail("no .md files in %s", dir)
	}
	var total ingest.TableSyncStats
	for _, path := range files {
		md, err := os.ReadFile(path)
		if err != nil {
			fail("reading %s: %v", path, err)
		}
		doc := ingest.NormalizeDocument(string(md), path, true)
		tables := ingest.DocTables(path, doc, docKind(path))
		// Replace even when the document now has NO tables. Skipping the call here used to leave the
		// container claiming rows for a table that had been removed from the source — a lookup would
		// cite a table that no longer exists, which is worse than returning nothing. ReplaceDocument-
		// Tables deletes the doc's rows and reports them as Deleted, so the ghost is both cleared and
		// counted.
		st, err := ingest.ReplaceDocumentTables(db, doc.ID, tables)
		if err != nil {
			fail("replacing tables for %s: %v", doc.ID, err)
		}
		if len(tables) == 0 && st.Deleted == 0 {
			continue // never had tables, still has none — nothing to report
		}
		total.Docs += st.Docs
		total.Tables += st.Tables
		total.Rows += st.Rows
		total.New += st.New
		total.Changed += st.Changed
		total.Unchanged += st.Unchanged
		total.Deleted += st.Deleted
	}
	fmt.Printf("synced %d documents: %d tables (%d rows) — %d new, %d changed, %d unchanged, %d removed\n",
		total.Docs, total.Tables, total.Rows, total.New, total.Changed, total.Unchanged, total.Deleted)
}

// runSyncTaxonomy replaces the derived mirror. It reports the row counts rather than a bare success,
// because the one thing that can go wrong here is silently mirroring an empty or truncated taxonomy.
func runSyncTaxonomy(db *sql.DB) {
	st, err := ingest.SyncTaxonomy(db, taxonomy.Default)
	if err != nil {
		fail("syncing the taxonomy mirror: %v", err)
	}
	fmt.Printf("taxonomy mirror: %d families, %d instruments, %d parts, %d figures, %d instrument links "+
		"(%d parts have an instrument-specific figure; the rest resolve to their generic one)\n",
		st.Families, st.Instruments, st.Parts, st.Figures, st.Links, st.Scoped)
}

func docKind(mdPath string) string {
	if strings.Contains(strings.ToLower(filepath.Base(mdPath)), ".xlsx") {
		return ingest.SourceXlsx
	}
	return ingest.SourceDocx
}

func runStats(db *sql.DB) {
	rows, err := db.Query(`SELECT source_kind, quality, COUNT(*), SUM(n_rows) FROM doc_tables
		GROUP BY source_kind, quality ORDER BY source_kind, quality`)
	if err != nil {
		fail("reading the container (has it been built? run 'make tables'): %v", err)
	}
	defer rows.Close()
	fmt.Printf("%-14s %-18s %8s %10s\n", "source_kind", "quality", "tables", "rows")
	fmt.Println(strings.Repeat("-", 54))
	var tTables, tRows int
	for rows.Next() {
		var kind, q string
		var n, r sql.NullInt64
		if err := rows.Scan(&kind, &q, &n, &r); err != nil {
			fail("scan: %v", err)
		}
		fmt.Printf("%-14s %-18s %8d %10d\n", kind, q, n.Int64, r.Int64)
		tTables += int(n.Int64)
		tRows += int(r.Int64)
	}
	fmt.Println(strings.Repeat("-", 54))
	fmt.Printf("%-14s %-18s %8d %10d\n", "TOTAL", "", tTables, tRows)
}

func runLookup(db *sql.DB, query, docID, quality, kind string, limit int, asJSON bool) {
	hits, err := ingest.LookupRows(db, query, docID, quality, kind, limit)
	if err != nil {
		fail("%v", err)
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(hits); err != nil {
			fail("encoding: %v", err)
		}
		return
	}
	if len(hits) == 0 {
		fmt.Printf("no table row matches %q\n", query)
		return
	}
	for _, h := range hits {
		where := h.Title
		if h.Page != "" {
			where += ", page " + h.Page
		}
		fmt.Printf("\n%s  [%s/%s]\n", where, h.SourceKind, h.Quality)
		if h.Heading != "" {
			fmt.Printf("  %s\n", h.Heading)
		}
		for i, cell := range h.Cells {
			name := fmt.Sprintf("col%d", i+1)
			if i < len(h.Header) && strings.TrimSpace(h.Header[i]) != "" {
				name = h.Header[i]
			}
			fmt.Printf("    %-16s %s\n", name+":", cell)
		}
	}
	fmt.Printf("\n%d row(s)\n", len(hits))
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}

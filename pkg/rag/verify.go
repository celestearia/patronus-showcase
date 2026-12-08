// Snapshot verification — the ONE definition of "is this corpus loadable", shared by every caller.
//
// BUSINESS PURPOSE: three things need to agree on whether a snapshot is usable — the Makefile refresh
// gate, the boot loader, and (later) the Admin corpus registry's validate action. Before this, the gate
// was 25 lines of inline Python in the Makefile that duplicated some of the loader's checks, omitted
// others, and crashed with a raw traceback when pointed at a corpus that merely lacked an optional
// table. One implementation means the gate cannot bless a snapshot the gateway will refuse, or vice versa.
//
// The checks here are UNIVERSAL: they hold for any corpus built by the pipeline, whatever domain it
// holds. Domain-specific invariants (a Salesforce case count, the instrument/part taxonomy mirror) are
// deliberately NOT here — they live in cmd/snapshotverify as a named profile, so they travel with the
// domain pack rather than being compiled into the engine.
//
// CRITICALITY: HIGH — this is the gate that stands between a broken refresh and a corpus that answers
// wrongly. DEPENDS ON: the snapshot schema written by services/ingest/.../export_snapshot.py.
package rag

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// SnapshotReport describes a snapshot: what it says about itself, and every invariant it violates.
// Problems are COLLECTED rather than returned one at a time, because an operator fixing a bad refresh
// wants the whole list, not whichever check happened to run first.
type SnapshotReport struct {
	Path           string
	SchemaVersion  int
	EmbeddingModel string // as recorded in meta; "" when the snapshot records none
	Dim            int
	MetaRowCount   int // meta.row_count, i.e. what the exporter CLAIMS
	Chunks         int // the actual COUNT(*), i.e. what is THERE
	SourceCounts   map[string]SourceCount
	Problems       []string
}

// SourceCount is how much of a corpus one source label contributed: the chunk count, and the number of
// DOCUMENTS those chunks came from.
//
// BOTH, because they differ by a factor of two to three and the one an operator means is almost never the
// one this used to report. Measured on the shipped corpus: salesforce.case is 315 chunks drawn from 128
// cases, document is 2,875 chunks from 294 documents, document.figure 3,066 from 190. The Admin panel printed
// the chunk count under the bare label "salesforce.case" and it was read, correctly for what it looked like,
// as "315 cases". A single number here cannot be labelled well enough to fix that; two numbers can.
type SourceCount struct {
	Chunks int
	// Docs is COUNT(DISTINCT doc_id) for the label. For document.figure it is the number of documents the
	// figures came from, not the number of figures — that is Chunks.
	Docs int
}

// OK reports whether every universal invariant held.
func (r SnapshotReport) OK() bool { return len(r.Problems) == 0 }

// Sources returns the source labels in stable order, so printed output does not churn between runs.
func (r SnapshotReport) Sources() []string {
	names := make([]string, 0, len(r.SourceCounts))
	for name := range r.SourceCounts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// OpenSnapshotReadOnly opens a snapshot file for inspection without loading any vectors into memory.
// It stats the path first so "missing" and "is a directory" are named plainly rather than surfacing as
// SQLite's generic "unable to open database file".
func OpenSnapshotReadOnly(path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("no snapshot path given")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("snapshot %s is not a regular file (mode %s)", path, info.Mode())
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", path, err)
	}
	return db, nil
}

// countSources fills report.SourceCounts with per-label chunk and document counts.
//
// THE DOCUMENT COUNT DEGRADES, IT DOES NOT FAIL. It needs a doc_id column, which every snapshot the exporter
// writes has — but a corpus that lacks one still grounds answers perfectly well, and the first version of this
// turned the missing column into an invariant violation that marked the corpus UNAVAILABLE. A per-source
// breakdown is a reporting nicety; taking a working corpus out of service for it is not a trade worth making.
// So the two-column query is attempted, and on any error the chunk-only form runs instead, leaving Docs at 0
// to mean "not measured" — which is why the surface shows a document count only when it has one.
func countSources(db *sql.DB, report *SnapshotReport) {
	const withDocs = `SELECT source, COUNT(*), COUNT(DISTINCT doc_id) FROM chunks GROUP BY source`
	const chunksOnly = `SELECT source, COUNT(*) FROM chunks GROUP BY source`

	if rows, err := db.Query(withDocs); err == nil {
		defer rows.Close()
		ok := true
		counts := map[string]SourceCount{}
		for rows.Next() {
			var source string
			var chunks, docs int
			if err := rows.Scan(&source, &chunks, &docs); err != nil {
				ok = false
				break
			}
			counts[source] = SourceCount{Chunks: chunks, Docs: docs}
		}
		if ok && rows.Err() == nil {
			for source, count := range counts {
				report.SourceCounts[source] = count
			}
			return
		}
	}

	rows, err := db.Query(chunksOnly)
	if err != nil {
		report.Problems = append(report.Problems, fmt.Sprintf("counting sources: %v", err))
		return
	}
	defer rows.Close()
	for rows.Next() {
		var source string
		var chunks int
		if err := rows.Scan(&source, &chunks); err != nil {
			report.Problems = append(report.Problems, fmt.Sprintf("counting sources: %v", err))
			return
		}
		// Docs stays 0: not measured, which is a different fact from "zero documents".
		report.SourceCounts[source] = SourceCount{Chunks: chunks}
	}
}

// VerifySnapshot checks every UNIVERSAL invariant and returns a report.
//
// An error means the snapshot could not be inspected at all (missing, not a file, not SQLite, no meta or
// chunks table, or a schema version this build does not understand) — further checks would be reading a
// layout we do not know. A violated invariant is a Problem on the report instead, so one run lists them all.
// expectedModel is compared case-insensitively, as the loader does; pass "" to skip that check.
func VerifySnapshot(path, expectedModel string) (SnapshotReport, error) {
	report := SnapshotReport{Path: path, SourceCounts: map[string]SourceCount{}}
	db, err := OpenSnapshotReadOnly(path)
	if err != nil {
		return report, err
	}
	defer db.Close()

	if err := db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).
		Scan(&report.SchemaVersion); err != nil {
		return report, fmt.Errorf("snapshot %s: reading meta.schema_version: %w", path, err)
	}
	if report.SchemaVersion != SnapshotSchemaVersion {
		return report, fmt.Errorf("snapshot %s: schema_version %d != supported %d",
			path, report.SchemaVersion, SnapshotSchemaVersion)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM chunks`).Scan(&report.Chunks); err != nil {
		return report, fmt.Errorf("snapshot %s: reading the chunks table: %w", path, err)
	}

	readOptionalMeta(db, &report)
	verifyEmbeddingModel(&report, expectedModel)
	verifyChunkIntegrity(db, &report)
	return report, nil
}

// readOptionalMeta fills in the meta values whose ABSENCE is itself a reportable problem rather than a
// reason to stop inspecting.
func readOptionalMeta(db *sql.DB, report *SnapshotReport) {
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'embedding_model'`).Scan(&report.EmbeddingModel); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		report.Problems = append(report.Problems, fmt.Sprintf("reading meta.embedding_model: %v", err))
	}
	if err := db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'dim'`).Scan(&report.Dim); err != nil {
		report.Problems = append(report.Problems, fmt.Sprintf("meta.dim is missing or unreadable: %v", err))
	} else if report.Dim <= 0 {
		report.Problems = append(report.Problems, fmt.Sprintf("meta.dim is %d, which cannot be a vector width", report.Dim))
	}
	if err := db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'row_count'`).Scan(&report.MetaRowCount); err != nil {
		report.Problems = append(report.Problems, fmt.Sprintf("meta.row_count is missing or unreadable: %v", err))
	} else if report.MetaRowCount != report.Chunks {
		// The exporter writes row_count from the rows it believed it wrote. A disagreement means the file
		// was truncated, or written by something other than the exporter.
		report.Problems = append(report.Problems, fmt.Sprintf(
			"meta.row_count says %d but the chunks table holds %d — the snapshot is not what its exporter claims",
			report.MetaRowCount, report.Chunks))
	}
}

// verifyEmbeddingModel applies the same rule as the loader: an unstamped snapshot is refused rather than
// assumed, because the candidate embedders share a dimension and no row records which produced it.
func verifyEmbeddingModel(report *SnapshotReport, expectedModel string) {
	if strings.TrimSpace(expectedModel) == "" {
		return
	}
	if report.EmbeddingModel == "" {
		report.Problems = append(report.Problems, fmt.Sprintf(
			"the snapshot records no embedding model, so it cannot be confirmed to match %q; re-export it "+
				"with --embed-model (a guess is undetectable: the candidates share a dimension)", expectedModel))
		return
	}
	if !strings.EqualFold(report.EmbeddingModel, expectedModel) {
		report.Problems = append(report.Problems, fmt.Sprintf(
			"embedded with %q but %q is configured — searching one latent space with another's query vectors "+
				"degrades retrieval silently", report.EmbeddingModel, expectedModel))
	}
}

// verifyChunkIntegrity runs the row-level invariants as aggregate SQL — one pass each, with no vector
// ever crossing into Go memory, so this stays cheap enough for an interactive Admin "validate" click on a
// corpus of tens of thousands of rows.
func verifyChunkIntegrity(db *sql.DB, report *SnapshotReport) {
	if report.Chunks == 0 {
		report.Problems = append(report.Problems, "the chunks table is empty, so this corpus can ground nothing")
		return
	}
	countSources(db, report)
	// NOTE: no check for a particular source label. "document" is the generic ingest label, but the
	// shipped email corpus uses "outlook.email" exclusively — measured — so requiring any specific source
	// here would fail a perfectly good production corpus. Source vocabulary is a domain concern.
	for _, check := range []struct{ problem, query string }{
		{"%d chunk(s) have an empty id, so they can never be cited",
			`SELECT COUNT(*) FROM chunks WHERE id IS NULL OR TRIM(id) = ''`},
		{"%d chunk(s) have empty text, so they occupy a retrieval slot while grounding nothing",
			`SELECT COUNT(*) FROM chunks WHERE text IS NULL OR TRIM(text) = ''`},
		{"%d chunk(s) have no vector and are unreachable by dense retrieval",
			`SELECT COUNT(*) FROM chunks WHERE vector IS NULL`},
		{"%d chunk(s) have a vector whose byte length is not dim*4 — a truncated or ragged export",
			`SELECT COUNT(*) FROM chunks WHERE vector IS NOT NULL AND LENGTH(vector) != dim * 4`},
	} {
		var count int
		if err := db.QueryRow(check.query).Scan(&count); err != nil {
			report.Problems = append(report.Problems, fmt.Sprintf("running an integrity check: %v", err))
			continue
		}
		if count > 0 {
			report.Problems = append(report.Problems, fmt.Sprintf(check.problem, count))
		}
	}
	var distinctDims int
	if err := db.QueryRow(`SELECT COUNT(DISTINCT dim) FROM chunks`).Scan(&distinctDims); err == nil && distinctDims > 1 {
		report.Problems = append(report.Problems, fmt.Sprintf(
			"chunks declare %d different dims; one corpus cannot mix vector widths", distinctDims))
	}
	if report.Dim > 0 {
		var mismatched int
		if err := db.QueryRow(`SELECT COUNT(*) FROM chunks WHERE dim != ?`, report.Dim).Scan(&mismatched); err == nil && mismatched > 0 {
			report.Problems = append(report.Problems, fmt.Sprintf(
				"%d chunk(s) declare a dim other than meta.dim (%d)", mismatched, report.Dim))
		}
	}
}

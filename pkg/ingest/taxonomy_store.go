// The corpus snapshot's TAXONOMY MIRROR — a derived copy, for offline queries only.
//
// BUSINESS PURPOSE: the taxonomy's source of truth is authored JSON in pkg/taxonomy, embedded in the
// binary. Nothing at runtime reads these tables. They exist so curation work can JOIN hardware against the
// corpus in one query — "which parts do we have a figure for on the Vine, and which documents mention them"
// — which is not expressible against an embedded Go struct.
//
// WHY A MIRROR AND NOT A HOME: a snapshot is rebuilt from scratch and renamed into place by
// `snapshot-refresh`, so anything living only here is destroyed by a routine re-ingest. That is fine for a
// derived copy and fatal for a source of truth. These tables are created by the same step that fills them,
// so unlike doc_tables they can never be present-but-empty.
//
// CRITICALITY: LOW — offline only. A missing or stale mirror changes no answer.
// DEPENDENCIES: pkg/taxonomy (the source), modernc.org/sqlite.
package ingest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"patronus/pkg/taxonomy"
)

const taxonomySchemaVersion = 1

const createTaxonomySchema = `
CREATE TABLE families (
  id       TEXT PRIMARY KEY,
  name     TEXT NOT NULL,
  position INTEGER NOT NULL,          -- canonical order
  members  TEXT NOT NULL              -- JSON array of instrument ids, in the order offered to an engineer
);
CREATE TABLE instruments (
  id        TEXT PRIMARY KEY,
  name      TEXT NOT NULL,
  family_id TEXT NOT NULL REFERENCES families(id),
  flow_line INTEGER NOT NULL,         -- 1 = on the Arbor Flow Electroporation line (shared Windows UI)
  aliases   TEXT NOT NULL,            -- JSON array, lowercase
  position  INTEGER NOT NULL
);
CREATE TABLE parts (
  id      TEXT PRIMARY KEY,
  name    TEXT NOT NULL,
  aliases TEXT NOT NULL               -- JSON array, lowercase, longest first
);
CREATE TABLE part_figures (
  part_id       TEXT NOT NULL REFERENCES parts(id),
  instrument_id TEXT NOT NULL DEFAULT '',   -- '' = the GENERIC figure (SQL has no useful NULL in a PK)
  image         TEXT NOT NULL,
  kind          TEXT NOT NULL,              -- 'drawing' | 'photo'
  evidence      TEXT NOT NULL,              -- 'document_provenance' | 'curated'
  PRIMARY KEY (part_id, instrument_id, image)
);
CREATE TABLE instrument_parts (
  instrument_id TEXT NOT NULL REFERENCES instruments(id),
  part_id       TEXT NOT NULL REFERENCES parts(id),
  evidence      TEXT NOT NULL,
  PRIMARY KEY (instrument_id, part_id)
);
CREATE INDEX idx_part_figures_instrument ON part_figures(instrument_id);
CREATE INDEX idx_instrument_parts_part ON instrument_parts(part_id);
`

// TaxonomySyncStats reports what a sync actually wrote — never a bare "ok".
type TaxonomySyncStats struct {
	Families    int
	Instruments int
	Parts       int
	Figures     int
	Links       int
	Scoped      int // parts with at least one instrument-specific figure
}

// SyncTaxonomy replaces the mirror with the embedded taxonomy, in one transaction. It is a full replace,
// not an upsert: the source is a single authored document, so a partial mirror has no meaning.
//
// instrument_parts is DERIVED here from part_figures rather than stored as a second authored file. Every
// link is currently known the same way — a figure of this part appears in this instrument's manual — so a
// hand-maintained second list would be a drift generator, which is the disease this whole change treats.
func SyncTaxonomy(db *sql.DB, r *taxonomy.Registry) (TaxonomySyncStats, error) {
	var st TaxonomySyncStats
	if r == nil {
		return st, fmt.Errorf("nil taxonomy")
	}
	if err := EnsureTaxonomySchema(db); err != nil {
		return st, err
	}
	tx, err := db.Begin()
	if err != nil {
		return st, err
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit

	// Children before parents, explicitly — the FK pragma is per-connection and database/sql pools
	// connections, so a declared cascade cannot be relied on here (see ReplaceDocumentTables).
	for _, t := range []string{"instrument_parts", "part_figures", "parts", "instruments", "families"} {
		if _, err := tx.Exec(`DELETE FROM ` + t); err != nil {
			return st, fmt.Errorf("clearing %s: %w", t, err)
		}
	}

	for i, f := range r.Families() {
		members, err := json.Marshal(f.Members)
		if err != nil {
			return st, err
		}
		if _, err := tx.Exec(`INSERT INTO families (id, name, position, members) VALUES (?,?,?,?)`,
			f.ID, f.Name, i, string(members)); err != nil {
			return st, fmt.Errorf("family %q: %w", f.ID, err)
		}
		st.Families++
	}
	for i, in := range r.Instruments() {
		aliases, err := json.Marshal(in.Aliases)
		if err != nil {
			return st, err
		}
		flow := 0
		if in.FlowLine {
			flow = 1
		}
		if _, err := tx.Exec(
			`INSERT INTO instruments (id, name, family_id, flow_line, aliases, position) VALUES (?,?,?,?,?,?)`,
			in.ID, in.Name, in.Family, flow, string(aliases), i); err != nil {
			return st, fmt.Errorf("instrument %q: %w", in.ID, err)
		}
		st.Instruments++
	}
	for _, p := range r.Parts() {
		aliases, err := json.Marshal(p.Aliases)
		if err != nil {
			return st, err
		}
		if _, err := tx.Exec(`INSERT INTO parts (id, name, aliases) VALUES (?,?,?)`,
			p.ID, p.Name, string(aliases)); err != nil {
			return st, fmt.Errorf("part %q: %w", p.ID, err)
		}
		st.Parts++
	}
	links := map[string]string{} // "instrument\x00part" -> evidence
	scoped := map[string]bool{}
	for _, f := range r.Figures() {
		if _, err := tx.Exec(
			`INSERT INTO part_figures (part_id, instrument_id, image, kind, evidence) VALUES (?,?,?,?,?)`,
			f.PartID, f.InstrumentID, f.Image, f.Kind, f.Evidence); err != nil {
			return st, fmt.Errorf("figure %q: %w", f.Image, err)
		}
		st.Figures++
		if f.InstrumentID != "" {
			links[f.InstrumentID+"\x00"+f.PartID] = f.Evidence
			scoped[f.PartID] = true
		}
	}
	for key, evidence := range links {
		instrument, part, _ := strings.Cut(key, "\x00")
		if _, err := tx.Exec(
			`INSERT INTO instrument_parts (instrument_id, part_id, evidence) VALUES (?,?,?)`,
			instrument, part, evidence); err != nil {
			return st, fmt.Errorf("link %s/%s: %w", instrument, part, err)
		}
		st.Links++
	}
	st.Scoped = len(scoped)

	now := time.Now().UTC().Format(time.RFC3339)
	for _, kv := range [][2]string{
		{"taxonomy_schema_version", itoa(taxonomySchemaVersion)},
		{"taxonomy_synced_at", now},
		// Spelled out, because someone WILL find these tables and take them for the source of truth.
		{"taxonomy_source", "pkg/taxonomy/data/*.json (embedded); this mirror is derived and disposable"},
	} {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)`, kv[0], kv[1]); err != nil {
			return st, err
		}
	}
	return st, tx.Commit()
}

// EnsureTaxonomySchema creates the mirror in an existing snapshot. Idempotent.
func EnsureTaxonomySchema(db *sql.DB) error {
	stmts := strings.ReplaceAll(createTaxonomySchema, "CREATE TABLE ", "CREATE TABLE IF NOT EXISTS ")
	stmts = strings.ReplaceAll(stmts, "CREATE INDEX ", "CREATE INDEX IF NOT EXISTS ")
	_, err := db.Exec(stmts)
	return err
}

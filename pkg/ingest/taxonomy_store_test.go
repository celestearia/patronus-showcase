package ingest

import (
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"patronus/pkg/taxonomy"

	_ "modernc.org/sqlite"
)

// taxDB is a snapshot-shaped database: the mirror is written into an EXISTING corpus, never into a blank
// file, so the tests exercise the real shape (meta present, chunks present, mirror absent).
func taxDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(createSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

func count(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("counting %s: %v", table, err)
	}
	return n
}

// The mirror must reproduce the embedded taxonomy exactly — it is the thing curation queries will trust.
func TestSyncTaxonomyMirrorsEverything(t *testing.T) {
	db := taxDB(t)
	st, err := SyncTaxonomy(db, taxonomy.Default)
	if err != nil {
		t.Fatal(err)
	}
	r := taxonomy.Default
	for _, c := range []struct {
		table string
		got   int
		want  int
	}{
		{"families", count(t, db, "families"), len(r.Families())},
		{"instruments", count(t, db, "instruments"), len(r.Instruments())},
		{"parts", count(t, db, "parts"), len(r.Parts())},
		{"part_figures", count(t, db, "part_figures"), len(r.Figures())},
	} {
		if c.got != c.want {
			t.Errorf("%s has %d rows, taxonomy has %d", c.table, c.got, c.want)
		}
	}
	if st.Parts != len(r.Parts()) || st.Figures != len(r.Figures()) {
		t.Errorf("stats disagree with the taxonomy: %+v", st)
	}
	if st.Links != count(t, db, "instrument_parts") || st.Links == 0 {
		t.Errorf("instrument_parts = %d rows, stats said %d", count(t, db, "instrument_parts"), st.Links)
	}
	// instrument_parts is DERIVED: exactly the distinct (instrument, part) pairs of the scoped figures.
	var derived int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM (SELECT DISTINCT instrument_id, part_id FROM part_figures WHERE instrument_id != '')`,
	).Scan(&derived); err != nil {
		t.Fatal(err)
	}
	if derived != st.Links {
		t.Errorf("instrument_parts (%d) is not the distinct scoped figure pairs (%d)", st.Links, derived)
	}
}

// A sync is a full REPLACE. The failure that matters is a stale row surviving it — a part that no longer
// exists still answering a curation query.
func TestSyncTaxonomyRemovesStaleRowsAndIsIdempotent(t *testing.T) {
	db := taxDB(t)
	if _, err := SyncTaxonomy(db, taxonomy.Default); err != nil {
		t.Fatal(err)
	}
	before := map[string]int{}
	for _, tbl := range []string{"families", "instruments", "parts", "part_figures", "instrument_parts"} {
		before[tbl] = count(t, db, tbl)
	}
	// Forge rows that the real taxonomy does not contain, in every table.
	for _, q := range []string{
		`INSERT INTO families (id,name,position,members) VALUES ('ghost','Ghost',99,'[]')`,
		`INSERT INTO instruments (id,name,family_id,flow_line,aliases,position) VALUES ('ghost','Ghost','ghost',0,'[]',99)`,
		`INSERT INTO parts (id,name,aliases) VALUES ('ghost-part','Ghost','["ghost"]')`,
		`INSERT INTO part_figures (part_id,instrument_id,image,kind,evidence) VALUES ('ghost-part','ghost','g.jpg','photo','curated')`,
		`INSERT INTO instrument_parts (instrument_id,part_id,evidence) VALUES ('ghost','ghost-part','curated')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SyncTaxonomy(db, taxonomy.Default); err != nil {
		t.Fatal(err)
	}
	for tbl, want := range before {
		if got := count(t, db, tbl); got != want {
			t.Errorf("%s = %d rows after a re-sync, want %d (a stale row survived, or rows were duplicated)", tbl, got, want)
		}
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM parts WHERE id='ghost-part'`,
		`SELECT COUNT(*) FROM part_figures WHERE part_id='ghost-part'`,
		`SELECT COUNT(*) FROM instrument_parts WHERE instrument_id='ghost'`,
		`SELECT COUNT(*) FROM instruments WHERE id='ghost'`,
		`SELECT COUNT(*) FROM families WHERE id='ghost'`,
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("a forged row survived the replace: %s", q)
		}
	}
}

// Every scoped figure must resolve to a real part and a real instrument, and every part must keep a generic
// row — the same invariants the source enforces, re-checked on the copy, because a mirror that silently
// drops rows is worse than no mirror.
func TestMirrorHasNoOrphansAndKeepsAGenericPerPart(t *testing.T) {
	db := taxDB(t)
	if _, err := SyncTaxonomy(db, taxonomy.Default); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"figure without a part":             `SELECT COUNT(*) FROM part_figures f LEFT JOIN parts p ON p.id=f.part_id WHERE p.id IS NULL`,
		"figure with an unknown instrument": `SELECT COUNT(*) FROM part_figures f LEFT JOIN instruments i ON i.id=f.instrument_id WHERE f.instrument_id != '' AND i.id IS NULL`,
		"link without a part":               `SELECT COUNT(*) FROM instrument_parts l LEFT JOIN parts p ON p.id=l.part_id WHERE p.id IS NULL`,
		"link without an instrument":        `SELECT COUNT(*) FROM instrument_parts l LEFT JOIN instruments i ON i.id=l.instrument_id WHERE i.id IS NULL`,
		"instrument in a missing family":    `SELECT COUNT(*) FROM instruments i LEFT JOIN families f ON f.id=i.family_id WHERE f.id IS NULL`,
		"part with no generic figure":       `SELECT COUNT(*) FROM parts p WHERE NOT EXISTS (SELECT 1 FROM part_figures f WHERE f.part_id=p.id AND f.instrument_id='')`,
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s: %d rows", name, n)
		}
	}
}

// The measured defect, asserted against the mirror the way a curation query would ask it.
func TestMirrorResolvesTheInstrumentFigureBeforeTheGeneric(t *testing.T) {
	db := taxDB(t)
	if _, err := SyncTaxonomy(db, taxonomy.Default); err != nil {
		t.Fatal(err)
	}
	pick := func(part, instrument string) (string, string) {
		var image, got string
		err := db.QueryRow(`SELECT image, instrument_id FROM part_figures
			WHERE part_id = ? AND instrument_id IN (?, '')
			ORDER BY instrument_id = '' LIMIT 1`, part, instrument).Scan(&image, &got)
		if err != nil {
			t.Fatalf("resolving %s@%s: %v", part, instrument, err)
		}
		return image, got
	}
	vine, scope := pick("backup-power-supply", "vine")
	if scope != "vine" {
		t.Errorf("the Vine query resolved to %q, not its own figure", scope)
	}
	generic, _ := pick("backup-power-supply", "nosuch")
	if vine == generic {
		t.Error("the Vine still resolves to the generic (Aspen) photograph")
	}
	// An instrument with no figure of its own falls back to generic — never to a sibling's photograph.
	if img, scope := pick("backup-power-supply", "ginkgo"); scope != "" || img != generic {
		t.Errorf("Ginkgo resolved to (%q, %q), want the generic figure", img, scope)
	}
}

func TestSyncTaxonomyRejectsDegenerateInputs(t *testing.T) {
	if _, err := SyncTaxonomy(taxDB(t), nil); err == nil {
		t.Error("a nil taxonomy must be an error, not an empty mirror")
	}
	// A database with no `meta` table is not a snapshot. The sync must fail loudly rather than leave the
	// mirror populated but unstamped, which would read as a healthy, current mirror forever.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "bare.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := SyncTaxonomy(db, taxonomy.Default); err == nil {
		t.Error("syncing into a database with no meta table must fail")
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM parts`).Scan(&n); err == nil && n != 0 {
		t.Errorf("the failed sync left %d part rows behind — it must roll back", n)
	}
}

// The sync is a full replace inside one transaction. Concurrent callers are not a real scenario — this is
// an offline CLI with a single writer, and the plan deliberately rejected WAL/busy_timeout for the corpus
// database — so the contract under contention is NOT "everybody succeeds". It is:
//
//	a loser fails LOUDLY with SQLITE_BUSY, and never leaves a half-written mirror behind.
//
// A silent partial mirror is the failure that would matter, and a test asserting 8/8 success would only
// have pushed us into adding a busy timeout to make a scenario that does not occur look tidy.
func TestConcurrentSyncsNeverLeaveAPartialMirror(t *testing.T) {
	db := taxDB(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, busy := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := SyncTaxonomy(db, taxonomy.Default)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "BUSY"):
				busy++
			default:
				t.Errorf("unexpected sync error: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok == 0 {
		t.Fatalf("every concurrent sync failed (%d busy) — nothing was written at all", busy)
	}
	// Whatever the interleaving and however many lost the race, the mirror holds exactly one complete copy.
	if got, want := count(t, db, "parts"), len(taxonomy.Default.Parts()); got != want {
		t.Errorf("parts = %d after %d successful syncs, want %d", got, ok, want)
	}
	if got, want := count(t, db, "part_figures"), len(taxonomy.Default.Figures()); got != want {
		t.Errorf("part_figures = %d, want %d", got, want)
	}
	if got, want := count(t, db, "instruments"), len(taxonomy.Default.Instruments()); got != want {
		t.Errorf("instruments = %d, want %d", got, want)
	}
	t.Logf("%d syncs committed, %d lost the write lock", ok, busy)
}

// EnsureTaxonomySchema runs against snapshots that predate the mirror and against ones that already have
// it; neither may error, and the second must not wipe the first's rows.
func TestEnsureTaxonomySchemaIsIdempotent(t *testing.T) {
	db := taxDB(t)
	if err := EnsureTaxonomySchema(db); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncTaxonomy(db, taxonomy.Default); err != nil {
		t.Fatal(err)
	}
	before := count(t, db, "parts")
	if err := EnsureTaxonomySchema(db); err != nil {
		t.Fatal(err)
	}
	if after := count(t, db, "parts"); after != before {
		t.Errorf("re-ensuring the schema changed the rows: %d -> %d", before, after)
	}
}

// The mirror must announce that it is derived. Someone will find these tables and take them for the source.
func TestMirrorStampsItselfAsDerived(t *testing.T) {
	db := taxDB(t)
	if _, err := SyncTaxonomy(db, taxonomy.Default); err != nil {
		t.Fatal(err)
	}
	var source, at string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key='taxonomy_source'`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT value FROM meta WHERE key='taxonomy_synced_at'`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if source == "" || at == "" {
		t.Errorf("mirror is unstamped: source=%q at=%q", source, at)
	}
	// The reader's contract must be untouched: pkg/rag refuses any snapshot whose schema_version moved.
	var v string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&v); err == nil && v != "1" {
		t.Errorf("schema_version moved to %q — the gateway will refuse to boot", v)
	}
}

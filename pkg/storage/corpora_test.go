// Brutal table over the corpus registry's storage, written as "assume it is wrong".
//
// Two things here are not ordinary CRUD coverage and are the reason this file is long:
//
//   - The partial unique indexes are tested THROUGH the public API and also directly, because "exactly one
//     primary" is the invariant that decides which corpus answers. A Go-side check that happens to hold
//     today is not the same guarantee as a constraint the database enforces against a concurrent writer.
//   - AssignCorpusRole vacates a slot before filling it, which means a bug there can leave the gateway with
//     NO primary corpus. That failure is tested for explicitly, including the typo'd-id case where the
//     naive implementation demotes the live primary and promotes nothing.
package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func corpusTestStore(t *testing.T) *SQLiteChatSessionStore {
	t.Helper()
	store, err := OpenSQLiteChatSessionStore(filepath.Join(t.TempDir(), "corpora.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func docsRow() CorpusRow {
	return CorpusRow{ID: "corpus-docs", Label: "Documents", Path: "corpus.db", Role: "primary", Kind: "docs"}
}

func emailRow() CorpusRow {
	return CorpusRow{ID: "corpus-email", Label: "Email", Path: "emails.db", Role: "escalation", Kind: "email"}
}

// TestCorpora_AnEmptyRegistryIsEmptyNotAnError is the boot path's precondition: a fresh install must be
// distinguishable from a broken one, because one seeds and the other must not.
func TestCorpora_AnEmptyRegistryIsEmptyNotAnError(t *testing.T) {
	rows, err := corpusTestStore(t).Corpora(context.Background())
	if err != nil {
		t.Fatalf("reading an empty registry must not error: %v", err)
	}
	if rows == nil {
		t.Error("Corpora must return an empty slice, never nil — the caller ranges over it")
	}
	if len(rows) != 0 {
		t.Errorf("a fresh registry holds %d rows, want 0", len(rows))
	}
}

func TestCorpusRoundTrip(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	if err := store.UpsertCorpus(ctx, docsRow()); err != nil {
		t.Fatal(err)
	}
	row, found, err := store.Corpus(ctx, "corpus-docs")
	if err != nil || !found {
		t.Fatalf("Corpus = (%+v, %v, %v), want it found", row, found, err)
	}
	if row.Label != "Documents" || row.Path != "corpus.db" || row.Role != "primary" || row.Kind != "docs" {
		t.Errorf("round trip lost a field: %+v", row)
	}
	if row.UpdatedAt.IsZero() {
		t.Error("updated_at must be readable — the Admin surface shows when a corpus last changed")
	}
	// An upsert REPLACES, so an edited label must not create a second row.
	edited := docsRow()
	edited.Label = "Manuals and cases"
	if err := store.UpsertCorpus(ctx, edited); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Corpora(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Label != "Manuals and cases" {
		t.Errorf("after an upsert the registry holds %+v, want one row with the new label", rows)
	}
	if _, found, err := store.Corpus(ctx, "nope"); err != nil || found {
		t.Errorf("an absent id = (%v, %v), want (false, nil)", found, err)
	}
}

// TestCorpora_OrderIsStable: Corpora's doc comment promises a listing that does not churn between reads,
// and the Admin surface renders rows in the order it receives them. Insertion order is NOT that promise —
// SQLite is free to return rows in any order without an ORDER BY, so the claim needs the clause and the
// clause needs this test. Found by mutation: removing `ORDER BY id` broke nothing.
func TestCorpora_OrderIsStable(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	// Inserted deliberately out of order, so a pass cannot come from the rows happening to arrive sorted.
	for _, id := range []string{"zulu", "alpha", "mike", "bravo"} {
		row := CorpusRow{ID: id, Label: "L", Path: id + ".db", Role: "inactive", Kind: "docs"}
		if err := store.UpsertCorpus(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.Corpora(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alpha", "bravo", "mike", "zulu"}
	for i, id := range want {
		if rows[i].ID != id {
			got := make([]string, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.ID)
			}
			t.Fatalf("Corpora order = %v, want %v", got, want)
		}
	}
}

// TestMigrationV4_RecordsItsVersion: every migration here is version-guarded, and the guard only works if
// the version row is written. v4's statements happen to be idempotent, so omitting the row costs nothing
// visible today — it just re-runs three DDL statements inside a transaction on every single boot, and
// quietly breaks the contract the next non-idempotent statement added to v4 would depend on.
// Found by mutation: deleting the INSERT broke no test.
func TestMigrationV4_RecordsItsVersion(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	var applied int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = 4`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("schema_migrations holds %d rows for version 4, want exactly 1 — without it the guard is "+
			"inert and v4 re-runs on every boot", applied)
	}
}

func TestUpsertCorpus_RefusesDegenerateFields(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	for _, tc := range []struct {
		name string
		mut  func(*CorpusRow)
	}{
		{"empty id", func(r *CorpusRow) { r.ID = "" }},
		{"whitespace id", func(r *CorpusRow) { r.ID = "  " }},
		{"empty label", func(r *CorpusRow) { r.Label = "" }},
		{"empty path", func(r *CorpusRow) { r.Path = "" }},
		{"empty role", func(r *CorpusRow) { r.Role = "" }},
		{"empty kind", func(r *CorpusRow) { r.Kind = "" }},
		{"over-long id", func(r *CorpusRow) { r.ID = strings.Repeat("a", maxCorpusIDLen+1) }},
		{"over-long label", func(r *CorpusRow) { r.Label = strings.Repeat("a", maxCorpusLabelLen+1) }},
		{"over-long path", func(r *CorpusRow) { r.Path = strings.Repeat("a", maxCorpusPathLen+1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := docsRow()
			tc.mut(&row)
			if err := store.UpsertCorpus(ctx, row); !errors.Is(err, ErrCorpusField) {
				t.Fatalf("UpsertCorpus(%s) = %v, want ErrCorpusField", tc.name, err)
			}
		})
	}
	rows, _ := store.Corpora(ctx)
	if len(rows) != 0 {
		t.Errorf("a refused write left %d rows behind", len(rows))
	}
}

// TestSeedCorpora_OnlyEverSeedsOnce guards the compatibility promise: seeding records what the environment
// already pointed at, and a second seed would overwrite whatever an operator had since administered.
func TestSeedCorpora_OnlyEverSeedsOnce(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	if err := store.SeedCorpora(ctx, []CorpusRow{docsRow(), emailRow()}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Corpora(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("after seeding: %d rows (%v), want 2", len(rows), err)
	}

	// A second seed, with DIFFERENT content, must change nothing.
	other := docsRow()
	other.ID, other.Label, other.Path = "other", "Something else", "other.db"
	err = store.SeedCorpora(ctx, []CorpusRow{other})
	if !errors.Is(err, ErrCorporaAlreadySeeded) {
		t.Fatalf("a second seed = %v, want ErrCorporaAlreadySeeded", err)
	}
	after, _ := store.Corpora(ctx)
	if len(after) != 2 {
		t.Fatalf("the declined seed changed the registry: %d rows", len(after))
	}
	for _, row := range after {
		if row.ID == "other" {
			t.Fatal("the declined seed wrote its row anyway")
		}
	}

	// Seeding nothing is a no-op, not an error: an install with no corpus configured has nothing to seed from.
	if err := store.SeedCorpora(ctx, nil); err != nil {
		t.Errorf("SeedCorpora(nil) = %v, want nil", err)
	}
}

// TestSeedCorpora_RefusesAnInvalidRowBeforeWritingAny: a seed is all-or-nothing, so a bad row at the end
// must not leave the good rows before it committed.
func TestSeedCorpora_IsAllOrNothing(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	bad := emailRow()
	bad.Label = ""
	if err := store.SeedCorpora(ctx, []CorpusRow{docsRow(), bad}); !errors.Is(err, ErrCorpusField) {
		t.Fatalf("SeedCorpora with a bad row = %v, want ErrCorpusField", err)
	}
	rows, _ := store.Corpora(ctx)
	if len(rows) != 0 {
		t.Fatalf("a refused seed committed %d rows", len(rows))
	}
	// And a set the DATABASE refuses (two primaries) must also leave nothing behind.
	second := docsRow()
	second.ID, second.Path = "docs-2", "two.db"
	if err := store.SeedCorpora(ctx, []CorpusRow{docsRow(), second}); err == nil {
		t.Fatal("seeding two primary corpora must be refused by the unique index")
	}
	rows, _ = store.Corpora(ctx)
	if len(rows) != 0 {
		t.Fatalf("a constraint-violating seed committed %d rows", len(rows))
	}
}

// TestTheDatabaseItselfRefusesTwoPrimaries proves the invariant is in SQL, not only in Go. This is the test
// that would fail if migration v4's partial unique indexes were dropped, which no Go-side check would catch.
func TestTheDatabaseItselfRefusesTwoPrimaries(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	if err := store.UpsertCorpus(ctx, docsRow()); err != nil {
		t.Fatal(err)
	}
	second := docsRow()
	second.ID, second.Path = "corpus-docs-2", "two.db"
	if err := store.UpsertCorpus(ctx, second); err == nil {
		t.Fatal("a second primary was accepted — the partial unique index is missing")
	}
	if err := store.UpsertCorpus(ctx, emailRow()); err != nil {
		t.Fatalf("one escalation alongside one primary must be fine: %v", err)
	}
	secondEmail := emailRow()
	secondEmail.ID, secondEmail.Path = "corpus-email-2", "two-emails.db"
	if err := store.UpsertCorpus(ctx, secondEmail); err == nil {
		t.Fatal("a second escalation was accepted — the partial unique index is missing")
	}
	// Any number of inactive rows, by contrast, is the whole point of that role.
	for _, id := range []string{"i1", "i2", "i3"} {
		row := CorpusRow{ID: id, Label: "Parked", Path: id + ".db", Role: "inactive", Kind: "docs"}
		if err := store.UpsertCorpus(ctx, row); err != nil {
			t.Fatalf("inactive corpora must not be limited: %v", err)
		}
	}
}

func TestAssignCorpusRole_VacatesTheSlotAtomically(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	if err := store.UpsertCorpus(ctx, docsRow()); err != nil {
		t.Fatal(err)
	}
	challenger := CorpusRow{ID: "corpus-docs-new", Label: "Fresh export", Path: "new.db",
		Role: "inactive", Kind: "docs"}
	if err := store.UpsertCorpus(ctx, challenger); err != nil {
		t.Fatal(err)
	}
	if err := store.AssignCorpusRole(ctx, "corpus-docs-new", "primary", "inactive"); err != nil {
		t.Fatalf("promoting must vacate the slot, not collide with it: %v", err)
	}
	roles := rolesByID(t, store)
	if roles["corpus-docs-new"] != "primary" {
		t.Errorf("the promoted corpus is %q, want primary", roles["corpus-docs-new"])
	}
	if roles["corpus-docs"] != "inactive" {
		t.Errorf("the displaced corpus is %q, want inactive", roles["corpus-docs"])
	}
	// Re-assigning the SAME corpus to the role it already holds must be a no-op, not a self-demotion: the
	// vacate step excludes the target by id, and getting that wrong leaves no primary at all.
	if err := store.AssignCorpusRole(ctx, "corpus-docs-new", "primary", "inactive"); err != nil {
		t.Fatalf("re-asserting a role must be idempotent: %v", err)
	}
	if roles = rolesByID(t, store); roles["corpus-docs-new"] != "primary" {
		t.Fatalf("re-asserting the role demoted the holder: now %q", roles["corpus-docs-new"])
	}
}

// TestAssignCorpusRole_AnUnknownIdDisplacesNobody is the one that matters most. The naive implementation
// demotes the incumbent and then updates zero rows, leaving a gateway with no corpus to answer from.
func TestAssignCorpusRole_AnUnknownIdDisplacesNobody(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	if err := store.UpsertCorpus(ctx, docsRow()); err != nil {
		t.Fatal(err)
	}
	err := store.AssignCorpusRole(ctx, "typo-corpus", "primary", "inactive")
	if !errors.Is(err, ErrNoSuchCorpus) {
		t.Fatalf("assigning a role to an unknown id = %v, want ErrNoSuchCorpus", err)
	}
	if roles := rolesByID(t, store); roles["corpus-docs"] != "primary" {
		t.Fatalf("a failed promotion demoted the live primary to %q — the gateway now has no corpus",
			roles["corpus-docs"])
	}
	if err := store.AssignCorpusRole(ctx, "", "primary", "inactive"); !errors.Is(err, ErrCorpusField) {
		t.Errorf("an empty id = %v, want ErrCorpusField", err)
	}
	if err := store.AssignCorpusRole(ctx, "corpus-docs", "", "inactive"); !errors.Is(err, ErrCorpusField) {
		t.Errorf("an empty role = %v, want ErrCorpusField", err)
	}
}

// TestAssignCorpusRole_NoVacateWhenTheRoleIsNotExclusive: moving a corpus to inactive must not sweep every
// other inactive row into something else.
func TestAssignCorpusRole_EmptyVacateDisplacesNobody(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	for _, row := range []CorpusRow{
		docsRow(),
		{ID: "i1", Label: "P", Path: "i1.db", Role: "inactive", Kind: "docs"},
		{ID: "i2", Label: "P", Path: "i2.db", Role: "inactive", Kind: "docs"},
	} {
		if err := store.UpsertCorpus(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AssignCorpusRole(ctx, "corpus-docs", "inactive", ""); err != nil {
		t.Fatal(err)
	}
	roles := rolesByID(t, store)
	for _, id := range []string{"corpus-docs", "i1", "i2"} {
		if roles[id] != "inactive" {
			t.Errorf("%s is %q, want inactive — a non-exclusive assignment must displace nobody", id, roles[id])
		}
	}
}

func TestDeleteCorpus(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()
	if err := store.UpsertCorpus(ctx, docsRow()); err != nil {
		t.Fatal(err)
	}
	existed, err := store.DeleteCorpus(ctx, "corpus-docs")
	if err != nil || !existed {
		t.Fatalf("DeleteCorpus = (%v, %v), want (true, nil)", existed, err)
	}
	// Deleting twice reports absence rather than an error, so an audit entry is only written for a real change.
	if existed, err = store.DeleteCorpus(ctx, "corpus-docs"); err != nil || existed {
		t.Errorf("a second delete = (%v, %v), want (false, nil)", existed, err)
	}
	if _, err := store.DeleteCorpus(ctx, "  "); !errors.Is(err, ErrCorpusField) {
		t.Error("an empty id must be refused rather than deleting nothing silently")
	}
}

// TestCorpusRegistryUnderConcurrency hammers the two writes that can corrupt the invariant. Run under
// -race, as the dunk test (Docs/conventions.md §2.1) requires for anything touching shared state.
func TestCorpusRegistryUnderConcurrency(t *testing.T) {
	store, ctx := corpusTestStore(t), context.Background()

	t.Run("only one seeder can win", func(t *testing.T) {
		const writers = 8
		var wg sync.WaitGroup
		var mu sync.Mutex
		var wins int
		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := store.SeedCorpora(ctx, []CorpusRow{docsRow(), emailRow()}); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Errorf("%d seeders reported success, want exactly 1", wins)
		}
		rows, err := store.Corpora(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 {
			t.Fatalf("the registry holds %d rows after concurrent seeding, want 2", len(rows))
		}
	})

	t.Run("concurrent promotions never leave two primaries or none", func(t *testing.T) {
		candidates := []string{"c1", "c2", "c3", "c4"}
		for _, id := range candidates {
			if err := store.UpsertCorpus(ctx,
				CorpusRow{ID: id, Label: "C", Path: id + ".db", Role: "inactive", Kind: "docs"}); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		for _, id := range candidates {
			for range 3 { // each candidate races for the slot repeatedly
				wg.Add(1)
				go func(id string) {
					defer wg.Done()
					_ = store.AssignCorpusRole(ctx, id, "primary", "inactive")
				}(id)
			}
		}
		wg.Wait()
		rows, err := store.Corpora(ctx)
		if err != nil {
			t.Fatal(err)
		}
		primaries := 0
		for _, row := range rows {
			if row.Role == "primary" {
				primaries++
			}
		}
		if primaries != 1 {
			t.Fatalf("after concurrent promotions there are %d primary corpora, want exactly 1", primaries)
		}
	})
}

// TestMigrationV4_UpgradesAnExistingDatabase covers the path a fresh-database test can never reach: a
// gateway database created before the registry existed must gain the table AND its indexes.
func TestMigrationV4_UpgradesAnExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.sqlite3")
	store, err := OpenSQLiteChatSessionStore(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-v4 database: drop the registry and un-apply the migration.
	for _, statement := range []string{
		`DROP INDEX IF EXISTS corpora_one_primary`,
		`DROP INDEX IF EXISTS corpora_one_escalation`,
		`DROP TABLE IF EXISTS corpora`,
		`DELETE FROM schema_migrations WHERE version = 4`,
	} {
		if _, err := store.db.ExecContext(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Corpora(context.Background()); err == nil {
		t.Fatal("the fixture did not actually remove the registry, so this test proves nothing")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenSQLiteChatSessionStore(path)
	if err != nil {
		t.Fatalf("reopening a pre-v4 database must migrate it, not fail: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	ctx := context.Background()
	if _, err := reopened.Corpora(ctx); err != nil {
		t.Fatalf("the registry table was not created on upgrade: %v", err)
	}
	// The INDEXES are the invariant, and a CREATE TABLE without them would pass the check above.
	if err := reopened.UpsertCorpus(ctx, docsRow()); err != nil {
		t.Fatal(err)
	}
	second := docsRow()
	second.ID, second.Path = "second", "second.db"
	if err := reopened.UpsertCorpus(ctx, second); err == nil {
		t.Fatal("the upgraded database accepted two primaries — v4 created the table without its indexes")
	}
}

func rolesByID(t *testing.T, store *SQLiteChatSessionStore) map[string]string {
	t.Helper()
	rows, err := store.Corpora(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, row := range rows {
		out[row.ID] = row.Role
	}
	return out
}

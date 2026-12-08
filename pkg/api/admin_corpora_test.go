// Brutal table over the Admin corpora endpoint, written as "assume it is wrong".
//
// This panel replaced one that reported a database chat does not read, by proxying a service that was not
// running. So the tests here are mostly about HONESTY, not plumbing: an unreadable registry must not render
// as an empty one, an unavailable corpus must say which kind of unavailable it is, and the response must not
// claim counts for the ingest store it cannot open.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"patronus/pkg/storage"
)

const corporaTestEmbedModel = "qwen3-embedding:0.6b"

type stubRegistry struct {
	rows []storage.CorpusRow
	err  error
}

func (s stubRegistry) Corpora(context.Context) ([]storage.CorpusRow, error) { return s.rows, s.err }

// writeServableSnapshot writes a snapshot that probes as available.
func writeServableSnapshot(t *testing.T, path, model string, chunks int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE chunks (id TEXT PRIMARY KEY, doc_id TEXT DEFAULT '', source TEXT DEFAULT '',
		text TEXT DEFAULT '', vector BLOB, dim INTEGER); CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	// doc_id is part of the schema the exporter writes, and the fixture used to omit it — so this test was
	// silently exercising the DEGRADED count path while claiming to check the measured one. Two chunks share a
	// document so the chunk and document counts differ, which is the whole point of reporting both.
	for i := 0; i < chunks; i++ {
		// Two chunks per document, so chunks and documents never coincide for any fixture size.
		docID := fmt.Sprintf("doc:%d", i/2)
		if _, err := db.Exec(`INSERT INTO chunks (id, doc_id, source, text, vector, dim) VALUES (?,?,?,?,X'0000803F0000000000000000',3)`,
			string(rune('a'+i)), docID, "document", "a grounded sentence"); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]any{
		"schema_version": 1, "dim": 3, "row_count": chunks, "embedding_model": model,
	} {
		if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`, key, value); err != nil {
			t.Fatal(err)
		}
	}
}

func getCorpora(t *testing.T, h *AdminCorporaHandler) (*httptest.ResponseRecorder, CorporaResponse) {
	t.Helper()
	recorder := httptest.NewRecorder()
	h.HandleCorpora(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/corpora", nil))
	var page CorporaResponse
	_ = json.Unmarshal(recorder.Body.Bytes(), &page)
	return recorder, page
}

func TestAdminCorpora_ReportsTheServingCorporaMeasured(t *testing.T) {
	root := t.TempDir()
	writeServableSnapshot(t, filepath.Join(root, "corpus.db"), corporaTestEmbedModel, 3)
	writeServableSnapshot(t, filepath.Join(root, "emails.db"), corporaTestEmbedModel, 2)
	handler := NewAdminCorporaHandler(stubRegistry{rows: []storage.CorpusRow{
		{ID: "corpus-email", Label: "Email", Path: "emails.db", Role: "escalation", Kind: "email"},
		{ID: "corpus-docs", Label: "Docs", Path: "corpus.db", Role: "primary", Kind: "docs"},
	}}, root, corporaTestEmbedModel)

	recorder, page := getCorpora(t, handler)
	if recorder.Code != http.StatusOK || !page.OK {
		t.Fatalf("HTTP %d ok=%v body=%s", recorder.Code, page.OK, recorder.Body.String())
	}
	if len(page.Corpora) != 2 {
		t.Fatalf("got %d corpora, want 2", len(page.Corpora))
	}
	// The PRIMARY must come first whatever order the registry returned, because the panel renders rows in
	// receipt order and that order is the answer path.
	if page.Corpora[0].ID != "corpus-docs" || page.Corpora[1].ID != "corpus-email" {
		t.Errorf("order = %s, %s; want the primary first", page.Corpora[0].ID, page.Corpora[1].ID)
	}
	primary := page.Corpora[0]
	if !primary.Available || primary.Reason != "available" {
		t.Errorf("primary = (%v, %q): %s", primary.Available, primary.Reason, primary.Detail)
	}
	// MEASURED, not echoed from the row: these come from the snapshot itself.
	if primary.Chunks != 3 || primary.Dim != 3 || primary.EmbeddingModel != corporaTestEmbedModel {
		t.Errorf("primary measurements wrong: %+v", primary)
	}
	if primary.SizeBytes <= 0 {
		t.Error("a real file must report a size")
	}
	// Chunks AND docs: the panel printed the chunk count under a bare source label and it was read as a
	// document count (315 "salesforce.case" for a corpus holding 128 cases).
	// 3 chunks drawn from 2 documents. One number cannot say which it is, which is how 315 salesforce.case
	// chunks were read as 315 cases.
	if got := primary.Sources["document"]; got.Chunks != 3 || got.Docs != 2 {
		t.Errorf("sources = %+v, want document chunks:3 docs:2", primary.Sources)
	}
	if primary.ResolvedPath == "" || primary.Path != "corpus.db" {
		t.Errorf("both the registered and resolved paths must be present: %+v", primary)
	}
	// The two deployment facts that explain an unavailable corpus must travel with the response.
	if page.Root != root || page.EmbedModel != corporaTestEmbedModel {
		t.Errorf("root/embed_model missing: %q / %q", page.Root, page.EmbedModel)
	}
}

// TestAdminCorpora_NamesTheIngestStoreWithoutClaimingCountsForIt is the anti-regression for the ORIGINAL
// defect: the panel reported LanceDB table counts, which this process cannot read, by proxying a worker that
// is not running. Naming it is honest; measuring it from here would not be.
func TestAdminCorpora_NamesTheIngestStoreWithoutClaimingCountsForIt(t *testing.T) {
	root := t.TempDir()
	_, page := getCorpora(t, NewAdminCorporaHandler(stubRegistry{}, root, corporaTestEmbedModel))
	if page.IngestStore == "" {
		t.Fatal("the response must say where a re-ingest writes — that is a real operator question")
	}
	for _, want := range []string{"LanceDB", "snapshot-refresh"} {
		if !strings.Contains(strings.ToLower(page.IngestStore), strings.ToLower(want)) {
			t.Errorf("ingest_store = %q, want it to mention %q", page.IngestStore, want)
		}
	}
	// And it must be a DESCRIPTION, never a count: a number here would be the old lie in a new field.
	var asNumber float64
	if err := json.Unmarshal([]byte(page.IngestStore), &asNumber); err == nil {
		t.Error("ingest_store must not be a measurement — this process cannot open LanceDB")
	}
}

func TestAdminCorpora_EveryKindOfUnavailableIsNamed(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, root string) storage.CorpusRow
		want  string
	}{
		{"the file is not there", func(t *testing.T, root string) storage.CorpusRow {
			return storage.CorpusRow{ID: "c", Label: "C", Path: "gone.db", Role: "primary", Kind: "docs"}
		}, "missing"},
		{"built with another embedder", func(t *testing.T, root string) storage.CorpusRow {
			writeServableSnapshot(t, filepath.Join(root, "bge.db"), "bge-m3", 2)
			return storage.CorpusRow{ID: "c", Label: "C", Path: "bge.db", Role: "primary", Kind: "docs"}
		}, "embed_model_mismatch"},
		{"a path that escapes the corpus root", func(t *testing.T, root string) storage.CorpusRow {
			return storage.CorpusRow{ID: "c", Label: "C", Path: "../escaped.db", Role: "primary", Kind: "docs"}
		}, "outside_root"},
		{"an empty corpus grounds nothing", func(t *testing.T, root string) storage.CorpusRow {
			writeServableSnapshot(t, filepath.Join(root, "empty.db"), corporaTestEmbedModel, 0)
			return storage.CorpusRow{ID: "c", Label: "C", Path: "empty.db", Role: "primary", Kind: "docs"}
		}, "invariant_violated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			row := tc.setup(t, root)
			_, page := getCorpora(t, NewAdminCorporaHandler(
				stubRegistry{rows: []storage.CorpusRow{row}}, root, corporaTestEmbedModel))
			if len(page.Corpora) != 1 {
				t.Fatalf("an unavailable corpus must still be LISTED — it is the one the operator must fix")
			}
			view := page.Corpora[0]
			if view.Available {
				t.Fatalf("%s reported available: %+v", tc.name, view)
			}
			if view.Reason != tc.want {
				t.Errorf("reason = %q, want %q (detail: %s)", view.Reason, tc.want, view.Detail)
			}
			if view.Detail == "" {
				t.Error("an unavailable corpus needs prose — the reason token alone is not actionable")
			}
			// Maps and slices the client iterates must never be null.
			if view.Sources == nil || view.Problems == nil {
				t.Errorf("sources/problems must serialise as empty, not null: %+v", view)
			}
		})
	}
}

// TestAdminCorpora_AnUnreadableRegistryIsNotAnEmptyOne is the distinction the old panel could not make: it
// showed "unreachable" for a worker outage and would have shown nothing for a genuinely empty registry.
// Those need different operator actions, so they get different HTTP statuses.
func TestAdminCorpora_AnUnreadableRegistryIsNotAnEmptyOne(t *testing.T) {
	root := t.TempDir()

	recorder, page := getCorpora(t, NewAdminCorporaHandler(
		stubRegistry{err: errors.New("disk gone")}, root, corporaTestEmbedModel))
	if recorder.Code != http.StatusBadGateway || page.OK {
		t.Errorf("an unreadable registry = HTTP %d ok=%v, want 502 and ok=false", recorder.Code, page.OK)
	}

	recorder, page = getCorpora(t, NewAdminCorporaHandler(nil, root, corporaTestEmbedModel))
	if recorder.Code != http.StatusServiceUnavailable || page.OK {
		t.Errorf("a nil store = HTTP %d ok=%v, want 503 and ok=false", recorder.Code, page.OK)
	}

	recorder, page = getCorpora(t, NewAdminCorporaHandler(
		stubRegistry{rows: []storage.CorpusRow{}}, root, corporaTestEmbedModel))
	if recorder.Code != http.StatusOK || !page.OK {
		t.Errorf("an EMPTY registry is a successful read = HTTP %d ok=%v, want 200", recorder.Code, page.OK)
	}
	if page.Corpora == nil {
		t.Error("corpora must serialise as [], not null")
	}
}

func TestAdminCorpora_RejectsNonGet(t *testing.T) {
	handler := NewAdminCorporaHandler(stubRegistry{}, t.TempDir(), corporaTestEmbedModel)
	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPatch, http.MethodPut} {
		recorder := httptest.NewRecorder()
		handler.HandleCorpora(recorder, httptest.NewRequest(method, "/api/v1/admin/corpora", nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = HTTP %d, want 405 — this endpoint reads, and a write must not be mistaken for one",
				method, recorder.Code)
		}
	}
}

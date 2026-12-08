// cmd/reembed updates all chunk embeddings in the SQLite corpus snapshot using a new embedding model.
//
// BUSINESS PURPOSE: Safely migrates data/patronus_corpus.db to qwen3-embedding:0.6b (or another model)
// using an atomic shadow database and zero data loss on Salesforce cases.
// CRITICALITY: HIGH. Updates the production knowledge base vectors.
// INTERCONNECTIONS: Reads/writes SQLite via modernc.org/sqlite, calls Ollama via pkg/rag.Embedder.
package main

import (
	"context"
	"database/sql"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"sync"
	"time"

	"patronus/pkg/rag"

	_ "modernc.org/sqlite"
)

type chunkItem struct {
	id   string
	text string
}

type embedResult struct {
	id     string
	vector []byte
	err    error
}

func main() {
	fs := flag.NewFlagSet("reembed", flag.ExitOnError)
	dbPath := fs.String("db", "data/patronus_corpus.db", "path to SQLite corpus snapshot")
	model := fs.String("model", "qwen3-embedding:0.6b", "embedding model name")
	ollamaURL := fs.String("ollama", "http://127.0.0.1:11434", "Ollama endpoint URL")
	workers := fs.Int("workers", 8, "number of concurrent embedding workers")
	rollback := fs.Bool("rollback", false, "restore database from .bak")
	dryRun := fs.Bool("dry-run", false, "test embedding without modifying database")
	_ = fs.Parse(os.Args[1:])

	if *rollback {
		if err := executeRollback(*dbPath); err != nil {
			log.Fatalf("FATAL: rollback failed: %v", err)
		}
		log.Printf("SUCCESS: restored %s from backup", *dbPath)
		return
	}

	stagingPath := *dbPath + ".staging"
	bakPath := *dbPath + ".bak"
	if err := executeReembed(*dbPath, stagingPath, bakPath, *ollamaURL, *model, *workers, *dryRun); err != nil {
		_ = os.Remove(stagingPath)
		log.Fatalf("FATAL: reembed failed: %v", err)
	}
}

func executeRollback(dbPath string) error {
	bakPath := dbPath + ".bak"
	if _, err := os.Stat(bakPath); err != nil {
		return fmt.Errorf("backup file %s not found: %w", bakPath, err)
	}
	if err := os.Rename(bakPath, dbPath); err != nil {
		return fmt.Errorf("rename %s to %s: %w", bakPath, dbPath, err)
	}
	return nil
}

func executeReembed(dbPath, stagingPath, bakPath, ollamaURL, model string, workers int, dryRun bool) error {
	log.Printf("reembed: opening source database %s", dbPath)
	srcDB, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		return fmt.Errorf("open src db: %w", err)
	}
	chunks, err := fetchChunks(srcDB)
	if err != nil {
		_ = srcDB.Close()
		return fmt.Errorf("fetch chunks: %w", err)
	}
	// MEASURE the source case count rather than hardcoding it. reembed copies the DB and UPDATEs vectors in
	// place — it never adds or removes rows — so the staging counts must equal the SOURCE counts. A hardcoded
	// expectation (was 315) silently rots the moment a new Salesforce case is ingested, turning every future
	// re-embed into a failed verify: a latent cutover blocker for the whole retina migration.
	srcCases, err := countCases(srcDB)
	_ = srcDB.Close()
	if err != nil {
		return fmt.Errorf("count source cases: %w", err)
	}
	log.Printf("reembed: found %d chunks (%d cases) to re-embed with %s", len(chunks), srcCases, model)

	if dryRun {
		return runDryRun(ollamaURL, model, chunks)
	}
	if err := copyFile(dbPath, stagingPath); err != nil {
		return fmt.Errorf("create staging copy: %w", err)
	}
	if err := processReembed(stagingPath, ollamaURL, model, chunks, workers, srcCases); err != nil {
		return err
	}
	return finalizeMigration(dbPath, stagingPath, bakPath)
}

func runDryRun(ollamaURL, model string, chunks []chunkItem) error {
	emb := rag.NewOllamaEmbedder(ollamaURL, model)
	limit := 5
	if len(chunks) < limit {
		limit = len(chunks)
	}
	log.Printf("reembed: [DRY-RUN] testing %d sample chunks...", limit)
	for i := 0; i < limit; i++ {
		vec, err := emb.Embed(context.Background(), chunks[i].text)
		if err != nil {
			return fmt.Errorf("dry-run chunk %s failed: %w", chunks[i].id, err)
		}
		log.Printf("reembed: [DRY-RUN] chunk %s -> %d-dim vector OK", chunks[i].id, len(vec))
	}
	log.Printf("reembed: [DRY-RUN] completed successfully, no files modified")
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

func fetchChunks(db *sql.DB) ([]chunkItem, error) {
	rows, err := db.Query("SELECT id, text FROM chunks ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []chunkItem
	for rows.Next() {
		var item chunkItem
		if err := rows.Scan(&item.id, &item.text); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// countCases returns the number of Salesforce case chunks in the corpus. Measured (not hardcoded) so the
// no-data-loss verify stays correct as the case corpus grows — see executeReembed.
func countCases(db *sql.DB) (int, error) {
	var n int
	err := db.QueryRow("SELECT count(*) FROM chunks WHERE source = 'salesforce.case'").Scan(&n)
	return n, err
}

func processReembed(stagingPath, ollamaURL, model string, chunks []chunkItem, workers, expectedCases int) error {
	stageDB, err := sql.Open("sqlite", "file:"+stagingPath)
	if err != nil {
		return fmt.Errorf("open staging db: %w", err)
	}
	defer stageDB.Close()

	emb := rag.NewOllamaEmbedder(ollamaURL, model)
	inCh := make(chan chunkItem, workers*2)
	outCh := make(chan embedResult, workers*2)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range inCh {
				vec, err := emb.Embed(context.Background(), item.text)
				if err != nil {
					outCh <- embedResult{id: item.id, err: err}
					continue
				}
				blob := encodeVector64(vec)
				outCh <- embedResult{id: item.id, vector: blob}
			}
		}()
	}

	go func() {
		for _, item := range chunks {
			inCh <- item
		}
		close(inCh)
		wg.Wait()
		close(outCh)
	}()

	return collectAndUpdate(stageDB, outCh, len(chunks), model, expectedCases)
}

func collectAndUpdate(stageDB *sql.DB, outCh <-chan embedResult, total int, model string, expectedCases int) error {
	var batch []embedResult
	processed := 0
	start := time.Now()

	for res := range outCh {
		if res.err != nil {
			return fmt.Errorf("chunk %s failed: %w", res.id, res.err)
		}
		batch = append(batch, res)
		processed++
		if len(batch) >= 100 {
			if err := updateBatch(stageDB, batch); err != nil {
				return err
			}
			batch = batch[:0]
			rate := float64(processed) / time.Since(start).Seconds()
			log.Printf("reembed: progress %d/%d (%.1f%%) @ %.1f chunks/s", processed, total, float64(processed)*100.0/float64(total), rate)
		}
	}
	if len(batch) > 0 {
		if err := updateBatch(stageDB, batch); err != nil {
			return err
		}
	}
	if err := updateMetadata(stageDB, model, total); err != nil {
		return err
	}
	return verifyStaging(stageDB, total, expectedCases)
}

func encodeVector64(v []float64) []byte {
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(float32(f)))
	}
	return b
}

func updateBatch(db *sql.DB, batch []embedResult) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE chunks SET vector = ?, dim = 1024 WHERE id = ?")
	if err != nil {
		return fmt.Errorf("prepare stmt: %w", err)
	}
	defer stmt.Close()

	for _, item := range batch {
		if _, err := stmt.Exec(item.vector, item.id); err != nil {
			return fmt.Errorf("exec update %s: %w", item.id, err)
		}
	}
	return tx.Commit()
}

func updateMetadata(db *sql.DB, model string, total int) error {
	queries := []struct {
		k, v string
	}{
		{"embedding_model", model},
		{"dim", "1024"},
		{"row_count", fmt.Sprintf("%d", total)},
	}
	for _, q := range queries {
		if _, err := db.Exec("INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)", q.k, q.v); err != nil {
			return fmt.Errorf("update meta %s: %w", q.k, err)
		}
	}
	return nil
}

func verifyStaging(db *sql.DB, expectedCount, expectedCases int) error {
	var count, cases, badVec int
	if err := db.QueryRow("SELECT count(*) FROM chunks").Scan(&count); err != nil {
		return fmt.Errorf("verify count: %w", err)
	}
	if count != expectedCount {
		return fmt.Errorf("verify failed: chunk count %d != %d", count, expectedCount)
	}
	if err := db.QueryRow("SELECT count(*) FROM chunks WHERE source = 'salesforce.case'").Scan(&cases); err != nil {
		return fmt.Errorf("verify cases: %w", err)
	}
	if cases != expectedCases {
		return fmt.Errorf("verify failed: cases count %d != %d", cases, expectedCases)
	}
	if err := db.QueryRow("SELECT count(*) FROM chunks WHERE length(vector) != 4096 OR dim != 1024").Scan(&badVec); err != nil {
		return fmt.Errorf("verify bad vector: %w", err)
	}
	if badVec > 0 {
		return fmt.Errorf("verify failed: %d chunks have invalid vector length/dim", badVec)
	}
	log.Printf("reembed: staging verification PASSED (%d chunks, %d cases, 100%% 1024-dim)", count, cases)
	return nil
}

func finalizeMigration(dbPath, stagingPath, bakPath string) error {
	_ = os.Remove(bakPath)
	if err := copyFile(dbPath, bakPath); err != nil {
		return fmt.Errorf("create backup %s: %w", bakPath, err)
	}
	if err := os.Rename(stagingPath, dbPath); err != nil {
		return fmt.Errorf("atomic swap %s to %s: %w", stagingPath, dbPath, err)
	}
	log.Printf("SUCCESS: migrated %s to new embeddings; backup stored at %s", dbPath, bakPath)
	return nil
}

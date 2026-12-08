// cmd/rag — run the Go query RAG end-to-end against a SQLite corpus snapshot.
//
//	rag --db patronus_corpus.db "how do I calibrate the pressure transducer?"
//	    [--ollama URL] [--embed-model bge-m3] [--gen-model ornith:latest] [-k 5] [--deep] [--retrieve-only]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"patronus/pkg/config"
	"patronus/pkg/rag"
	"patronus/pkg/retrieval"
)

func main() {
	fs := flag.NewFlagSet("rag", flag.ExitOnError)
	db := fs.String("db", "patronus_corpus.db", "SQLite corpus snapshot")
	base := fs.String("ollama", config.StringFromEnv("OLLAMA_URL", "http://localhost:11434"), "Ollama base URL")
	// Default matches the SHIPPED corpus (data/patronus_corpus.db meta.embedding_model). A mismatch used to be
	// silent — LoadSnapshot skipped validation — so a wrong embedder produced cross-latent-space distances that
	// tripped the relevance floor and looked like a RETRIEVAL COLLAPSE (spike_29 §5.1 reported a phantom
	// recall@5 0.60 vs the true 0.875). It now fails loudly at load; see LoadSnapshotWithModel below.
	embedModel := fs.String("embed-model", config.StringFromEnv("EMBED_MODEL", "qwen3-embedding:0.6b"), "embedding model")
	genModel := fs.String("gen-model", config.StringFromEnv("GEN_MODEL", "ornith-1.5:9b"), "generation model")
	k := fs.Int("k", 5, "chunks to retrieve")
	deep := fs.Bool("deep", false, "deep search (whole corpus, not cases-only)")
	retrieveOnly := fs.Bool("retrieve-only", false, "print retrieved chunk IDs as JSON, skip generation")
	emitMessages := fs.Bool("emit-messages", false, "print the exact system+user chat messages (retrieved context + question) as JSON, for RAG-aware fine-tuning; skip generation")
	think := fs.Bool("think", false, "enable the model's native reasoning (chain-of-thought) — for a fair reasoning-model eval")
	numPredict := fs.Int("num-predict", 0, "max generated tokens (bump with --think so reasoning doesn't crowd out the answer)")
	noClarify := fs.Bool("no-clarify", false, "skip the clarify gate (benchmark mode: always attempt an answer)")
	_ = fs.Parse(os.Args[1:])
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "error: need a question")
		os.Exit(2)
	}
	question := strings.Join(fs.Args(), " ")

	// Validate the embedder against the snapshot's meta.embedding_model: querying a corpus with a DIFFERENT
	// model silently yields garbage distances (see above), so refuse rather than report a false collapse.
	store, err := rag.LoadSnapshotWithModel(*db, *embedModel)
	if err != nil {
		fail(err)
	}
	bm25 := rag.NewBM25(store.Rows)
	emb := rag.NewOllamaEmbedder(*base, *embedModel)
	ctx := context.Background()

	mode := retrieval.ModeForQuery(question, *deep)
	if *noClarify {
		mode.Clarifiable = false // benchmark mode: don't short-circuit into "which instrument?" — always attempt an answer
	}
	targetK := targetRetrievalDepth(*k, mode.PromptStyle, *deep)
	if *emitMessages {
		// RAG-aware fine-tuning: emit the exact system+user messages (persona + retrieved context + question)
		// the model sees at inference, so training prompts byte-match serving. The caller appends the gold answer.
		refusal, _, contextStr, err := rag.RetrieveContext(ctx, store, bm25, emb, question, targetK, mode)
		if err != nil {
			fail(err)
		}
		out := map[string]any{"question": question}
		if refusal != nil {
			out["refused"], out["reason"] = true, refusal.Reason
		} else {
			out["messages"] = rag.BuildMessages(question, contextStr, mode.PromptStyle)
		}
		printJSON(out)
		return
	}
	if *retrieveOnly {
		refusal, hits, _, err := rag.RetrieveContext(ctx, store, bm25, emb, question, targetK, mode)
		if err != nil {
			fail(err)
		}
		out := map[string]any{"question": question}
		if refusal != nil {
			out["refused"], out["reason"] = true, refusal.Reason
		} else {
			ids := make([]string, len(hits))
			for i, h := range hits {
				ids[i] = h.ID
			}
			out["chunks"] = ids
		}
		printJSON(out)
		return
	}

	gen := rag.NewOllamaChat(*base, *genModel)
	gen.Think = *think
	gen.NumPredict = *numPredict
	res, err := rag.Answer(ctx, store, bm25, emb, gen, question, targetK, mode)
	if err != nil {
		fail(err)
	}
	printJSON(res)
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

// targetRetrievalDepth sizes the retrieval pool, expanding to k=8 for document QA and deep search.
// BUSINESS PURPOSE: Prevent leaf-level manual crowding from pushing canonical primer chunks out of context.
// CRITICALITY: MEDIUM.
// INTERCONNECTIONS: Upstream CLI flags (*k, mode.PromptStyle, *deep). Downstream rag.RetrieveContext and rag.Answer.
func targetRetrievalDepth(k int, style string, deep bool) int {
	if (style == string(retrieval.IntentDocumentQA) || deep) && k < 8 {
		return 8
	}
	return k
}

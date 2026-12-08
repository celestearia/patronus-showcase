package server

import (
	"context"
	"testing"

	"patronus/pkg/config"
	"patronus/pkg/llm"
)

type stubRuntime struct{ name string }

func (stubRuntime) GenerateChat(context.Context, llm.ChatRequest) (llm.Answer, error) {
	return llm.Answer{}, nil
}

// The cutover default must be SAFE: a missing/unreadable snapshot, or an explicit "off", must fall back
// to the worker so chat never breaks on a fresh deploy or a bad path.
func TestSelectChatRuntimeFallsBackToWorker(t *testing.T) {
	worker := stubRuntime{name: "worker"}
	cases := map[string]string{
		"off":                  "worker (explicit opt-out)",
		"":                     "worker (empty)",
		"/no/such/snapshot.db": "worker (missing file)",
		"/dev/null":            "worker (unreadable as a snapshot)",
	}
	for snapshot := range cases {
		cfg := config.Config{GoRAGSnapshot: snapshot, OllamaEndpoint: "http://localhost:11434", GoRAGEmbedModel: "bge-m3"}
		got := selectChatRuntime(cfg, worker)
		if _, isWorker := got.(stubRuntime); !isWorker {
			t.Errorf("snapshot=%q: expected worker fallback, got %T", snapshot, got)
		}
	}
}

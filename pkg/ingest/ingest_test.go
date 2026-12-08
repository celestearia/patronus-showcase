package ingest

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// embedAll must preserve input order across batches/concurrency and respect the concurrency bound.
func TestEmbedAllOrderAndBound(t *testing.T) {
	const n, batch, conc = 50, 7, 3
	var inFlight, maxSeen int32
	// fake batch embedder: returns a 1-dim vector encoding each text's index (parsed from "i:<n>").
	fake := func(_ context.Context, texts []string) ([][]float32, error) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			m := atomic.LoadInt32(&maxSeen)
			if cur <= m || atomic.CompareAndSwapInt32(&maxSeen, m, cur) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		out := make([][]float32, len(texts))
		for i, tx := range texts {
			var idx int
			_, _ = fmtSscan(tx, &idx)
			out[i] = []float32{float32(idx)}
		}
		return out, nil
	}
	texts := make([]string, n)
	for i := range texts {
		texts[i] = itoa(i)
	}
	got, err := embedAll(context.Background(), fake, texts, batch, conc)
	if err != nil {
		t.Fatal(err)
	}
	if maxSeen > conc {
		t.Errorf("max concurrent batches %d exceeded bound %d", maxSeen, conc)
	}
	for i := range got { // order preserved: out[i] encodes index i
		if len(got[i]) != 1 || int(got[i][0]) != i {
			t.Fatalf("order broken at %d: %v", i, got[i])
		}
	}
}

func TestEmbedAllPropagatesError(t *testing.T) {
	fake := func(_ context.Context, texts []string) ([][]float32, error) {
		for _, tx := range texts {
			if tx == "13" {
				return nil, errors.New("boom")
			}
		}
		out := make([][]float32, len(texts))
		for i := range out {
			out[i] = []float32{0}
		}
		return out, nil
	}
	texts := make([]string, 30)
	for i := range texts {
		texts[i] = itoa(i)
	}
	if _, err := embedAll(context.Background(), fake, texts, 4, 3); err == nil {
		t.Error("a failing batch must abort embedAll, not return partial results")
	}
}

// fmtSscan is a tiny stand-in for fmt.Sscan to avoid importing fmt just for the test parse.
func fmtSscan(s string, out *int) (int, error) {
	v := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("nan")
		}
		v = v*10 + int(r-'0')
	}
	*out = v
	return 1, nil
}

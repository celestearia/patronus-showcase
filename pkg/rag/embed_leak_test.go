package rag

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// REGRESSION — a real leak, shipped and running.
//
// validateVector built its errors with truncate(text, 40): forty characters of whatever was being
// embedded. On the figure-anchoring path that text is an Acme figure CAPTION; on the retrieval path it
// is the engineer's QUESTION. pkg/gorag logged one of those errors with err=%v, so a malformed embedding
// response wrote corpus text to a log file.
//
// The errors now carry the input LENGTH, which distinguishes the failure modes that actually differ
// ("empty input" versus "the model returned nothing for real input") while carrying nothing identifying.
// embed.py never interpolated the text, so this also restores Go/Python parity.
func TestEmbedErrorsNeverCarryTheEmbeddedText(t *testing.T) {
	const secret = "A close-up photo showing the coin cell holder on the logic board"

	// Each case is a way the model can return something validateVector must reject, as RAW JSON.
	//
	// The non-finite branch is NOT here, and that is a finding rather than an omission: JSON has no NaN
	// literal, and encoding/json rejects 1e999 as out of range instead of decoding it to +Inf. Neither
	// NaN nor Inf can reach validateVector through the HTTP transport. The guard is still correct and
	// still worth keeping — it is tested directly below, where it is actually reachable.
	for name, body := range map[string]string{
		"empty vector":       `{"embedding": []}`,
		"wrong dimension":    `{"embedding": [1, 2, 3]}`,
		"zero norm":          `{"embedding": [0` + strings.Repeat(", 0", 1023) + `]}`,
		"batch empty vector": `{"embeddings": [[]]}`,
		"batch wrong dim":    `{"embeddings": [[1, 2, 3]]}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			emb := NewOllamaEmbedder(server.URL, "test-model")
			var err error
			if strings.HasPrefix(name, "batch") {
				_, err = emb.EmbedBatch(t.Context(), []string{secret})
			} else {
				_, err = emb.Embed(t.Context(), secret)
			}
			if err == nil {
				t.Fatal("expected a validation error; the fixture did not trigger one")
			}
			if strings.Contains(err.Error(), "coin cell") || strings.Contains(err.Error(), secret[:20]) {
				t.Errorf("LEAK: the embedded text reached the error message: %v", err)
			}
			// The diagnostic must survive: length tells an operator whether the INPUT was the problem.
			if !strings.Contains(err.Error(), "chars") && !strings.Contains(err.Error(), "vectors") {
				t.Errorf("error lost its diagnostic entirely: %v", err)
			}
		})
	}
}

// A batch reply of the wrong length would silently misalign every vector with the wrong text. It must be
// an error — and that error must not quote the inputs either.
func TestEmbedBatchLengthMismatchIsAnErrorAndCarriesNoText(t *testing.T) {
	const secret = "the engineer's actual question about a CMOS battery"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float64{unitVector()}})
	}))
	defer server.Close()

	emb := NewOllamaEmbedder(server.URL, "test-model")
	_, err := emb.EmbedBatch(t.Context(), []string{secret, secret + " two"})
	if err == nil {
		t.Fatal("a short batch reply must be an error, not a silent misalignment")
	}
	if strings.Contains(err.Error(), "CMOS") || strings.Contains(err.Error(), "engineer") {
		t.Errorf("LEAK: input text reached the error: %v", err)
	}
}

func unitVector() []float64 {
	v := make([]float64, 1024)
	v[0] = 1
	return v
}

// The non-finite guard, exercised where the transport cannot reach it.
//
// validateVector is called only from Embed/EmbedBatch, both of which decode JSON — and JSON can express
// neither NaN nor Inf. So this branch cannot fire in production today. It is kept because it is cheap and
// because the invariant it states ("a vector cosine divides by must be finite") should not depend on a
// property of the current transport, and it is tested here so "kept" does not quietly mean "unverified".
func TestValidateVectorRejectsNonFiniteWithoutQuotingTheText(t *testing.T) {
	const secret = "the engineer's question about a CMOS battery"
	for name, bad := range map[string][]float64{
		"NaN":  withValue(math.NaN()),
		"+Inf": withValue(math.Inf(1)),
		"-Inf": withValue(math.Inf(-1)),
	} {
		t.Run(name, func(t *testing.T) {
			err := validateVector(bad, secret)
			if err == nil {
				t.Fatal("a non-finite component was accepted; cosine would divide by a poisoned norm")
			}
			if strings.Contains(err.Error(), "CMOS") || strings.Contains(err.Error(), "engineer") {
				t.Errorf("LEAK: the text reached the error: %v", err)
			}
		})
	}
	// ...and a clean vector must pass, or the guard is just breaking retrieval.
	if err := validateVector(unitVector(), secret); err != nil {
		t.Errorf("a valid unit vector was rejected: %v", err)
	}
}

func withValue(f float64) []float64 {
	v := make([]float64, 1024)
	v[0] = f
	v[1] = 1
	return v
}

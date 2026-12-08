package main

import (
	"encoding/json"
	"os"
	"testing"
)

// TestDetrimParityProbe dumps Go's Detrim output for every real reply so it can be diffed against the
// Python reference that produced spike_31's measured results. Skipped unless PARITY_IN/PARITY_OUT are set.
func TestDetrimParityProbe(t *testing.T) {
	in, out := os.Getenv("PARITY_IN"), os.Getenv("PARITY_OUT")
	if in == "" || out == "" {
		t.Skip("PARITY_IN/PARITY_OUT not set")
	}
	raw, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	var blob map[string]struct {
		Raw string `json:"raw"`
	}
	if err := json.Unmarshal(raw, &blob); err != nil {
		t.Fatal(err)
	}
	res := map[string]any{}
	for k, v := range blob {
		res[k] = map[string]any{"detrim": Detrim(v.Raw), "degenerate": IsDegenerate(v.Raw)}
	}
	b, err := json.MarshalIndent(res, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

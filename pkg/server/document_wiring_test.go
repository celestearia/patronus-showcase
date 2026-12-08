package server

import (
	"testing"

	"patronus/pkg/api"
)

// documentDir is the parent of the figure asset dir (docs live in the artifacts root); empty stays empty so
// the handler skips local serving.
func TestDocumentDir(t *testing.T) {
	cases := map[string]string{
		"services/mika_cleaner/artifacts/assets": "services/mika_cleaner/artifacts",
		"assets":                                 ".",
		"":                                       "",
	}
	for in, want := range cases {
		if got := documentDir(in); got != want {
			t.Errorf("documentDir(%q) = %q, want %q", in, got, want)
		}
	}
}

// resolvingRuntime is a ChatRuntime (via the embedded stub) that also resolves documents locally.
type resolvingRuntime struct{ api.UnavailableChatRuntime }

func (resolvingRuntime) ResolveDocument(ref string) (string, bool) {
	if ref == "doc:x" {
		return "artifacts/x.md", true
	}
	return "", false
}

// documentResolver wires the runtime's local lookup when present, and is nil-safe (always-miss) otherwise so
// the download handler proxies to the worker instead of panicking.
func TestDocumentResolver(t *testing.T) {
	miss := documentResolver(api.UnavailableChatRuntime{}) // no ResolveDocument method
	if _, ok := miss("doc:x"); ok {
		t.Error("a runtime without ResolveDocument must always miss")
	}
	hit := documentResolver(resolvingRuntime{})
	if uri, ok := hit("doc:x"); !ok || uri != "artifacts/x.md" {
		t.Errorf("resolving runtime: got %q ok=%v", uri, ok)
	}
	if _, ok := hit("doc:other"); ok {
		t.Error("unknown ref should miss")
	}
}

// Model-health endpoint: what it measures, and what it refuses to invent.
//
// CRITICALITY LEVEL: MED - observability. The tests that matter are the ones pinning HONESTY: an
// unreachable Ollama must not render as "no models", and an unknown host total must not yield a
// percentage.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"patronus/pkg/llm"
)

type fakeInventory struct {
	loaded    []llm.LoadedModel
	installed []llm.InstalledModel
	err       error
}

func (f fakeInventory) LoadedModels(context.Context) ([]llm.LoadedModel, error) {
	return f.loaded, f.err
}
func (f fakeInventory) InstalledModels(context.Context) ([]llm.InstalledModel, error) {
	return f.installed, f.err
}

func modelsPage(t *testing.T, handler *AdminModelsHandler) ModelsHealthResponse {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.HandleModels(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/models", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", recorder.Code, recorder.Body.String())
	}
	var page ModelsHealthResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return page
}

func roleNamed(t *testing.T, page ModelsHealthResponse, role string) ModelRoleView {
	t.Helper()
	for _, view := range page.Roles {
		if view.Role == role {
			return view
		}
	}
	t.Fatalf("no role %q in %+v", role, page.Roles)
	return ModelRoleView{}
}

// TestAdminModels_ReportsResidencyAgainstOnDiskSize pins the number this endpoint exists for: the gap
// between what a model weighs and what it holds. Measured on a real machine, a 0.64 GB embedder at its
// 32k default context went resident at 5.78 GB — invisible unless both are shown.
func TestAdminModels_ReportsResidencyAgainstOnDiskSize(t *testing.T) {
	inventory := fakeInventory{
		installed: []llm.InstalledModel{
			{Name: "qwen3-embedding:0.6b", SizeBytes: 640_000_000, ParameterSize: "595.78M", Quantization: "Q8_0"},
		},
		loaded: []llm.LoadedModel{
			{Name: "qwen3-embedding:0.6b", ReportedBytes: 5_780_000_000, SizeVRAMBytes: 5_780_000_000,
				ContextLength: 32768, ExpiresAt: time.Now().Add(90 * time.Second)},
		},
	}
	handler := NewAdminModelsHandler(inventory, "http://x", []ModelRoleSpec{
		{Role: "embedder", Model: "qwen3-embedding:0.6b"},
	})

	page := modelsPage(t, handler)
	view := roleNamed(t, page, "embedder")
	if !view.Installed || !view.Loaded {
		t.Fatalf("want installed+loaded, got %+v", view)
	}
	if view.OnDiskBytes != 640_000_000 || view.ReportedBytes != 5_780_000_000 {
		t.Errorf("on-disk %d / resident %d — both must be reported, or the KV-cache cost is invisible",
			view.OnDiskBytes, view.ReportedBytes)
	}
	if view.ContextLength != 32768 {
		t.Errorf("context length = %d, want the LOADED window 32768 (it explains the inflation)", view.ContextLength)
	}
	if view.ExpiresInSeconds <= 0 || view.ExpiresInSeconds > 90 {
		t.Errorf("expires_in_seconds = %d, want a value in (0,90]", view.ExpiresInSeconds)
	}
}

// TestAdminModels_DistinguishesOffFromBroken is the distinction the whole surface turns on: a role that is
// deliberately unconfigured must not look like a role whose model is missing.
func TestAdminModels_DistinguishesOffFromBroken(t *testing.T) {
	handler := NewAdminModelsHandler(fakeInventory{}, "http://x", []ModelRoleSpec{
		{Role: "jailbreak_classifier", Model: "", OffNote: "opt-in and off"},
		{Role: "reflex", Model: "off", OffNote: "disabled by configuration"},
		{Role: "answer", Model: "never-pulled:9b"},
	})
	page := modelsPage(t, handler)

	// The note must be the spec's OWN explanation reaching the surface — asserting a particular word
	// would pin the wording rather than the plumbing.
	for role, wantNote := range map[string]string{
		"jailbreak_classifier": "opt-in and off",
		"reflex":               "disabled by configuration",
	} {
		view := roleNamed(t, page, role)
		if view.Configured {
			t.Errorf("%s: Configured = true for a deliberately unset model", role)
		}
		if view.Note != wantNote {
			t.Errorf("%s: note = %q, want the configured explanation %q", role, view.Note, wantNote)
		}
		if strings.Contains(view.Note, "NOT INSTALLED") {
			t.Errorf("%s: switched off must not read as broken; got %q", role, view.Note)
		}
	}
	missing := roleNamed(t, page, "answer")
	if !missing.Configured || missing.Installed {
		t.Errorf("a named-but-absent model is CONFIGURED and NOT installed; got %+v", missing)
	}
	if !strings.Contains(missing.Note, "NOT INSTALLED") {
		t.Errorf("a missing model must say it will fail on first use; got %q", missing.Note)
	}
}

// TestAdminModels_UnreachableOllamaIsReportedNotRenderedAsEmpty keeps a down Ollama from looking like a
// gateway with no models configured — opposite diagnoses, identical page.
func TestAdminModels_UnreachableOllamaIsReportedNotRenderedAsEmpty(t *testing.T) {
	handler := NewAdminModelsHandler(
		fakeInventory{err: errors.New("connection refused")}, "http://x",
		[]ModelRoleSpec{{Role: "answer", Model: "ornith-1.5:9b"}})

	page := modelsPage(t, handler)
	if page.OllamaReachable {
		t.Error("OllamaReachable must be false when the inventory call failed")
	}
	if page.Error == "" {
		t.Error("an unreachable Ollama must be explained, not left blank")
	}
	if len(page.Roles) != 1 {
		t.Fatalf("the configured roles are still worth showing; got %+v", page.Roles)
	}
	view := page.Roles[0]
	if view.Installed || view.Loaded || view.OnDiskBytes != 0 || view.ReportedBytes != 0 {
		t.Errorf("nothing may be claimed about a model Ollama could not be asked about; got %+v", view)
	}
}

// TestAdminModels_ResidentListsForeignModelsHeaviestFirst: another process sharing this Ollama competes
// for the same RAM, so omitting its models would misattribute the pressure.
func TestAdminModels_ResidentListsForeignModelsHeaviestFirst(t *testing.T) {
	handler := NewAdminModelsHandler(fakeInventory{
		loaded: []llm.LoadedModel{
			{Name: "small:1b", ReportedBytes: 1_000_000_000},
			{Name: "someone-elses:70b", ReportedBytes: 40_000_000_000},
			{Name: "ornith-1.5:9b", ReportedBytes: 9_000_000_000},
		},
	}, "http://x", []ModelRoleSpec{{Role: "answer", Model: "ornith-1.5:9b"}})

	page := modelsPage(t, handler)
	if len(page.Resident) != 3 {
		t.Fatalf("every resident model must be listed, including foreign ones; got %d", len(page.Resident))
	}
	if page.Resident[0].Model != "someone-elses:70b" {
		t.Errorf("resident models must be heaviest-first; got %s", page.Resident[0].Model)
	}
	if page.Resident[0].UsedByPatronus {
		t.Error("a model Patronus never asked for must not be attributed to it")
	}
	var ours bool
	for _, m := range page.Resident {
		if m.Model == "ornith-1.5:9b" {
			ours = m.UsedByPatronus
		}
	}
	if !ours {
		t.Error("a configured model must be marked as used by Patronus")
	}
	if page.Memory.ModelsReportedBytes != 50_000_000_000 {
		t.Errorf("reported total = %d, want the sum of ALL loaded models", page.Memory.ModelsReportedBytes)
	}
}

// TestAdminModels_NeverInventsAPercentage is the honesty guarantee: with no readable host total there is
// no denominator, so there is no share — and a surface that printed one anyway could not be seen through.
func TestAdminModels_NeverInventsAPercentage(t *testing.T) {
	original := hostTotalRAM
	t.Cleanup(func() { hostTotalRAM = original })

	hostTotalRAM = func() (uint64, bool) { return 0, false }
	handler := NewAdminModelsHandler(
		fakeInventory{loaded: []llm.LoadedModel{{Name: "m", ReportedBytes: 5_000_000_000}}}, "http://x", nil)
	page := modelsPage(t, handler)
	if page.Memory.HostTotalKnown || page.Memory.HostTotalBytes != 0 || page.Memory.SharePercent != 0 {
		t.Errorf("an unreadable host total must yield no total and no share; got %+v", page.Memory)
	}
	if page.Memory.ModelsReportedBytes != 5_000_000_000 {
		t.Errorf("model figures are measured independently and must still be reported; got %d",
			page.Memory.ModelsReportedBytes)
	}

	hostTotalRAM = func() (uint64, bool) { return 100_000_000_000, true }
	page = modelsPage(t, handler)
	if !page.Memory.HostTotalKnown || page.Memory.SharePercent != 5 {
		t.Errorf("with a known total the share is computed; got %+v", page.Memory)
	}
}

// TestAdminModels_ExpiredDeadlineClampsToZero: a model past its eviction deadline must not report a
// negative countdown, which would render as a nonsense duration.
func TestAdminModels_ExpiredDeadlineClampsToZero(t *testing.T) {
	handler := NewAdminModelsHandler(fakeInventory{
		loaded: []llm.LoadedModel{{Name: "m", ReportedBytes: 1, ExpiresAt: time.Now().Add(-time.Hour)}},
	}, "http://x", nil)
	if seconds := modelsPage(t, handler).Resident[0].ExpiresInSeconds; seconds != 0 {
		t.Errorf("expires_in_seconds = %d for a past deadline, want 0", seconds)
	}
}

func TestAdminModels_FailClosedAndMethodGuard(t *testing.T) {
	recorder := httptest.NewRecorder()
	NewAdminModelsHandler(nil, "", nil).HandleModels(recorder,
		httptest.NewRequest(http.MethodGet, "/api/v1/admin/models", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Errorf("no inventory: code = %d, want 503", recorder.Code)
	}

	recorder = httptest.NewRecorder()
	NewAdminModelsHandler(fakeInventory{}, "", nil).HandleModels(recorder,
		httptest.NewRequest(http.MethodPost, "/api/v1/admin/models", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: code = %d, want 405", recorder.Code)
	}
}

// TestAdminModels_StatesItsOwnProvenance is the no-overclaim guard. The per-model numbers are OLLAMA'S
// accounting, not process RSS: measured on an Apple Silicon host, Ollama reported 5.78 GB for a loaded
// embedder while llama-server's actual RSS was 4.21 GB, stable across samples. A payload that did not say
// so would be read as system RAM usage, which is what prompted this check in the first place.
func TestAdminModels_StatesItsOwnProvenance(t *testing.T) {
	handler := NewAdminModelsHandler(
		fakeInventory{loaded: []llm.LoadedModel{{Name: "m", ReportedBytes: 1_000_000_000}}}, "http://x", nil)
	memory := modelsPage(t, handler).Memory

	if memory.Note == "" {
		t.Fatal("the memory block must state where its numbers come from")
	}
	if !strings.Contains(memory.Note, "ACCOUNTING") || !strings.Contains(memory.Note, "RSS") {
		t.Errorf("the note must distinguish Ollama's accounting from process RSS; got %q", memory.Note)
	}
	// The gateway's own memory IS measured, and is a real contributor: it holds the whole corpus in RAM.
	if memory.GatewayHeapBytes <= 0 || memory.GatewaySysBytes <= 0 {
		t.Errorf("the gateway's own memory is measurable and must be reported; got heap=%d sys=%d",
			memory.GatewayHeapBytes, memory.GatewaySysBytes)
	}
	if memory.GatewaySysBytes < memory.GatewayHeapBytes {
		t.Errorf("sys (%d) should be at least heap (%d)", memory.GatewaySysBytes, memory.GatewayHeapBytes)
	}
}

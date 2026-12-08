// Package api — Admin model-health endpoint.
//
// BUSINESS PURPOSE: Patronus runs six local models on one laptop — answer, embedder, reflex, condense,
// clarify classifier and the cleaner's vision model — and they contend for the same RAM. Until now nothing
// showed which were resident or what they held, so "it got slow" and "an answer timed out" had no visible
// cause: a model evicted and reloaded is indistinguishable from one that was always there.
//
// THE NUMBER THAT MATTERS IS NOT MODEL SIZE. Measured on this machine, a 0.64 GB embedder loaded at its
// 32k default context held 5.78 GB resident — nine times its weight, because the KV cache scales with the
// window. That is the footgun pkg/rag/embed.go's num_ctx=2048 exists to dodge, and it is invisible unless
// resident size is shown NEXT TO on-disk size. So this surface reports both and the ratio between them.
//
// Everything here is measured by Ollama (/api/ps, /api/tags) or the kernel (total RAM). Nothing is
// estimated: an absent number stays zero and renders as unknown, because a confident zero is worse than
// an admitted gap.
// CRITICALITY: MED - observability only. Ollama being down degrades this endpoint and nothing else.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"time"

	"patronus/pkg/llm"
)

// ModelInventory is the Ollama surface this endpoint needs (satisfied by *llm.OllamaClient).
type ModelInventory interface {
	LoadedModels(ctx context.Context) ([]llm.LoadedModel, error)
	InstalledModels(ctx context.Context) ([]llm.InstalledModel, error)
}

// ModelRoleView is one job Patronus needs a model for, and the state of the model assigned to it.
type ModelRoleView struct {
	Role  string `json:"role"`
	Model string `json:"model"`
	// Configured is false for a role deliberately switched off (an unset jailbreak model, a reflex set to
	// "off"). Distinct from Installed=false, which means the model was named but Ollama does not have it.
	Configured bool `json:"configured"`
	Installed  bool `json:"installed"`
	Loaded     bool `json:"loaded"`
	// OnDiskBytes is the model's weight. ReportedBytes is what OLLAMA SAYS it occupies — see
	// llm.LoadedModel.ReportedBytes: it is Ollama's accounting, measured 27% above the llama-server
	// process's actual RSS on this machine, so it is deliberately not called "resident".
	// The gap between the two is the KV cache, and it is the whole reason this endpoint exists.
	OnDiskBytes   int64 `json:"on_disk_bytes"`
	ReportedBytes int64 `json:"reported_bytes"`
	// ContextLength is the window it was loaded with (resident) or ships with (installed). Zero = unknown.
	ContextLength int    `json:"context_length,omitempty"`
	ParameterSize string `json:"parameter_size,omitempty"`
	Quantization  string `json:"quantization,omitempty"`
	// ExpiresInSeconds is how long until Ollama evicts it for being idle. Zero when not loaded or unknown.
	ExpiresInSeconds int `json:"expires_in_seconds,omitempty"`
	// Note explains a state the numbers alone do not.
	Note string `json:"note,omitempty"`
}

// ResidentModelView is a model in memory right now, INCLUDING ones Patronus never asked for — another
// process sharing this Ollama is competing for the same RAM, and omitting it would misattribute pressure.
type ResidentModelView struct {
	Model            string `json:"model"`
	ReportedBytes    int64  `json:"reported_bytes"`
	VRAMBytes        int64  `json:"vram_bytes"`
	ContextLength    int    `json:"context_length,omitempty"`
	ExpiresInSeconds int    `json:"expires_in_seconds,omitempty"`
	// UsedByPatronus is false for a model loaded by something else on this host.
	UsedByPatronus bool `json:"used_by_patronus"`
}

// ModelMemoryView is the pressure picture: what the models hold against what the machine has.
type ModelMemoryView struct {
	// ModelsReportedBytes is the sum of Ollama's per-model accounting. NOT a measurement of system memory.
	ModelsReportedBytes int64 `json:"models_reported_bytes"`
	// GatewayHeapBytes and GatewaySysBytes ARE measured, precisely, for the one process we own: the
	// gateway holds the whole corpus in RAM (vectors as float64), so it is a real contributor an operator
	// would otherwise have no way to see.
	GatewayHeapBytes int64 `json:"gateway_heap_bytes"`
	GatewaySysBytes  int64 `json:"gateway_sys_bytes"`
	// Note states the provenance of the numbers above, so a UI cannot present them as system RAM usage.
	Note string `json:"note"`
	// HostTotalBytes is 0 and HostTotalKnown false on a platform where it cannot be read, rather than a
	// plausible guess — a guessed total yields a guessed percentage no operator could see through.
	HostTotalBytes int64 `json:"host_total_bytes"`
	HostTotalKnown bool  `json:"host_total_known"`
	// SharePercent is resident/total, reported only when the total is known.
	SharePercent float64 `json:"share_percent,omitempty"`
}

// ModelsHealthResponse is the whole model-health page.
type ModelsHealthResponse struct {
	OK              bool                `json:"ok"`
	OllamaReachable bool                `json:"ollama_reachable"`
	OllamaEndpoint  string              `json:"ollama_endpoint"`
	Error           string              `json:"error,omitempty"`
	Roles           []ModelRoleView     `json:"roles"`
	Resident        []ResidentModelView `json:"resident"`
	Memory          ModelMemoryView     `json:"memory"`
}

// ModelRoleSpec names a job and the model assigned to it. Built by the server from config, so this package
// never has to know which config field feeds which role.
type ModelRoleSpec struct {
	Role  string
	Model string
	// OffNote explains an unconfigured role, e.g. "opt-in; set PATRONUS_JAILBREAK_MODEL to enable".
	OffNote string
}

// AdminModelsHandler serves the model-health endpoint.
type AdminModelsHandler struct {
	inventory ModelInventory
	endpoint  string
	roles     []ModelRoleSpec
	now       func() time.Time
}

// NewAdminModelsHandler builds the handler. A nil inventory makes the route fail closed with 503.
func NewAdminModelsHandler(inventory ModelInventory, endpoint string, roles []ModelRoleSpec) *AdminModelsHandler {
	return &AdminModelsHandler{inventory: inventory, endpoint: endpoint, roles: roles, now: time.Now}
}

// HandleModels handles GET /api/v1/admin/models.
func (h *AdminModelsHandler) HandleModels(w http.ResponseWriter, r *http.Request) {
	defer recoverPanic(w, "admin.models")
	setSecureHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.inventory == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Model inventory unavailable"})
		return
	}

	payload := ModelsHealthResponse{OK: true, OllamaEndpoint: h.endpoint}
	loaded, loadErr := h.inventory.LoadedModels(r.Context())
	installed, installErr := h.inventory.InstalledModels(r.Context())
	if loadErr != nil || installErr != nil {
		// Ollama being down is a REPORTED state, not an error page: the configured roles are still worth
		// showing, and an empty list would read as "no models configured".
		payload.OllamaReachable = false
		payload.Error = "Ollama is unreachable, so residency and sizes are unknown"
		payload.Roles = h.rolesWithout()
		_ = json.NewEncoder(w).Encode(payload)
		return
	}
	payload.OllamaReachable = true
	payload.Roles = h.roleViews(loaded, installed)
	payload.Resident = h.residentViews(loaded)
	payload.Memory = memoryView(loaded)
	_ = json.NewEncoder(w).Encode(payload)
}

// rolesWithout reports the configured roles when Ollama cannot be asked about them.
func (h *AdminModelsHandler) rolesWithout() []ModelRoleView {
	views := make([]ModelRoleView, 0, len(h.roles))
	for _, spec := range h.roles {
		views = append(views, ModelRoleView{
			Role: spec.Role, Model: spec.Model,
			Configured: isConfiguredModel(spec.Model),
			Note:       noteFor(spec, "residency unknown — Ollama is unreachable"),
		})
	}
	return views
}

func (h *AdminModelsHandler) roleViews(loaded []llm.LoadedModel, installed []llm.InstalledModel) []ModelRoleView {
	loadedBy := map[string]llm.LoadedModel{}
	for _, model := range loaded {
		loadedBy[model.Name] = model
	}
	installedBy := map[string]llm.InstalledModel{}
	for _, model := range installed {
		installedBy[model.Name] = model
	}

	views := make([]ModelRoleView, 0, len(h.roles))
	for _, spec := range h.roles {
		view := ModelRoleView{Role: spec.Role, Model: spec.Model, Configured: isConfiguredModel(spec.Model)}
		if !view.Configured {
			view.Note = spec.OffNote
			views = append(views, view)
			continue
		}
		if onDisk, ok := installedBy[spec.Model]; ok {
			view.Installed = true
			view.OnDiskBytes = onDisk.SizeBytes
			view.ParameterSize, view.Quantization = onDisk.ParameterSize, onDisk.Quantization
			view.ContextLength = onDisk.ContextLength
		} else {
			// Named but absent: the role will fail on first use, which is worth saying before it does.
			view.Note = "NOT INSTALLED — this role will fail on first use (ollama pull " + spec.Model + ")"
		}
		if resident, ok := loadedBy[spec.Model]; ok {
			view.Loaded = true
			view.ReportedBytes = resident.ReportedBytes
			view.ExpiresInSeconds = h.secondsUntil(resident.ExpiresAt)
			if resident.ContextLength > 0 {
				view.ContextLength = resident.ContextLength
			}
		}
		views = append(views, view)
	}
	return views
}

func (h *AdminModelsHandler) residentViews(loaded []llm.LoadedModel) []ResidentModelView {
	wanted := map[string]bool{}
	for _, spec := range h.roles {
		if isConfiguredModel(spec.Model) {
			wanted[spec.Model] = true
		}
	}
	views := make([]ResidentModelView, 0, len(loaded))
	for _, model := range loaded {
		views = append(views, ResidentModelView{
			Model:            model.Name,
			ReportedBytes:    model.ReportedBytes,
			VRAMBytes:        model.SizeVRAMBytes,
			ContextLength:    model.ContextLength,
			ExpiresInSeconds: h.secondsUntil(model.ExpiresAt),
			UsedByPatronus:   wanted[model.Name],
		})
	}
	// Heaviest first: the one worth acting on leads.
	sort.SliceStable(views, func(i, j int) bool { return views[i].ReportedBytes > views[j].ReportedBytes })
	return views
}

func (h *AdminModelsHandler) secondsUntil(deadline time.Time) int {
	if deadline.IsZero() {
		return 0
	}
	remaining := int(deadline.Sub(h.now()).Seconds())
	if remaining < 0 {
		return 0
	}
	return remaining
}

func memoryView(loaded []llm.LoadedModel) ModelMemoryView {
	view := ModelMemoryView{Note: "model figures are OLLAMA'S OWN ACCOUNTING, not process RSS " +
		"(measured 27% above actual llama-server RSS on an Apple Silicon host); the gateway figures are " +
		"measured directly from the Go runtime"}
	for _, model := range loaded {
		view.ModelsReportedBytes += model.ReportedBytes
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	view.GatewayHeapBytes, view.GatewaySysBytes = int64(memory.HeapAlloc), int64(memory.Sys)

	total, ok := hostTotalRAM()
	if !ok || total == 0 {
		return view
	}
	view.HostTotalBytes, view.HostTotalKnown = int64(total), true
	if view.ModelsReportedBytes > 0 {
		view.SharePercent = float64(view.ModelsReportedBytes) / float64(total) * 100
	}
	return view
}

// hostTotalRAM is a var so a test can exercise the UNKNOWN branch, which is the one guaranteeing this
// surface never computes a percentage from a total it could not read. The real implementations are
// build-tagged per platform in hostmem_*.go.
var hostTotalRAM = readHostTotalRAM

// isConfiguredModel treats empty and the project's "off" sentinel as deliberately unconfigured, matching
// how pkg/config reads these same values.
func isConfiguredModel(model string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(model))
	return trimmed != "" && trimmed != "off" && trimmed != "legacy"
}

func noteFor(spec ModelRoleSpec, fallback string) string {
	if !isConfiguredModel(spec.Model) {
		return spec.OffNote
	}
	return fallback
}

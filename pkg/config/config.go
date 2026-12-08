// Package config defines the production gateway runtime configuration.
//
// Business purpose: keep binding, origins, local service endpoints, and storage
// paths explicit before the gateway opens any privileged route.
// Criticality: HIGH - incorrect defaults can widen the local trust boundary.
// Interconnections: consumed by cmd/server and pkg/server; later Admin Settings
// will persist selected values through gateway-owned storage.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config carries the production gateway's boot-time settings.
type Config struct {
	BindAddress     string
	ChatOrigin      string
	AdminOrigin     string
	WorkerEndpoint  string
	WorkerAuthToken string
	OllamaEndpoint  string
	OllamaChatModel string
	// GoRAGSnapshot routes /api/chat through the Go-native RAG (pkg/gorag) reading this SQLite corpus
	// snapshot. Post-cutover DEFAULT: data/patronus_corpus.db (Go is the default query path). Safe by
	// construction — if the snapshot is missing or unreadable, or this is "off", the gateway falls back
	// to the Python worker rather than failing. Env: PATRONUS_GO_RAG_SNAPSHOT ("off" forces the worker).
	GoRAGSnapshot   string
	GoRAGEmbedModel string
	// CorpusRoot is the directory every registered corpus must resolve inside. It is accident-proofing — a
	// mistyped "../../etc/passwd" becomes a named refusal instead of a confusing SQLite error — NOT a
	// privilege boundary: the only caller who can register a corpus is an elevated admin who also has a real
	// PTY shell on the same surface. It is nonetheless env-only and never database-writable, because a
	// containment root an operator can edit through the thing it contains is no containment at all.
	//
	// IT DEFAULTS TO "." — THE WORKING DIRECTORY — AND THAT IS LOAD-BEARING. The corpus paths beside it are
	// already working-directory-relative ("data/patronus_corpus.db"), which is how every existing deployment
	// and the whole Makefile spell them. A root of "data" would join to "data/data/patronus_corpus.db" and
	// silently point the gateway at a corpus that does not exist. (Found exactly that way: by resolving a copy
	// of the real gateway database against the real defaults.) Tightening this to "data" is a deliberate
	// opt-in that requires the registry's paths to be root-relative too.
	// Env: PATRONUS_CORPUS_ROOT.
	CorpusRoot string
	// EmailsSnapshot is the SEPARATE email corpus the Go path escalates to ONLY when the docs+cases corpus
	// can't ground an answer — so email content never pollutes or out-votes the authoritative manuals/cases,
	// but is still reachable as a clearly-marked fallback. Safe by construction: missing/unreadable or "off"
	// simply disables the escalation (no email tier), never a boot failure. Env: PATRONUS_EMAILS_SNAPSHOT.
	EmailsSnapshot string
	// CondenseModel is the LIGHT base model the Go path uses to rewrite a follow-up into a standalone query
	// for multi-turn retrieval (never the fine-tuned answer model — that one is trained to answer, not to
	// rewrite). Defaults to the base ornith; sharing the answer model avoids a second model load. A rewrite
	// error falls open to the single-turn query. Env: PATRONUS_CONDENSE_MODEL.
	CondenseModel string
	// ClassifierModel is the SMALL FAST base model that routes a would-clarify question as general (answer) vs
	// instrument-specific (clarify). spike_21 validated the concept offline (qwen2.5:3b 96% / ~0.25s, vs the
	// answer model's 88% / 11–30s).
	//
	// NOW ON BY DEFAULT. It shipped OFF because a live A/B (spike_22) came back byte-identical — it changed no
	// outcomes at the safe hardware gate. That conclusion does not hold for TECHNIQUE questions, which the A/B
	// did not cover. "How can I avoid sample displacement on high-energy protocols?" is general across the
	// platform, but applicationScienceRe (clarify.go) deliberately blocks the shared-platform suppression for
	// any protocol content — fail-safe toward clarify — so the gate asked which instrument and then offered a
	// HARDWARE-fault checklist. This classifier is the escape hatch that design intended.
	//
	// MEASURED over six questions, on vs off: exactly ONE outcome changes, and it is that one. "Why won't it
	// boot?" and "the instrument won't power on" still clarify; the technique questions answer.
	//
	// Costs nothing on a normal answer: rag.go consults it only when the heuristic ALREADY wants to clarify and
	// the hits are low-hardware, so a mechanical fault can never be un-clarified by it. ministral-3:3b is the
	// reflex's model and already resident, so this adds no footprint. Fail-open: an absent or unreachable model
	// errors and the gate falls back to its heuristic.
	ClassifierModel string
	// JailbreakModel is the SMALL FAST base model for the server-side injection ward (pkg/rag/injection.go).
	// OFF BY DEFAULT (empty) = the prior behavior (the answer model's own [[PROTEGO]] self-ward is the only
	// server check; the browser regex screens UI traffic). Set PATRONUS_JAILBREAK_MODEL=qwen2.5:3b to enable a
	// pre-generation screen (the ported regex + this classifier → [[PROTEGO]]) that also covers direct /api/chat
	// calls. Fail-open: a model error defers to the regex + the answer model's self-ward, never opens a hole.
	JailbreakModel string
	// ReflexModel is the subconscious reflex model (System 1) performing unified nociception,
	// proprioception, and pupillary sizing before retrieval. Defaults to "ministral-3:3b".
	// Setting to "off" or "legacy" falls back to fragmented Condense/Classifier/Jailbreak passes.
	// Env: PATRONUS_REFLEX_MODEL.
	ReflexModel string
	// ReflexEndpoint is the optional separate Ollama/sidecar endpoint for the reflex model.
	// When empty, falls back to OllamaEndpoint. Env: PATRONUS_REFLEX_ENDPOINT.
	ReflexEndpoint string
	// ReflexTimeout is the maximum duration for the subconscious reflex pulse before failing open
	// to deterministic regex heuristics. Defaults to 1800ms (spike_29: 1200ms clipped the warm
	// pulse and dropped deictic rewrites to the fallback). Env: PATRONUS_REFLEX_TIMEOUT.
	ReflexTimeout time.Duration
	// RerankEnabled turns on hierarchical retrieval (spike 16): the Go path routes a procedural/document query
	// to the nearest documents, then calls the worker's POST /api/rerank (a cross-encoder) to reorder the small
	// pool. OFF by default — it adds ~0.5s and a worker dependency to the request path. A down/absent reranker
	// degrades to routed-only order, never a failure. Env: PATRONUS_RERANK ("1"/"true").
	RerankEnabled bool
	// AnswerThink enables the answer model's native reasoning (chain-of-thought) on the Go answer path.
	// OFF by default (faster, deterministic). The spike_24 bakeoff showed reasoning-on materially lifts
	// grounded-answer quality for the ornith-1.5 / reasoning models — turn it on once the answer model is
	// one that benefits. Env: PATRONUS_ANSWER_THINK ("1"/"true").
	AnswerThink bool
	// AnswerNumPredict caps generated answer tokens. 0 (default) => DYNAMIC: -1, i.e. generate until the
	// model's natural stop token, bounded only by num_ctx — so answers/reasoning are never truncated and
	// response quality isn't capped (the spike_24 truncation finding). Set a positive value only to pin an
	// explicit cap. Env: PATRONUS_ANSWER_NUM_PREDICT.
	AnswerNumPredict int
	// HierTextK overrides the reranked text-chunk count fed to generation (default 0 = the rag const, 8). Fewer
	// chunks = smaller prompt = lower TTFT, traded against answer completeness (spike_29 §7.1 golden fact-recall
	// gate). Env: PATRONUS_HIER_TEXT_K.
	HierTextK int
	// AssetDir is the local directory holding extracted figure images. On the Go-native path the worker is
	// not running, so /api/asset serves images from this directory directly; a name that is not found here
	// falls back to the worker proxy (so a worker-backed deploy is unchanged). Env: PATRONUS_ASSET_DIR.
	AssetDir    string
	SQLitePath  string
	NetworkZone string
	// Audience gates whether contact PII (email addresses, phone numbers) may appear in answers. "internal"
	// (authenticated Acme staff on the local/LAN tool) shows it; ANY other value — including the unset
	// default "external" — is treated as customer-facing and scrubbed, so a misconfigured deploy fails closed.
	// A future customer build routes answers through the ministral scrub; today a regex backstop applies.
	// Env: PATRONUS_AUDIENCE ("internal"/"external").
	Audience string
	// AdminPasscode gates admin-workspace escalation. Empty (the default) means the Admin surface is
	// DISABLED and every admin route fails closed — an operator must set PATRONUS_ADMIN_PASSCODE to
	// unlock it. Never defaulted to a value, so a misconfigured deploy denies rather than admits.
	AdminPasscode string
	// ExtraAllowedOrigins is an explicit, EXACT-match CORS allowlist for the browser-reachable routes, so a
	// LAN device (e.g. a field tablet) can be added deliberately without widening CORS to whole IP ranges or
	// mDNS names. Compared with == on the full origin — never a prefix/suffix/CIDR match. Empty by default
	// (only Chat/Admin origins allowed). Env PATRONUS_EXTRA_ALLOWED_ORIGINS (comma-separated).
	ExtraAllowedOrigins []string
	// AdminTrustedCIDRs widens the admin-route network guard beyond loopback. The Admin surface (incl. the
	// real PTY shell) is reachable ONLY from these CIDRs plus loopback, even on a 0.0.0.0 bind. Empty default
	// => loopback-only. Env PATRONUS_ADMIN_TRUSTED_CIDRS (comma-separated, e.g. "192.168.1.0/24").
	AdminTrustedCIDRs []string
	ReadHeaderTimeout time.Duration
	RequestTimeout    time.Duration
	// ObsSocket is the observability daemon's Unix socket. Events go there as typed messages; the daemon
	// owns the console, the history and the durable file. Empty disables the daemon path (file only).
	// A filesystem path has no network surface, so there is nothing here to expose outward.
	// Env: PATRONUS_OBS_SOCKET ("off" disables).
	ObsSocket string
	// ResponseCacheEnabled turns the semantic response cache on. Env: PATRONUS_RESPONSE_CACHE ("off" disables).
	ResponseCacheEnabled bool
	// ObsFallbackFile receives events whenever the daemon is unreachable, so an obsd restart costs no
	// history. The gateway APPENDS and never rotates — obsd owns rotation, and two rotating writers would
	// race on the rename. Env: PATRONUS_OBS_FILE.
	ObsFallbackFile string
}

// Default returns strict local defaults for the first gateway skeleton.
func Default() Config {
	cfg := Config{
		BindAddress:    "127.0.0.1:8000",
		ChatOrigin:     "http://localhost:5173",
		AdminOrigin:    "http://localhost:5174",
		WorkerEndpoint: "http://127.0.0.1:8899",
		OllamaEndpoint: "http://127.0.0.1:11434",
		// The answer model. ornith-1.5:9b (spike_29 §9.5): same dense 9B class as the previous default
		// ornith:latest (qwen35, Q4_K_M, 4096 embedding — they are NOT different sizes), but measured ~20%
		// faster end-to-end at matching citation recall (0.925) and refusal count (2). The gateway default used
		// to disagree with the UI's, so an API/CLI caller and a browser user silently got different models.
		OllamaChatModel:      "ornith-1.5:9b",
		GoRAGSnapshot:        "data/patronus_corpus.db", // cutover default: Go query path (worker is the fallback)
		GoRAGEmbedModel:      "qwen3-embedding:0.6b",
		CorpusRoot:           ".",                            // the working directory: how the corpus paths below are already spelled
		EmailsSnapshot:       "data/patronus_emails_qwen.db", // fallback email corpus; absent => no email tier (fail-open)
		ReflexModel:          "ministral-3:3b",
		ReflexEndpoint:       "",
		ReflexTimeout:        1800 * time.Millisecond,                  // spike_29: 1200ms clipped the warm reflex (1170–1225ms) → it fell open to a fallback that can't resolve case deictics ("what caused it?"); 1800ms gives headroom (cold ~6s still needs ministral resident)
		CondenseModel:        "ornith:latest",                          // base model for follow-up query rewriting (not the answer model)
		ClassifierModel:      "ministral-3:3b",                         // clarify general-vs-specific router; see the field comment for why this is on
		JailbreakModel:       "",                                       // server-side injection ward OFF by default; opt-in via PATRONUS_JAILBREAK_MODEL
		AssetDir:             "services/mika_cleaner/artifacts/assets", // figure images for the Go-native path
		SQLitePath:           "data/patronus-gateway.sqlite3",
		NetworkZone:          "strict",
		Audience:             "external", // fail-closed: contact PII is scrubbed unless a deployment opts into "internal"
		ReadHeaderTimeout:    5 * time.Second,
		RequestTimeout:       30 * time.Second,
		ObsSocket:            "data/obsd.sock",
		ResponseCacheEnabled: true,
		ObsFallbackFile:      "data/patronus.events",
	}
	cfg.BindAddress = stringFromEnv("PATRONUS_BIND_ADDRESS", cfg.BindAddress)
	cfg.ChatOrigin = stringFromEnv("PATRONUS_CHAT_ORIGIN", cfg.ChatOrigin)
	cfg.AdminOrigin = stringFromEnv("PATRONUS_ADMIN_ORIGIN", cfg.AdminOrigin)
	cfg.WorkerEndpoint = stringFromEnv("PATRONUS_WORKER_ENDPOINT", cfg.WorkerEndpoint)
	// Shared secret for the gateway->worker channel. Empty = no auth (single-host dev); set it
	// (and WORKER_AUTH_TOKEN on the worker) so no other local process can drive the worker.
	cfg.WorkerAuthToken = stringFromEnv("PATRONUS_WORKER_AUTH_TOKEN", cfg.WorkerAuthToken)
	cfg.OllamaEndpoint = stringFromEnv("PATRONUS_OLLAMA_ENDPOINT", cfg.OllamaEndpoint)
	cfg.OllamaChatModel = stringFromEnv("PATRONUS_OLLAMA_CHAT_MODEL", cfg.OllamaChatModel)
	cfg.GoRAGSnapshot = stringFromEnv("PATRONUS_GO_RAG_SNAPSHOT", cfg.GoRAGSnapshot)
	cfg.GoRAGEmbedModel = stringFromEnv("PATRONUS_GO_RAG_EMBED_MODEL", cfg.GoRAGEmbedModel)
	cfg.EmailsSnapshot = stringFromEnv("PATRONUS_EMAILS_SNAPSHOT", cfg.EmailsSnapshot)
	cfg.CorpusRoot = stringFromEnv("PATRONUS_CORPUS_ROOT", cfg.CorpusRoot)
	cfg.ReflexModel = stringFromEnv("PATRONUS_REFLEX_MODEL", cfg.ReflexModel)
	cfg.ReflexEndpoint = stringFromEnv("PATRONUS_REFLEX_ENDPOINT", cfg.ReflexEndpoint)
	cfg.ReflexTimeout = durationFromEnv("PATRONUS_REFLEX_TIMEOUT", cfg.ReflexTimeout)
	cfg.CondenseModel = stringFromEnv("PATRONUS_CONDENSE_MODEL", cfg.CondenseModel)
	cfg.ClassifierModel = stringFromEnv("PATRONUS_CLASSIFIER_MODEL", cfg.ClassifierModel)
	cfg.JailbreakModel = stringFromEnv("PATRONUS_JAILBREAK_MODEL", cfg.JailbreakModel)
	cfg.AssetDir = stringFromEnv("PATRONUS_ASSET_DIR", cfg.AssetDir)
	cfg.RerankEnabled = boolFromEnv("PATRONUS_RERANK", cfg.RerankEnabled)
	cfg.AnswerThink = boolFromEnv("PATRONUS_ANSWER_THINK", cfg.AnswerThink)
	cfg.AnswerNumPredict = intFromEnv("PATRONUS_ANSWER_NUM_PREDICT", cfg.AnswerNumPredict)
	cfg.HierTextK = intFromEnv("PATRONUS_HIER_TEXT_K", cfg.HierTextK)
	cfg.SQLitePath = stringFromEnv("PATRONUS_SQLITE_PATH", cfg.SQLitePath)
	cfg.NetworkZone = stringFromEnv("PATRONUS_NETWORK_ZONE", cfg.NetworkZone)
	cfg.Audience = stringFromEnv("PATRONUS_AUDIENCE", cfg.Audience)
	// Fail-closed: no default passcode. Unset => Admin surface stays locked.
	cfg.AdminPasscode = stringFromEnv("PATRONUS_ADMIN_PASSCODE", cfg.AdminPasscode)
	cfg.ObsSocket = stringFromEnv("PATRONUS_OBS_SOCKET", cfg.ObsSocket)
	// PATRONUS_RESPONSE_CACHE=off disables the semantic response cache. Same "off" idiom as the snapshot and
	// obs socket. Exists because a repeat question is answered from cache for the whole TTL, which is right in
	// normal use and wrong while iterating on how an answer is FORMATTED — the thing you are trying to change
	// is the thing the cache is hiding.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("PATRONUS_RESPONSE_CACHE")), "off") {
		cfg.ResponseCacheEnabled = false
	}
	if strings.EqualFold(strings.TrimSpace(cfg.ObsSocket), "off") {
		cfg.ObsSocket = "" // explicit opt-out, mirroring PATRONUS_GO_RAG_SNAPSHOT=off
	}
	cfg.ObsFallbackFile = stringFromEnv("PATRONUS_OBS_FILE", cfg.ObsFallbackFile)
	cfg.ExtraAllowedOrigins = csvFromEnv("PATRONUS_EXTRA_ALLOWED_ORIGINS")
	cfg.AdminTrustedCIDRs = csvFromEnv("PATRONUS_ADMIN_TRUSTED_CIDRS")
	return cfg
}

// AllowContactPII reports whether contact PII (email addresses, phone numbers) may appear in answers. True ONLY
// for the "internal" audience (authenticated Acme staff on the local/LAN tool). Every other value — including
// the unset default — is external/customer-facing and scrubbed, so a misconfigured deployment fails closed.
func (c Config) AllowContactPII() bool {
	return strings.EqualFold(strings.TrimSpace(c.Audience), "internal")
}

// csvFromEnv splits a comma-separated env var into trimmed, non-empty entries (nil if unset/empty).
func csvFromEnv(name string) []string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// StringFromEnv reads a string env var, falling back when it is unset or whitespace-only. It trims,
// matching csvFromEnv / intFromEnv / durationFromEnv — a value of "  " is not a value.
//
// Exported because the cmd/ tools each grew their own copy of this and the copies DRIFTED: cmd/rag and
// cmd/ingest compared against "" (so OLLAMA_URL="  " yielded an empty endpoint), while cmd/upsert_doc
// trimmed first (so the same input yielded the default). One helper, one behaviour.
func StringFromEnv(name string, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func stringFromEnv(name string, fallback string) string { return StringFromEnv(name, fallback) }

// boolFromEnv reads a truthy env flag ("1"/"true"/"yes", case-insensitive); anything else (incl. unset) keeps
// the fallback, so a feature stays off unless explicitly enabled.
func boolFromEnv(name string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
	default:
		return fallback
	}
}

// intFromEnv reads a non-negative int env var; unset/blank/negative/invalid keeps the fallback.
func intFromEnv(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
		return v
	}
	return fallback
}

// durationFromEnv reads a time.Duration env var (e.g. "1200ms", "2s"); invalid/unset keeps the fallback.
func durationFromEnv(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return fallback
}

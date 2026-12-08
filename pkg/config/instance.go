// The instance-settings catalog: which configuration an operator may change at runtime, and what happens
// to everything else.
//
// BUSINESS PURPOSE: config.Default() resolves env once at boot. This layer lets a SMALL, explicit set of
// those values be overridden by persisted rows, so an operator can change them from the Admin surface
// instead of editing a file and restarting from the PTY.
//
// THE LINE, and why it is drawn here: a setting is operator-writable only if the worst outcome of a bad
// value is a degraded answer or a refused corpus, recoverable through an existing fail-open path. A setting
// is a LOCKED FLOOR — env only, never read from the database — if changing it at runtime could widen the
// trust boundary or weaken a fail-closed default. That makes the admin surface unable to turn the
// deployment's own protections off, which matters because the Admin surface hosts a real PTY: an attacker
// who reaches it should not also be handed the switches for PATRONUS_AUDIENCE (contact-PII redaction),
// PATRONUS_ADMIN_PASSCODE, PATRONUS_ADMIN_TRUSTED_CIDRS, PATRONUS_BIND_ADDRESS, PATRONUS_NETWORK_ZONE, the
// CORS origins, the worker token, the SQLite path, or the observability sink — i.e. they must not be able
// to silence their own audit trail.
//
// Those floors are excluded by CONSTRUCTION rather than by a denylist: only keys present in
// writableSettings are ever read from storage, so a key added to the config struct is locked until someone
// deliberately writes a spec for it. A stored row naming anything else is reported and ignored, never
// silently dropped — a silent drop is how a UI ends up claiming a value that is not in effect.
//
// CRITICALITY: CRITICAL - this file decides what the Admin surface is allowed to change.
// INTERCONNECTIONS: rows come from pkg/storage (instance_settings); applied by pkg/server's config
// resolver at boot; surfaced by the Admin settings API.
package config

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// SettingHierTextK is the reranked text-chunk budget fed to generation.
const SettingHierTextK = "retrieval.hier_text_k"

// maxHierTextK bounds the chunk budget. Above the retrieval pool it cannot take effect, and far above it
// would crowd the context window until generation degrades, so the value is bounded rather than trusted.
const maxHierTextK = 32

// Reason tokens for SettingOutcome. A CLOSED vocabulary, because these are emitted as event attributes
// and the observability guard admits only enum-shaped tokens — prose would be silently dropped.
const (
	ReasonApplied      = "applied"
	ReasonShadowsEnv   = "applied_shadowing_env"
	ReasonNotWritable  = "not_writable"
	ReasonInvalidValue = "invalid_value"
)

// SettingOutcome records what became of one stored row. Every row produces exactly one, applied or not, so
// the caller can log or surface the complete picture instead of only the failures.
type SettingOutcome struct {
	Key     string
	Applied bool
	// Reason is a closed-vocabulary token for the event stream (see the Reason* constants).
	Reason string
	// Detail explains the same outcome in operator-facing prose: why a value was refused, or what an
	// applied value shadowed. Two audiences, one outcome — never two sources of truth.
	Detail string
}

// settingSpec is one writable key: how to describe it, which env var it shadows, and how to apply it.
type settingSpec struct {
	describe string
	// envVar is the environment variable this key overrides, used ONLY to notice that a stored value is
	// shadowing an explicitly-set env var — the "I exported it and nothing happened" footgun.
	envVar string
	// read renders the key's current value, the inverse of apply. The Admin surface needs it to show what
	// is in force; keeping it beside apply is what stops the two drifting into disagreement about a key.
	read  func(Config) string
	apply func(Config, string) (Config, error)
}

var writableSettings = map[string]settingSpec{
	SettingHierTextK: {
		describe: "reranked text chunks fed to generation (0 = the retrieval default)",
		envVar:   "PATRONUS_HIER_TEXT_K",
		read:     func(cfg Config) string { return strconv.Itoa(cfg.HierTextK) },
		apply: func(cfg Config, raw string) (Config, error) {
			value, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil {
				return cfg, fmt.Errorf("not an integer: %q", raw)
			}
			if value < 0 || value > maxHierTextK {
				return cfg, fmt.Errorf("%d is outside 0..%d", value, maxHierTextK)
			}
			cfg.HierTextK = value
			return cfg, nil
		},
	},
}

// WritableSettingKeys lists the operator-writable keys in stable order, so an API response or a UI column
// set does not reshuffle between requests.
func WritableSettingKeys() []string {
	keys := make([]string, 0, len(writableSettings))
	for key := range writableSettings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// IsWritableSetting reports whether a key may be set by an operator. Everything else is a locked floor.
func IsWritableSetting(key string) bool {
	_, ok := writableSettings[strings.TrimSpace(key)]
	return ok
}

// ReadSetting renders a writable key's value from a Config, reporting false for an unknown key. Paired
// with ValidateSetting so a caller can check a value without committing it.
func ReadSetting(cfg Config, key string) (string, bool) {
	spec, ok := writableSettings[strings.TrimSpace(key)]
	if !ok || spec.read == nil {
		return "", false
	}
	return spec.read(cfg), true
}

// ValidateSetting reports whether raw is acceptable for key, WITHOUT applying it. The Admin API needs to
// refuse a bad value before it is persisted — storing first and discovering at the next boot that the
// value is rejected would leave a row the UI shows as saved and the gateway ignores.
func ValidateSetting(cfg Config, key, raw string) error {
	spec, ok := writableSettings[strings.TrimSpace(key)]
	if !ok {
		return fmt.Errorf("%q is not operator-writable", key)
	}
	_, err := spec.apply(cfg, raw)
	return err
}

// DescribeWritableSetting returns the human-facing description of a writable key.
func DescribeWritableSetting(key string) (string, bool) {
	spec, ok := writableSettings[strings.TrimSpace(key)]
	if !ok {
		return "", false
	}
	return spec.describe, true
}

// ApplyInstanceSettings overlays stored rows onto an env-resolved Config.
//
// Precedence for a writable key is database > env > compiled default. A rejected value does NOT fall back
// to some other stored value or get clamped into range — it leaves the env/default value in place and says
// why, because a silently clamped setting is a setting the UI will misreport.
//
// Never returns an error: one bad row must not stop the gateway booting, and the outcomes carry everything
// the caller needs to make the situation loud.
func ApplyInstanceSettings(cfg Config, stored map[string]string) (Config, []SettingOutcome) {
	outcomes := make([]SettingOutcome, 0, len(stored))
	for _, key := range sortedKeys(stored) {
		raw := stored[key]
		spec, writable := writableSettings[key]
		if !writable {
			outcomes = append(outcomes, SettingOutcome{Key: key, Reason: ReasonNotWritable, Detail: fmt.Sprintf(
				"not operator-writable, so it is IGNORED; this deployment's writable keys are %s",
				strings.Join(WritableSettingKeys(), ", "))})
			continue
		}
		next, err := spec.apply(cfg, raw)
		if err != nil {
			outcomes = append(outcomes, SettingOutcome{Key: key, Reason: ReasonInvalidValue, Detail: fmt.Sprintf(
				"stored value rejected (%v); the env/default value stays in effect", err)})
			continue
		}
		cfg = next
		reason, detail := ReasonApplied, "applied"
		// Say so when a saved value is overriding something the operator exported, or the env var looks
		// inert and the reason is invisible.
		if spec.envVar != "" && strings.TrimSpace(os.Getenv(spec.envVar)) != "" {
			reason = ReasonShadowsEnv
			detail = fmt.Sprintf("applied, SHADOWING %s — reset this setting to let the environment win", spec.envVar)
		}
		outcomes = append(outcomes, SettingOutcome{Key: key, Applied: true, Reason: reason, Detail: detail})
	}
	return cfg, outcomes
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// --- the locked side of the catalog -------------------------------------------------------------------

// Reasons a setting is not operator-writable. These are DISPLAY explanations, not the enforcement: a key
// is writable only by being present in writableSettings, so a floor missing from the list below is still
// locked — it is merely invisible, which is a UI gap and never a security one.
const (
	LockSecurityFloor = "security floor — changing it at runtime could widen the trust boundary"
	LockBootTime      = "set at boot — restart to change"
)

// LockedSetting is a value the Admin surface may DISPLAY but never change.
type LockedSetting struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	EnvVar string `json:"env_var"`
	// Value is the effective value, or for a Secret the words "configured" / "not configured" — never the
	// secret itself. The Admin surface is reachable by anyone who reaches the Admin surface; echoing a
	// passcode back to it would turn a read of the settings page into credential disclosure.
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
	// Reason is the CATEGORY, shared by many rows ("security floor", "set at boot"). Note is what is
	// specific to this one.
	//
	// They were one string. Every row then carried the same sentence, the surface printed it fourteen times
	// and truncated it, and the one part that differed — the parenthetical — was the part that got cut.
	// Splitting here means the surface can state the category once and show only what varies.
	Reason string `json:"reason"`
	Note   string `json:"note,omitempty"`
}

// configured renders a secret's presence without revealing it.
func configured(value string) string {
	if strings.TrimSpace(value) == "" {
		return "not configured"
	}
	return "configured"
}

// LockedSettings returns the deployment values an operator may see but not edit, so the Admin surface can
// be explicit about what it cannot change rather than simply omitting it. Omission reads as "this does not
// exist"; a locked row with its env var named reads as "change it where it is actually set".
func LockedSettings(cfg Config) []LockedSetting {
	return []LockedSetting{
		{Key: "audience", Label: "Answer audience", EnvVar: "PATRONUS_AUDIENCE", Value: cfg.Audience,
			Reason: LockSecurityFloor, Note: "it gates contact-PII redaction and fails closed"},
		{Key: "network_zone", Label: "Network zone", EnvVar: "PATRONUS_NETWORK_ZONE", Value: cfg.NetworkZone,
			Reason: LockSecurityFloor},
		{Key: "bind_address", Label: "Bind address", EnvVar: "PATRONUS_BIND_ADDRESS", Value: cfg.BindAddress,
			Reason: LockSecurityFloor, Note: "the Admin surface hosts a real PTY, so this stays on loopback"},
		{Key: "admin_passcode", Label: "Admin passcode", EnvVar: "PATRONUS_ADMIN_PASSCODE",
			Value: configured(cfg.AdminPasscode), Secret: true, Reason: LockSecurityFloor},
		{Key: "admin_trusted_cidrs", Label: "Admin trusted CIDRs", EnvVar: "PATRONUS_ADMIN_TRUSTED_CIDRS",
			Value: strings.Join(cfg.AdminTrustedCIDRs, ", "), Reason: LockSecurityFloor},
		{Key: "extra_allowed_origins", Label: "Extra allowed origins", EnvVar: "PATRONUS_EXTRA_ALLOWED_ORIGINS",
			Value: strings.Join(cfg.ExtraAllowedOrigins, ", "), Reason: LockSecurityFloor},
		{Key: "worker_auth_token", Label: "Worker auth token", EnvVar: "PATRONUS_WORKER_AUTH_TOKEN",
			Value: configured(cfg.WorkerAuthToken), Secret: true, Reason: LockSecurityFloor},
		{Key: "obs_socket", Label: "Observability socket", EnvVar: "PATRONUS_OBS_SOCKET", Value: cfg.ObsSocket,
			Reason: LockSecurityFloor, Note: "an operator must not be able to silence their own audit trail"},
		{Key: "sqlite_path", Label: "Gateway database", EnvVar: "PATRONUS_SQLITE_PATH", Value: cfg.SQLitePath,
			Reason: LockSecurityFloor, Note: "it holds these very settings"},
		{Key: "corpus_root", Label: "Corpus root", EnvVar: "PATRONUS_CORPUS_ROOT", Value: cfg.CorpusRoot,
			Reason: LockSecurityFloor, Note: "a containment root editable through the thing it contains is none"},

		{Key: "answer_model", Label: "Answer model", EnvVar: "PATRONUS_OLLAMA_CHAT_MODEL",
			Value: cfg.OllamaChatModel, Reason: LockBootTime},
		{Key: "embed_model", Label: "Embedding model", EnvVar: "PATRONUS_GO_RAG_EMBED_MODEL",
			Value: cfg.GoRAGEmbedModel, Reason: LockBootTime, Note: "it must match the corpus's own stamp"},
		{Key: "reflex_model", Label: "Reflex model", EnvVar: "PATRONUS_REFLEX_MODEL", Value: cfg.ReflexModel,
			Reason: LockBootTime},
		// The VALUE here is whatever is actually in force, which since the corpus registry shipped is usually
		// the registry's resolved path rather than this variable's. The UI prints env_var directly under the
		// label, so the reason has to say that outright — a registry-chosen path displayed under an
		// environment variable's name, with no further explanation, would misattribute it.
		{Key: "corpus_snapshot", Label: "Corpus snapshot (primary)", EnvVar: "PATRONUS_GO_RAG_SNAPSHOT",
			Value: cfg.GoRAGSnapshot, Reason: LockBootTime,
			Note: "the corpus registry chooses the path in force and seeds from this variable on first boot; " +
				"setting it to \"off\" forces the Python worker and the registry is not consulted"},
	}
}

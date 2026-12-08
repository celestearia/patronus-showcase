// Resolving the corpus registry at boot: seed it on first run, then let it say which corpus answers.
//
// BUSINESS PURPOSE: this is where two environment path strings stop being the gateway's only notion of a
// corpus. It runs at the composition point, before any client is built, and hands pkg/gorag the paths the
// registry names rather than the ones the environment happened to hold.
//
// COMPATIBILITY IS THE POINT OF THE SEEDING. An existing install must answer identically the first time it
// boots with this code: the registry seeds itself from the very environment values that were already in
// force, so the paths it resolves on first boot are the paths that were used on the last one. If the
// registry ever changes an answer on a fresh upgrade, it is broken.
//
// TWO FLOORS THE REGISTRY DOES NOT OVERRIDE, both deliberate:
//   - An explicit "off" is a kill switch. PATRONUS_GO_RAG_SNAPSHOT=off forces the Python worker and
//     PATRONUS_EMAILS_SNAPSHOT=off disables the email tier; a database row must not revive a path an
//     operator switched off from the shell, or the off switch is not one.
//   - Every path resolves inside cfg.CorpusRoot, which is env-only.
//
// WHEN THE ENVIRONMENT AND THE REGISTRY DISAGREE the registry wins — it is the administered surface, and
// the whole point is that a change made in the Admin UI takes effect. But the disagreement is ANNOUNCED on
// both channels, because "I set the env var and it served something else" is exactly the kind of silent
// override that takes an afternoon to find.
//
// CRITICALITY: HIGH — this decides which corpus every answer is grounded in.
// DEPENDENCIES: pkg/corpus (vocabulary + probing), pkg/storage (rows), pkg/obs (events).
package server

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"strings"

	"patronus/pkg/config"
	"patronus/pkg/corpus"
	"patronus/pkg/obs"
	"patronus/pkg/storage"
)

// Seed ids are fixed rather than derived from the filenames they point at: a derived id changes when the
// path does, and an id is the stable handle the Admin surface and the audit trail both refer to.
const (
	seedPrimaryID    = "corpus-docs"
	seedEscalationID = "corpus-email"
)

// resolveCorpora seeds the registry when it is empty, then returns cfg with the corpus paths the registry
// names. A registry that cannot be read, or that holds nothing usable, leaves cfg exactly as it was — the
// environment remains a working fallback, so no failure here can stop the gateway from answering.
func resolveCorpora(cfg config.Config, store *storage.SQLiteChatSessionStore) config.Config {
	if store == nil {
		return cfg // the NewWithRuntime test paths, and a degraded boot: env + defaults, as before
	}
	ctx := context.Background()

	rows, err := store.Corpora(ctx)
	if err != nil {
		obs.Error(ctx, "subsystem.state",
			obs.Enum("component", "corpus_registry"),
			obs.Enum("state", "unavailable"),
			obs.Err(err),
		)
		log.Printf("gateway: corpus registry unreadable (%v); using the environment's corpus paths", err)
		return cfg
	}
	if len(rows) == 0 {
		rows = seedRegistry(ctx, cfg, store)
	}

	refs := make([]corpus.Ref, 0, len(rows))
	for _, row := range rows {
		refs = append(refs, corpus.Ref{
			ID: row.ID, Label: row.Label, Path: row.Path,
			Role: corpus.Role(row.Role), Kind: corpus.Kind(row.Kind),
		})
	}
	// Probe EVERY row, not just the ones that will serve: an operator looking at the console after a failed
	// refresh needs to see the corpus that went bad even when it is parked as inactive.
	for _, ref := range refs {
		status := corpus.Probe(cfg.CorpusRoot, ref, cfg.GoRAGEmbedModel)
		announceCorpus(ctx, status)
	}

	cfg.GoRAGSnapshot = corpusPathFor(ctx, cfg.CorpusRoot, refs, corpus.RolePrimary,
		cfg.GoRAGSnapshot, "PATRONUS_GO_RAG_SNAPSHOT")
	cfg.EmailsSnapshot = corpusPathFor(ctx, cfg.CorpusRoot, refs, corpus.RoleEscalation,
		cfg.EmailsSnapshot, "PATRONUS_EMAILS_SNAPSHOT")
	return cfg
}

// corpusPathFor returns the resolved path of the corpus holding role, or envPath unchanged when the
// registry has nothing to say.
func corpusPathFor(ctx context.Context, root string, refs []corpus.Ref, role corpus.Role, envPath, envVar string) string {
	// An explicit "off" is a kill switch, so the registry is not consulted at all for that slot.
	if strings.EqualFold(strings.TrimSpace(envPath), "off") {
		log.Printf("gateway: %s=off — the corpus registry's %s row is not consulted", envVar, role)
		return envPath
	}
	ref, ok := withRole(refs, role)
	if !ok {
		return envPath // no row for this slot: the email tier is simply absent, or boot falls back to the worker
	}
	resolved, err := corpus.ResolvePath(root, ref.Path)
	if err != nil {
		obs.Warn(ctx, "corpus.ignored",
			obs.Enum("corpus_id", ref.ID),
			obs.Enum("corpus_role", string(role)),
			obs.Enum("reason", string(corpus.ReasonOutsideRoot)),
		)
		log.Printf("gateway: corpus %q (%s) ignored: %v; using %s", ref.ID, role, err, envVar)
		return envPath
	}
	if envPath != "" && !samePath(root, envPath, resolved) {
		// Not an error — the registry is the administered surface and is meant to win. But an operator who
		// set the env var deliberately must be able to see that something else overrode it.
		obs.Warn(ctx, "corpus.overrides_env",
			obs.Enum("corpus_id", ref.ID),
			obs.Enum("corpus_role", string(role)),
			obs.Path(resolved),
		)
		log.Printf("gateway: corpus registry overrides %s: serving %s as %s (registry row %q)",
			envVar, resolved, role, ref.ID)
	}
	return resolved
}

// samePath reports whether an env path and an already-resolved registry path name the same file, so an
// agreement between the two is not announced as an override. A relative env path is resolved against the
// same root the registry uses, which is how the seeded defaults compare equal on the first boot.
func samePath(root, envPath, resolved string) bool {
	envResolved, err := corpus.ResolvePath(root, envPath)
	if err != nil {
		return false
	}
	return envResolved == resolved
}

// seedRegistry writes the rows an existing install was already using, and returns what the registry holds
// afterwards. Every failure path returns no rows, which leaves the caller on the environment's paths.
func seedRegistry(ctx context.Context, cfg config.Config, store *storage.SQLiteChatSessionStore) []storage.CorpusRow {
	seeds := []storage.CorpusRow{}
	if path := strings.TrimSpace(cfg.GoRAGSnapshot); path != "" && !strings.EqualFold(path, "off") {
		seeds = append(seeds, storage.CorpusRow{
			ID: seedPrimaryID, Label: "Documents and cases", Path: path,
			Role: string(corpus.RolePrimary), Kind: string(corpus.KindDocs),
		})
	}
	if path := strings.TrimSpace(cfg.EmailsSnapshot); path != "" && !strings.EqualFold(path, "off") {
		seeds = append(seeds, storage.CorpusRow{
			ID: seedEscalationID, Label: "Email correspondence", Path: path,
			Role: string(corpus.RoleEscalation), Kind: string(corpus.KindEmail),
		})
	}
	if len(seeds) == 0 {
		return nil // nothing configured to seed FROM; the registry stays empty and boot behaves as today
	}
	// Check the set before writing it: the storage layer's unique indexes would catch a cardinality error,
	// but as an opaque constraint violation rather than a sentence naming the rule.
	refs := make([]corpus.Ref, 0, len(seeds))
	for _, seed := range seeds {
		refs = append(refs, corpus.Ref{
			ID: seed.ID, Label: seed.Label, Path: seed.Path,
			Role: corpus.Role(seed.Role), Kind: corpus.Kind(seed.Kind),
		})
	}
	if err := corpus.ValidateSet(refs); err != nil {
		obs.Error(ctx, "corpus.seed_failed", obs.Enum("reason", "invalid_set"))
		log.Printf("gateway: refusing to seed the corpus registry: %v", err)
		return nil
	}
	if err := store.SeedCorpora(ctx, seeds); err != nil {
		if errors.Is(err, storage.ErrCorporaAlreadySeeded) {
			// Another process won the race. Re-read rather than reporting a failure: the registry is seeded,
			// which is the outcome this function wanted.
			rows, readErr := store.Corpora(ctx)
			if readErr == nil {
				return rows
			}
		}
		obs.Error(ctx, "corpus.seed_failed", obs.Enum("reason", "write_failed"), obs.Err(err))
		log.Printf("gateway: could not seed the corpus registry (%v); using the environment's corpus paths", err)
		return nil
	}
	log.Printf("gateway: corpus registry seeded from the environment (%d corpora); which corpus answers is unchanged",
		len(seeds))
	rows, err := store.Corpora(ctx)
	if err != nil {
		return nil
	}
	return rows
}

// announceCorpus puts one probe result on both channels: a token-only event for the console's filters, and
// prose on stderr for the operator. An UNAVAILABLE corpus is a warning, never a boot failure — a gateway
// that still answers from the corpus it has beats one that will not start.
func announceCorpus(ctx context.Context, status corpus.Status) {
	attrs := []slog.Attr{
		obs.Enum("corpus_id", status.ID),
		obs.Enum("corpus_role", string(status.Role)),
		obs.Enum("corpus_kind", string(status.Kind)),
		obs.Enum("reason", string(status.Reason)),
	}
	if status.Available {
		obs.Info(ctx, "corpus.available", attrs...)
		log.Printf("gateway: corpus %q (%s/%s): %s", status.ID, status.Role, status.Kind, status.Detail)
		return
	}
	obs.Warn(ctx, "corpus.unavailable", attrs...)
	log.Printf("gateway: corpus %q (%s/%s) UNAVAILABLE — %s", status.ID, status.Role, status.Kind, status.Detail)
}

// withRole is corpus.Primary / corpus.Escalation generalised over the role, kept here because the registry
// resolution is the only caller that needs it parameterised.
func withRole(refs []corpus.Ref, role corpus.Role) (corpus.Ref, bool) {
	switch role {
	case corpus.RolePrimary:
		return corpus.Primary(refs)
	case corpus.RoleEscalation:
		return corpus.Escalation(refs)
	}
	return corpus.Ref{}, false
}

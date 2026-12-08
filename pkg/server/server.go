// Package server composes the Patronus Go gateway HTTP server.
//
// Business purpose: provide the single browser-exposed backend entrypoint for
// Chat and Admin traffic.
// Criticality: HIGH - this is the enforcement point for request identity, routing,
// security headers, and future Chat/Admin authorization.
// Interconnections: composes config, api handlers, httpx middleware, CORS + CSP +
// recovery middleware, the RAG worker runtime, and Ollama status.
package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"net/url"
	"os"
	"patronus/pkg/api"
	"patronus/pkg/authz"
	"patronus/pkg/cache"
	"patronus/pkg/cleaner"
	"patronus/pkg/config"
	"patronus/pkg/gorag"
	"patronus/pkg/httpx"
	"patronus/pkg/llm"
	"patronus/pkg/obs"
	"patronus/pkg/storage"
)

// New builds the gateway handler tree (production wiring; drops the shutdown closer).
//
// The Chat runtime is the RAG worker (grounded answers from the corpus with citations), NOT a raw
// Ollama call — that is what keeps responses tied to the scraped case data. Ollama is kept only as
// the health/status checker for the configured chat model.
func New(cfg config.Config) http.Handler {
	handler, _ := NewWithShutdown(cfg)
	return handler
}

// NewWithShutdown builds the production handler and returns a closer that releases owned resources
// (the SQLite store), so main can shut down gracefully. Tests use New / NewWithRuntime*.
func NewWithShutdown(cfg config.Config) (http.Handler, func() error) {
	// Open the store and resolve persisted settings BEFORE anything is built from cfg. Only the SQLite
	// path is needed to get here (a locked floor, so it can never itself be overridden), and every client
	// below captures values out of cfg — build them first and a future writable key would apply to some
	// consumers and silently not others.
	store := openStore(cfg)
	boot := cfg // the env+defaults baseline: what a reset falls back to, and what a saved value overlays
	cfg = resolveConfig(cfg, store)
	// The corpus registry resolves here, in the same window and for the same reason: selectChatRuntime
	// below captures the snapshot paths out of cfg, so a registry consulted any later would be a registry
	// that applied to the admin surface's reporting and not to the corpus actually being searched.
	cfg = resolveCorpora(cfg, store)

	ollamaClient := llm.NewOllamaClient(cfg.OllamaEndpoint, &http.Client{Timeout: cfg.RequestTimeout})
	// RAG retrieval + generation is slower than an edge request, so give the worker its own,
	// more generous timeout rather than the 30s edge default.
	workerRuntime := llm.NewWorkerRuntime(cfg.WorkerEndpoint, cfg.WorkerAuthToken, &http.Client{Timeout: 2 * time.Minute})
	stopSweeper := startRetentionSweeper(store) // background cold-storage retention (no-op if store is nil)
	handler := buildHandler(cfg, boot, selectChatRuntime(cfg, workerRuntime), ollamaClient, store)
	closeOwned := closeStore(store)
	return handler, func() error {
		stopSweeper() // stop the sweep loop BEFORE closing the store it writes to
		return closeOwned()
	}
}

// selectChatRuntime returns the Go-native RAG runtime when PATRONUS_GO_RAG_SNAPSHOT is set and loads,
// else the worker path. A bad snapshot logs and falls back rather than taking down chat — the worker is
// always a safe default. Off by default (empty flag).
func selectChatRuntime(cfg config.Config, worker llm.ChatRuntime) llm.ChatRuntime {
	if cfg.GoRAGSnapshot == "" || strings.EqualFold(cfg.GoRAGSnapshot, "off") {
		return worker // explicit opt-out
	}
	runtime, err := gorag.New(cfg.GoRAGSnapshot, cfg.OllamaEndpoint, cfg.GoRAGEmbedModel, cfg.OllamaChatModel,
		cfg.CondenseModel, cfg.ClassifierModel, cfg.JailbreakModel, cfg.ReflexModel, cfg.ReflexEndpoint, cfg.ReflexTimeout,
		cfg.WorkerEndpoint, cfg.WorkerAuthToken, cfg.RerankEnabled, cfg.AnswerThink, cfg.AnswerNumPredict)
	if err != nil {
		// Missing/unreadable snapshot (e.g. a fresh deploy before the first export) — fall back rather
		// than failing. The worker is always a safe query path.
		log.Printf("gateway: Go RAG snapshot %q unavailable (%v); serving chat from the Python worker", cfg.GoRAGSnapshot, err)
		return worker
	}
	log.Printf("gateway: chat served by the Go-native RAG (pkg/gorag) from %s", cfg.GoRAGSnapshot)
	// Deployment audience: internal keeps contact PII (email/phone) in answers; external/customer scrubs it
	// (fail-closed default). Logged so an operator can see which mode a deploy booted in.
	runtime.SetContactPIIAllowed(cfg.AllowContactPII())
	log.Printf("gateway: audience=%q contact_pii_allowed=%v", cfg.Audience, cfg.AllowContactPII())
	runtime.SetHierTextK(cfg.HierTextK) // spike_29 §7.1: tunable context budget (PATRONUS_HIER_TEXT_K; 0 = default 8)
	if cfg.HierTextK > 0 {
		log.Printf("gateway: hier_text_k=%d (context budget override)", cfg.HierTextK)
	}
	// Attach the SEPARATE email fallback corpus (escalated to only on a docs+cases refusal). Fail-open: a
	// missing/unreadable emails snapshot just disables the email tier — the primary corpus is unaffected.
	if cfg.EmailsSnapshot != "" && !strings.EqualFold(cfg.EmailsSnapshot, "off") {
		if err := runtime.LoadEmailCorpus(cfg.EmailsSnapshot, cfg.GoRAGEmbedModel); err != nil {
			log.Printf("gateway: email fallback corpus %q unavailable (%v); serving without an email tier", cfg.EmailsSnapshot, err)
		} else {
			log.Printf("gateway: email fallback corpus attached from %s (escalated to only on a docs+cases miss)", cfg.EmailsSnapshot)
		}
	}
	return runtime
}

// NewWithRuntime builds the gateway handler tree with an injectable chat runtime.
func NewWithRuntime(cfg config.Config, chatRuntime llm.ChatRuntime) http.Handler {
	store := openStore(cfg)
	return buildHandler(resolveCorpora(resolveConfig(cfg, store), store), cfg, chatRuntime, nil, store)
}

// NewWithRuntimeAndStatus builds the gateway handler tree with injectable runtime dependencies.
func NewWithRuntimeAndStatus(cfg config.Config, chatRuntime llm.ChatRuntime, statusChecker llm.ModelStatusChecker) http.Handler {
	store := openStore(cfg)
	return buildHandler(resolveConfig(cfg, store), cfg, chatRuntime, statusChecker, store)
}

// localNetworkZone is the loopback-only default posture; any other zone implies a wider blast radius
// (TLS, LAN, Admin) and tightens cookie + metadata-disclosure policy.
const localNetworkZone = "strict"

func isLocalZone(cfg config.Config) bool { return cfg.NetworkZone == localNetworkZone }

// boot is the env+defaults config BEFORE persisted settings were applied; only the Admin settings
// surface needs it, to show what is saved versus what is running.
func buildHandler(cfg, boot config.Config, chatRuntime llm.ChatRuntime, statusChecker llm.ModelStatusChecker, store *storage.SQLiteChatSessionStore) http.Handler {
	// The auth gate owns the cookie policy as a FIELD rather than installing it into package state, so
	// two gateways in one process (which is every test file here) cannot share one policy. `store` is a
	// nil-able pointer, so hand it a genuinely nil reader when it failed to open: that makes the gate
	// refuse everyone, which is the fail-closed direction for a missing session store.
	gate := api.NewAuthGate(authSessionReader(store), !isLocalZone(cfg))
	mux := http.NewServeMux()
	if chatRuntime == nil {
		chatRuntime = api.UnavailableChatRuntime{}
	}
	// Announce retrieval-tier state down the EVENT channel, so the console can show what is actually live
	// without the observability daemon needing any way to reach back into the gateway. One pipe, one
	// direction. A subsystem is wired or not for the process's lifetime, so a restart re-announces and
	// there is nothing to poll.
	if goRuntime, ok := chatRuntime.(*gorag.Runtime); ok {
		goRuntime.EmitSubsystems(context.Background())
	}

	// One semantic response cache for the gateway: the chat path checks/stores it, the user-settings handler
	// governs it (size/retention/purge). Starts on sensible defaults; the user's saved prefs reconfigure it.
	responseCache := responseCacheFor(cfg)
	if responseCache == nil {
		log.Print("gateway: semantic response cache DISABLED (PATRONUS_RESPONSE_CACHE=off) — every question is generated")
	}
	// /healthz stays genuinely public: it is a liveness probe, and it no longer mints or publishes an
	// identity (it used to do both, so a monitoring check created an account-shaped id as a side effect).
	mux.HandleFunc("/healthz", api.Health(statusChecker, cfg.OllamaChatModel))

	// The auth routes are PUBLIC in the routing sense -- they have to be reachable before a session
	// exists -- and must NOT sit under /api/v1/admin/, or admin_guard.go would refuse them off-loopback
	// and `make SERVE-LAN` could not sign in. login and claim are additionally the only unauthenticated
	// routes that accept a credential, which is why httpx's limiter covers them.
	authHandler := api.NewAuthHandler(gate, authUserStore(store), api.NewClaimPasscode(cfg.AdminPasscode))
	mux.HandleFunc("POST /api/v1/auth/login", authHandler.HandleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", authHandler.HandleLogout)
	mux.HandleFunc("POST /api/v1/auth/claim", authHandler.HandleClaim)
	// Deliberately not behind RequireUser: the login screen calls it to choose between a sign-in form
	// and a claim form, and a 401 would make an expected state look like an error.
	mux.HandleFunc("GET /api/v1/auth/session", authHandler.HandleSession)
	// The ONE route a session with a handover password may reach — it is the route that fixes that
	// condition, so RequireUser (which refuses such a session) would make the condition unfixable.
	// Every other route uses RequireUser, so the exemption is opt-in and visible right here.
	mux.HandleFunc("POST /api/v1/auth/password",
		gate.RequireUserEvenWithATemporaryPassword(authHandler.HandleChangePassword))

	// EVERYTHING BELOW REQUIRES A SIGNED-IN USER, Chat included (ADR-0017 decision 1).
	//
	// chat.use and entity.disclose are enforced here for the first time. Both have been defined in
	// pkg/authz and granted to the User role since the role catalog was written, and checked NOWHERE --
	// a documented capability with no implementation. Now that there is a user to carry a role, they can
	// be real, so they are.
	chatOnly := func(h http.HandlerFunc) http.HandlerFunc {
		return gate.RequireUser(permissionResolverFor(store).RequirePermission(authz.PermChatUse, h))
	}
	mux.HandleFunc("/api/chat", chatOnly(api.Chat(chatRuntime, cfg.OllamaChatModel, newChatPersistence(store), responseCache)))
	mux.HandleFunc("POST /api/chat/sessions", chatOnly(api.CreateChatSession(newChatSessionStore(store))))
	// Server-side session browser: list the user's chats + load one's messages, so a chat survives a cleared
	// browser -- and now a changed browser too, because the rows belong to the user rather than a cookie.
	mux.HandleFunc("GET /api/chat/sessions", chatOnly(api.ListChatSessions(newChatPersistence(store))))
	mux.HandleFunc("GET /api/chat/sessions/{id}/messages", chatOnly(api.ChatSessionMessages(newChatPersistence(store))))
	// Cold-storage status + banner dismissal for one owned session (drives the "restored from cold storage"
	// banner + reopen). Path-param routes, method-scoped; distinct from the exact /api/chat/sessions above.
	mux.HandleFunc("GET /api/chat/sessions/{id}", chatOnly(api.ChatSessionStatus(newChatPersistence(store))))
	mux.HandleFunc("POST /api/chat/sessions/{id}/dismiss-notice", chatOnly(api.DismissChatSessionNotice(newChatPersistence(store))))
	// Durable delete + archive for one owned session, so the session browser's actions survive a reload.
	mux.HandleFunc("DELETE /api/chat/sessions/{id}", chatOnly(api.DeleteChatSessionHandler(newChatPersistence(store))))
	mux.HandleFunc("POST /api/chat/sessions/{id}/archive", chatOnly(api.ArchiveChatSession(newChatPersistence(store))))
	mux.HandleFunc("/api/entity", gate.RequireUser(
		permissionResolverFor(store).RequirePermission(authz.PermEntityDisclose,
			api.DiscloseEntity(newEntityDiscloser(chatRuntime)))))
	// Figure images and source documents are authenticated but NOT permission-gated beyond that: they
	// serve corpus content, and an unauthenticated caller could otherwise read a cited document by
	// guessing a doc id. They carry no permission of their own because none exists for "read the corpus"
	// -- inventing one here would be a vocabulary change dressed up as a route change.
	mux.HandleFunc("/api/asset", gate.RequireUser(api.Asset(cfg.WorkerEndpoint, cfg.WorkerAuthToken, cfg.AssetDir)))
	mux.HandleFunc("/api/document", gate.RequireUser(
		api.Document(cfg.WorkerEndpoint, cfg.WorkerAuthToken, documentDir(cfg.AssetDir), documentResolver(chatRuntime))))

	// Admin + user-settings surface. Privileged routes mount behind RequireUser and then the permission
	// they name, driven by the signed-in user's role and failing closed without one. Without this block
	// every route below fell through to the catch-all.
	registerAdminAndUserRoutes(mux, cfg, boot, gate, store, responseCache)

	mux.HandleFunc("/", indexOrNotFound(cfg))

	limiter := httpx.DefaultLimiter()

	// Outermost first: request id (so everything below can tag it) -> access log -> recover -> security
	// headers -> rate limiter -> CORS -> admin network guard (loopback-only for /api/v1/admin/*) -> routing.
	//
	// The access log sits INSIDE WithRequestID because it needs the id, and OUTSIDE withRecover so a
	// recovered panic still produces an access line carrying the 500 the client actually received — the
	// request that fails is the one most worth having a record of.
	return httpx.WithRequestID(withAccessLog(mux, withRecover(withSecurityHeaders(limiter.Middleware(withCORS(cfg, withAdminNetworkGuard(cfg, mux)))))))
}

// responseCacheFor returns the semantic response cache, or a NIL INTERFACE when it is switched off.
//
// The nil must be UNTYPED. Returning a (*cache.SemanticCache)(nil) would produce a non-nil interface
// holding a nil pointer, every `cache != nil` guard in the chat handler would still pass, and the first
// question would panic on the nil receiver — verified: Configure on a nil *SemanticCache dereferences.
// Returning the zero interface is what makes "disabled" mean disabled.
func responseCacheFor(cfg config.Config) api.ResponseCache {
	if !cfg.ResponseCacheEnabled {
		return nil
	}
	return cache.DefaultSemanticCache()
}

// adminRoute is one entry in the admin surface's DECLARED route table.
//
// BUSINESS PURPOSE: declaring the admin routes as data rather than as a run of mux.HandleFunc calls is
// what makes the network-guard invariant testable. withAdminNetworkGuard refuses every path under
// adminRoutePrefix from a non-local caller, but http.ServeMux does not expose its registered patterns —
// so an admin route accidentally mounted OUTSIDE that prefix (for instance at the /api/admin/settings/*
// spelling the Admin Settings design docs use) would silently bypass the guard, and only a reviewer
// could catch it. Patterns here are written out in full, NOT built from adminRoutePrefix, so the test
// that compares the two is a real check rather than a tautology.
// CRITICALITY: CRITICAL - the admin surface hosts a real PTY, so its network boundary is load-bearing.
// DEPENDS ON: adminRoutePrefix + withAdminNetworkGuard (admin_guard.go), api.PermissionResolver.
type adminRoute struct {
	// Method optionally scopes the route to one HTTP method (a Go 1.22 ServeMux pattern). EMPTY means any
	// method, which is what every route here did before the table existed. It is kept SEPARATE from Path
	// rather than folded into one "PATCH /api/v1/admin/..." pattern string on purpose: such a string does
	// NOT begin with adminRoutePrefix, so the guard invariant could no longer be checked as a plain prefix
	// test on a path, and the obvious test would reject a route that is in fact correctly guarded.
	Method string
	// Path is the route's URL path, and the thing the network guard actually inspects
	// (withAdminNetworkGuard reads request.URL.Path, not the registered pattern).
	Path string
	// Perm is the permission guarding the route. EMPTY marks an auth ENTRY POINT - reachable without
	// elevation because it is how a session escalates in the first place. An entry point is still behind
	// the network guard; the permission check is the only thing it skips.
	Perm    authz.Permission
	Handler http.HandlerFunc
}

// pattern renders the ServeMux registration string: "PATH" for any-method, "METHOD PATH" when scoped.
func (r adminRoute) pattern() string {
	if r.Method == "" {
		return r.Path
	}
	return r.Method + " " + r.Path
}

// adminRoutes declares every /api/v1/admin/* route with the permission that guards it. Grouped by
// subsystem for reading; ServeMux matches by pattern, so order carries no meaning.
// CRITICALITY: CRITICAL. DEPENDS ON: pkg/api handlers, pkg/authz permission vocabulary.
func adminRoutes(cfg, boot config.Config, resolver *api.PermissionResolver, store *storage.SQLiteChatSessionStore) []adminRoute {
	nav := api.NewAdminNavHandler(resolver)
	users := api.NewAdminUsersHandler(adminUserStore(store))
	cleanerHandler := api.NewAdminCleanerHandler("", cfg.OllamaEndpoint)
	// Per-gateway, not package-global: two gateways in one process (every test file) must not share this.
	cleanerHandler.SourceRoots = configuredSourceRoots(store)
	cleanerHandler.RemotePolicy = configuredRemotePolicy(store)
	cleanerHandler.RemoteCredential = configuredRemoteCredential(store)
	roles := api.NewAdminRolesHandler(roleStore(store))
	shell := api.NewShellHandler()
	settings := api.NewAdminSettingsHandler(instanceSettingStore(store), boot, cfg)
	// The posture card states what this gateway can reach; that is the live policy, not the compiled one.
	settings.RemotePolicy = configuredRemotePolicy(store)
	db := api.NewAdminDBHandler(sessionStoreReader(store), cfg.SQLitePath)
	corpora := api.NewAdminCorporaHandler(corpusRegistryReader(store), cfg.CorpusRoot, cfg.GoRAGEmbedModel)
	sources := api.NewAdminSourcesHandler(sourceActivationStore(store))
	storagePaths := api.NewAdminStorageHandler(storagePathStore(store),
		api.AllowedPathRoots, cfg.AssetDir, cfg.CorpusRoot, cfg.SQLitePath)
	// Its OWN Ollama client, with a short timeout on purpose: the admin page must render a verdict about a
	// hung Ollama rather than hang with it. The answer path's client keeps its generous budget.
	models := api.NewAdminModelsHandler(
		llm.NewOllamaClient(cfg.OllamaEndpoint, &http.Client{Timeout: 5 * time.Second}),
		cfg.OllamaEndpoint, modelRoles(cfg))
	worker, token := cfg.WorkerEndpoint, cfg.WorkerAuthToken

	return []adminRoute{
		// Navigation - the one entry point left. It REPORTS whether this user's role reaches the admin
		// surface, so gating it on admin.access would make it answer 403 instead of "no", and the Chat
		// shell could never decide whether to show the badge. /nav/escalate is gone with elevation.
		{Path: "/api/v1/admin/nav/launcher", Handler: nav.HandleLauncher},

		// Cleaner + corpus - cleanerHandler.run (Admin holds it, User does not).
		{Path: "/api/v1/admin/cleaner/status", Perm: authz.PermCleanerRun, Handler: cleanerHandler.HandleStatus},
		{Path: "/api/v1/admin/cleaner/corpus", Perm: authz.PermCleanerRun, Handler: api.CorpusStats(worker, token)},
		{Path: "/api/v1/admin/cleaner/reingest", Perm: authz.PermCleanerRun, Handler: api.Reingest(worker, token)},
		{Path: "/api/v1/admin/cleaner/reingest/status", Perm: authz.PermCleanerRun, Handler: api.ReingestStatus(worker, token)},
		{Path: "/api/v1/admin/cleaner/reingest/logs", Perm: authz.PermCleanerRun, Handler: api.ReingestLogs(worker, token)},
		{Path: "/api/v1/admin/cleaner/salesforce", Perm: authz.PermCleanerRun, Handler: cleanerHandler.HandleSalesforce},
		{Path: "/api/v1/admin/cleaner/parse", Perm: authz.PermCleanerRun, Handler: cleanerHandler.HandleParse},
		{Path: "/api/v1/admin/cleaner/batch", Perm: authz.PermCleanerRun, Handler: cleanerHandler.HandleBatch},
		// Upload is cleaner.run like its siblings: it puts documents where the cleaner reads them, which is the
		// first half of the same job. Declared here so the network-guard and permission-pinning invariants in
		// admin_route_table_test.go cover the one route that writes operator-supplied bytes to disk.
		{Path: "/api/v1/admin/cleaner/upload", Perm: authz.PermCleanerRun, Handler: cleanerHandler.HandleUpload},
		{Path: "/api/v1/admin/cleaner/browse", Perm: authz.PermCleanerRun, Handler: cleanerHandler.HandleBrowse},

		// Operator shell - a real interactive PTY on the gateway host, so admin.access and nothing less.
		// The gateway is loopback/trusted-network only by design; this is RCE by design.
		{Path: "/api/v1/admin/shell/stream", Perm: authz.PermAdminAccess, Handler: shell.HandleStream},
		{Path: "/api/v1/admin/shell/input", Perm: authz.PermAdminAccess, Handler: shell.HandleInput},
		{Path: "/api/v1/admin/shell/resize", Perm: authz.PermAdminAccess, Handler: shell.HandleResize},

		// Gateway database health - read-only.
		{Path: "/api/v1/admin/db", Perm: authz.PermAdminAccess, Handler: db.HandleDB},
		{Path: "/api/v1/admin/corpora", Perm: authz.PermCorpusManage, Handler: corpora.HandleCorpora},
		{Path: "/api/v1/admin/sources", Perm: authz.PermCorpusManage, Handler: sources.HandleSources},
		{Path: "/api/v1/admin/sources/activate", Perm: authz.PermCorpusManage, Handler: sources.HandleActivate},
		{Path: "/api/v1/admin/storage", Perm: authz.PermCorpusManage, Handler: storagePaths.HandleStorage},
		{Path: "/api/v1/admin/storage/add", Perm: authz.PermCorpusManage, Handler: storagePaths.HandleAdd},
		{Path: "/api/v1/admin/storage/remove", Perm: authz.PermCorpusManage, Handler: storagePaths.HandleRemove},

		// Model health - read-only, so reaching the Admin surface is enough.
		{Path: "/api/v1/admin/models", Perm: authz.PermAdminAccess, Handler: models.HandleModels},

		// Instance settings - settings.instance. Flat POST paths rather than the design doc's PATCH/DELETE,
		// to match the roles endpoints beside them: one convention on one surface beats matching a doc.
		{Path: "/api/v1/admin/settings", Perm: authz.PermSettingsInstance, Handler: settings.HandleList},
		{Path: "/api/v1/admin/settings/set", Perm: authz.PermSettingsInstance, Handler: settings.HandleSet},
		{Path: "/api/v1/admin/settings/reset", Perm: authz.PermSettingsInstance, Handler: settings.HandleReset},

		// Roles & access management - roles.manage (Admin only).
		{Path: "/api/v1/admin/roles", Perm: authz.PermRolesManage, Handler: roles.HandleList},
		{Path: "/api/v1/admin/roles/create", Perm: authz.PermRolesManage, Handler: roles.HandleCreate},
		{Path: "/api/v1/admin/roles/update", Perm: authz.PermRolesManage, Handler: roles.HandleUpdate},
		{Path: "/api/v1/admin/roles/delete", Perm: authz.PermRolesManage, Handler: roles.HandleDelete},

		// The user directory: the operator-to-role mapping the Access section used to say was missing.
		// roles.manage rather than a new permission, because assigning a role IS managing roles, and
		// adding a ninth permission to carry it would be a vocabulary change nobody asked for.
		{Path: "/api/v1/admin/users", Perm: authz.PermRolesManage, Handler: users.HandleList},
		{Path: "/api/v1/admin/users/create", Perm: authz.PermRolesManage, Handler: users.HandleCreate},
		{Path: "/api/v1/admin/users/{id}/update", Perm: authz.PermRolesManage, Handler: users.HandleUpdate},
		{Path: "/api/v1/admin/users/{id}/password", Perm: authz.PermRolesManage, Handler: users.HandleSetPassword},
		{Path: "/api/v1/admin/users/{id}/delete", Perm: authz.PermRolesManage, Handler: users.HandleDelete},
	}
}

// registerAdminAndUserRoutes mounts the admin surface and the FSE user-settings routes.
//
// BUSINESS PURPOSE: mount the Chat/Admin trust boundary. Admin routes come from the declared
// adminRoutes table, each wrapped in RequireUser and then the permission it names; permissions are
// driven by the signed-in user's ROLE and fail closed when identity or the role store is absent. The
// /api/v1/user/* routes are deliberately NOT admin routes - they are the FSE's own settings, so they
// need a session but no admin permission, and they sit outside the admin network guard.
//
// THE COMPOSITION ORDER IS LOAD-BEARING: RequireUser must be OUTSIDE RequirePermission, so identity is
// resolved before a role is asked for. RequirePermission denies outright when no user is in the context
// rather than assuming a default role, which is what makes the ordering an enforced invariant instead
// of a convention -- and TestEveryAdminRouteRequiresASignedInUser pins it from the outside.
// CRITICALITY: CRITICAL. DEPENDS ON: adminRoutes, api.AuthGate, api.PermissionResolver.
func registerAdminAndUserRoutes(mux *http.ServeMux, cfg, boot config.Config, gate *api.AuthGate, store *storage.SQLiteChatSessionStore, responseCache api.ResponseCache) {
	resolver := permissionResolverFor(store)

	for _, route := range adminRoutes(cfg, boot, resolver, store) {
		if route.Perm == "" {
			// An entry point: network-guarded and authenticated, but not permission-gated, because it
			// REPORTS a permission decision rather than acting on one.
			mux.HandleFunc(route.pattern(), gate.RequireUser(route.Handler))
			continue
		}
		mux.HandleFunc(route.pattern(), gate.RequireUser(resolver.RequirePermission(route.Perm, route.Handler)))
	}

	// The FSE's own settings, profile and threads. settings.manage is enforced here for the first time:
	// like chat.use, it has been in the User role and checked nowhere since the catalog was written.
	settings := api.NewUserSettingsHandler(store, responseCache)
	userRoute := func(h http.HandlerFunc) http.HandlerFunc {
		return gate.RequireUser(resolver.RequirePermission(authz.PermSettingsManage, h))
	}
	mux.HandleFunc("/api/v1/user/settings", userRoute(settings.HandleSettings))
	mux.HandleFunc("/api/v1/user/cache/purge", userRoute(settings.HandlePurgeCache))
	mux.HandleFunc("/api/v1/user/threads/bulk", userRoute(settings.HandleBulkThreadAction))
}

// permissionResolverFor builds a resolver over the role store.
//
// `store` is a nil-able pointer, so roleReader hands back a genuinely nil interface when it failed to
// open rather than a non-nil interface wrapping a nil pointer -- which is what makes the resolver's
// `== nil` fail-closed guard fire instead of panicking on first use.
func permissionResolverFor(store *storage.SQLiteChatSessionStore) *api.PermissionResolver {
	return api.NewPermissionResolver(roleReader(store))
}

// roleReader/roleStore return typed-nil-safe interfaces: when the SQLite store failed to open we must
// hand the API layer a genuinely nil interface so its `== nil` fail-closed guards trigger, rather than
// a non-nil interface wrapping a nil pointer (which would panic on first use).
func roleReader(store *storage.SQLiteChatSessionStore) api.RoleReader {
	if store == nil {
		return nil
	}
	return store
}

// authSessionReader, authUserStore and adminUserStore are the identity-layer twins of roleReader: when
// the SQLite store failed to open they return a genuinely nil interface, so the API layer's `== nil`
// guards fire instead of a non-nil interface wrapping a nil pointer panicking on first use. For the
// auth gate specifically, nil means "refuse everyone", which is the only safe reading of a gateway with
// no session store.
func authSessionReader(store *storage.SQLiteChatSessionStore) api.AuthSessionReader {
	if store == nil {
		return nil
	}
	return store
}

func authUserStore(store *storage.SQLiteChatSessionStore) api.AuthUserStore {
	if store == nil {
		return nil
	}
	return store
}

func adminUserStore(store *storage.SQLiteChatSessionStore) api.AdminUserStore {
	if store == nil {
		return nil
	}
	return store
}

// modelRoles maps configuration onto the JOBS Patronus needs a model for, so pkg/api never has to know
// which config field feeds which role. A role whose model is empty or "off" is reported as deliberately
// unconfigured rather than missing — the difference between "switched off" and "broken" is the whole point
// of the surface.
func modelRoles(cfg config.Config) []api.ModelRoleSpec {
	return []api.ModelRoleSpec{
		{Role: "answer", Model: cfg.OllamaChatModel},
		{Role: "embedder", Model: cfg.GoRAGEmbedModel},
		{Role: "reflex", Model: cfg.ReflexModel,
			OffNote: "disabled — the fragmented condense/clarify/jailbreak passes run instead (PATRONUS_REFLEX_MODEL)"},
		{Role: "condense", Model: cfg.CondenseModel},
		{Role: "clarify_classifier", Model: cfg.ClassifierModel},
		{Role: "jailbreak_classifier", Model: cfg.JailbreakModel,
			OffNote: "opt-in and off — the reflex screens threats instead (PATRONUS_JAILBREAK_MODEL enables it)"},
	}
}

func sessionStoreReader(store *storage.SQLiteChatSessionStore) api.SessionStoreReader {
	if store == nil {
		return nil
	}
	return store
}

func corpusRegistryReader(store *storage.SQLiteChatSessionStore) api.CorpusRegistryReader {
	if store == nil {
		return nil
	}
	return store
}

func sourceActivationStore(store *storage.SQLiteChatSessionStore) api.SourceActivationStore {
	if store == nil {
		return nil
	}
	return store
}

func storagePathStore(store *storage.SQLiteChatSessionStore) api.StoragePathStore {
	if store == nil {
		return nil
	}
	return store
}

// configuredRemotePolicy widens the outbound allow-list with the hosts an operator registered.
//
// IT ADDS TO THE DEFAULT RATHER THAN REPLACING IT, which is the opposite of how source roots work and
// deliberately so: a source root is a sandbox an operator may legitimately want to NARROW, while this is an
// SSRF guard where the shipped entries (Microsoft 365, SharePoint) are capability, not restriction. Removing
// them silently would break the document fetcher an operator never touched.
func configuredRemotePolicy(store *storage.SQLiteChatSessionStore) func() cleaner.HostPolicy {
	if store == nil {
		return nil
	}
	return func() cleaner.HostPolicy {
		policy := cleaner.DefaultRemoteDocPolicy()
		entries, err := store.StoragePaths(context.Background())
		if err != nil {
			return policy // a read failure must narrow to the default, never widen to everything
		}
		for _, entry := range entries {
			if entry.Kind != storage.StorageKindRemote {
				continue
			}
			if parsed, err := url.Parse(entry.Path); err == nil && parsed.Hostname() != "" {
				policy.AllowedSuffixes = append(policy.AllowedSuffixes, parsed.Hostname())
			}
		}
		return policy
	}
}

// configuredRemoteCredential resolves the token for a remote location from the environment variable the
// operator named against it.
//
// The LOOKUP happens here, at the moment of use, and the value is never returned to any surface. A location
// whose variable is unset resolves to no credential rather than an error: a public document needs none, and
// failing the fetch before trying would be guessing.
func configuredRemoteCredential(store *storage.SQLiteChatSessionStore) func(string) (string, bool) {
	if store == nil {
		return nil
	}
	return func(location string) (string, bool) {
		entries, err := store.StoragePaths(context.Background())
		if err != nil {
			return "", false
		}
		best, bestLen := "", -1
		for _, entry := range entries {
			if entry.Kind != storage.StorageKindRemote || entry.CredentialEnv == "" {
				continue
			}
			// LONGEST PREFIX WINS. Two locations may share a host with different credentials
			// (https://acme.sharepoint.com/sites/a and /sites/b), and the more specific one is the one the
			// operator meant for that document.
			if strings.HasPrefix(location, entry.Path) && len(entry.Path) > bestLen {
				best, bestLen = entry.CredentialEnv, len(entry.Path)
			}
		}
		if best == "" {
			return "", false
		}
		value := strings.TrimSpace(os.Getenv(best))
		if value == "" {
			return "", false
		}
		return value, true
	}
}

// configuredSourceRoots returns the function the cleaner's sandbox consults.
//
// It reads on every call rather than caching: a root added from the admin surface must be readable by the
// very next clean, and a cache would make that "after a restart" without saying so. A read failure falls
// back to the compiled defaults — losing the sandbox entirely because a query failed would be the wrong
// direction to fail in.
func configuredSourceRoots(store *storage.SQLiteChatSessionStore) func() []string {
	if store == nil {
		return func() []string { return api.AllowedPathRoots }
	}
	return func() []string {
		entries, err := store.StoragePaths(context.Background())
		if err != nil {
			return api.AllowedPathRoots
		}
		roots := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.Kind == storage.StorageKindSource {
				roots = append(roots, entry.Path)
			}
		}
		if len(roots) == 0 {
			return api.AllowedPathRoots
		}
		return roots
	}
}

func instanceSettingStore(store *storage.SQLiteChatSessionStore) api.InstanceSettingStore {
	if store == nil {
		return nil
	}
	return store
}

func roleStore(store *storage.SQLiteChatSessionStore) api.RoleStore {
	if store == nil {
		return nil
	}
	return store
}

// resolveConfig overlays persisted instance settings onto the env-resolved config.
//
// WHY HERE: config.Default() is the pure env+defaults layer and must stay unit-testable without a
// database, and pkg/config cannot import pkg/storage without inverting the dependency — storage holds no
// opinions about config semantics by design, and the catalog of what is even writable lives in pkg/config.
// The composition point is the only place that holds both, so this is where they meet.
//
// A nil store means the boot is already degraded and openStore has raised the alarm; every setting then
// falls back to env and the compiled default. That is deliberately the SAME outcome as an empty table: a
// gateway with no settings store behaves like a gateway with no settings saved, rather than refusing to
// start over configuration it was running fine without yesterday.
//
// Every outcome is announced, applied or not. A stored row that does not take effect is the case most
// worth surfacing — it is precisely what makes an Admin UI confidently display a value that is not in
// force — so a refusal is a WARN with its reason, never a silent skip.
// CRITICALITY: HIGH - this decides which configuration the process actually runs on.
func resolveConfig(cfg config.Config, store *storage.SQLiteChatSessionStore) config.Config {
	if store == nil {
		return cfg
	}
	ctx := context.Background()
	stored, err := store.InstanceSettings(ctx)
	if err != nil {
		obs.Error(ctx, "subsystem.state",
			obs.Enum("component", "instance_settings"),
			obs.Enum("state", "unavailable"),
			obs.Err(err),
		)
		log.Printf("gateway: instance settings unreadable (%v); running on environment + compiled defaults", err)
		return cfg
	}
	resolved, outcomes := config.ApplyInstanceSettings(cfg, stored)
	for _, outcome := range outcomes {
		if outcome.Applied {
			obs.Info(ctx, "settings.applied",
				obs.Enum("setting", outcome.Key), obs.Enum("reason", outcome.Reason))
		} else {
			obs.Warn(ctx, "settings.ignored",
				obs.Enum("setting", outcome.Key), obs.Enum("reason", outcome.Reason))
		}
		// The prose goes to stderr for the operator; the event carries the tokens for the console.
		log.Printf("gateway: instance setting %q: %s", outcome.Key, outcome.Detail)
	}
	return resolved
}

// openStore opens the gateway's own SQLite store, or returns nil after raising an ALARM.
//
// WHY NIL RATHER THAN REFUSING TO BOOT: a grounded answer comes from the corpus snapshot and needs no
// store, so a gateway that still answers is worth more in the field than one that will not start. That
// degradation is deliberate — but it used to be INVISIBLE. One log line, and then: the Admin surface 403s
// everything (a nil role store makes every permission check fail closed), no chat history is saved, no FSE
// profile loads, and the retention sweeper never runs. The operator's symptom is "Admin stopped working
// and my chats vanished", ten minutes downstream of the cause.
//
// So it is announced on BOTH channels. An ERROR-level subsystem.state event puts session_store =
// unavailable in the console's live view AND trips its error filter; a stderr line spells out which
// capabilities just disappeared. The HEALTHY case is announced too, because a console showing nothing for
// session_store must not be readable as "fine" — absence of an alarm is not evidence of health.
//
// LIMITATION, stated rather than implied: the event's err attribute reads "wrapError" for every cause,
// because obs.Err deliberately reduces an error to a stable code and falls back to the concrete type —
// and every path here returns a fmt.Errorf wrap. So the EVENT says that the store is down; the stderr
// line says why. Registering sentinels per cause (obs.RegisterError) would make the event self-diagnosing,
// and is worth doing if these ever need triaging from the console alone.
// CRITICALITY: HIGH - this is the seam where a silent, wide degradation used to hide.
func openStore(cfg config.Config) *storage.SQLiteChatSessionStore {
	store, err := storage.OpenSQLiteChatSessionStore(cfg.SQLitePath)
	if err != nil {
		obs.Error(context.Background(), "subsystem.state",
			obs.Enum("component", "session_store"),
			obs.Enum("state", "unavailable"),
			obs.Path(cfg.SQLitePath),
			obs.Err(err),
		)
		log.Printf("gateway: *** ALARM: chat session store UNAVAILABLE at %s: %v ***\n"+
			"  the gateway is serving DEGRADED — chat answers still work, but: chat history is NOT saved,\n"+
			"  EVERY admin route returns 403 (no role store), FSE profiles and user settings do not load,\n"+
			"  and the retention sweeper is not running. Fix the store and restart.", cfg.SQLitePath, err)
		return nil
	}
	obs.Info(context.Background(), "subsystem.state",
		obs.Enum("component", "session_store"),
		obs.Enum("state", "active"),
	)
	return store
}

func closeStore(store *storage.SQLiteChatSessionStore) func() error {
	return func() error {
		if store != nil {
			return store.Close()
		}
		return nil
	}
}

func newChatSessionStore(store *storage.SQLiteChatSessionStore) api.ChatSessionStore {
	if store != nil {
		return store
	}
	return unavailableChatSessionStore{}
}

// newChatPersistence gives the Chat handler its server-side history store, or a nil interface when the store
// failed to open — the handler then falls back to client-threaded history and persists nothing (chat still
// works). Returning the concrete nil pointer directly would be a non-nil interface and panic on first use.
func newChatPersistence(store *storage.SQLiteChatSessionStore) api.ChatPersistence {
	if store == nil {
		return nil
	}
	return store
}

// newEntityDiscloser uses the chat runtime for disclosure when it supports it (the worker runtime
// does); injected test runtimes that don't get a fail-closed stub.
func newEntityDiscloser(chatRuntime llm.ChatRuntime) llm.EntityDiscloser {
	if discloser, ok := chatRuntime.(llm.EntityDiscloser); ok {
		return discloser
	}
	return api.UnavailableEntityDiscloser{}
}

// documentDir is the directory the /api/document download serves source files from on the Go-native path —
// the parent of the figure asset dir (docs live in the artifacts root, figures in its assets/ subdir). Empty
// asset dir => empty docs dir => the handler skips local serving and proxies to the worker.
func documentDir(assetDir string) string {
	if assetDir == "" {
		return ""
	}
	return filepath.Dir(assetDir)
}

// documentResolver adapts the chat runtime's local doc_id->source-uri lookup for the /api/document download
// fallback. Runtimes that can't resolve locally (the worker runtime, test stubs) get a resolver that always
// misses, so the handler proxies to the worker instead.
func documentResolver(chatRuntime llm.ChatRuntime) func(string) (string, bool) {
	if resolver, ok := chatRuntime.(interface {
		ResolveDocument(string) (string, bool)
	}); ok {
		return resolver.ResolveDocument
	}
	return func(string) (string, bool) { return "", false }
}

type unavailableChatSessionStore struct{}

func (unavailableChatSessionStore) CreateChatSession(context.Context, string) (storage.ChatSession, error) {
	return storage.ChatSession{}, errors.New("sqlite chat session store unavailable")
}

// The zone-derived cookie policy now lives on api.AuthGate, built in buildHandler. It was a pair of
// package-level variables installed here by applySessionCookiePolicy, which meant two gateways in one
// process shared one policy -- and SameSite is no longer zone-derived at all: the auth cookie is always
// Strict, because Lax was the right answer for a cookie that merely named a browser workspace and is
// the wrong one for a cookie that authorizes an admin surface hosting a real PTY.

// indexOrNotFound serves GET / service metadata for local orientation. That metadata (service name,
// route map) is a dev affordance; outside the loopback zone it is a disclosure, so it 404s instead
// (hardening backlog P3).
func indexOrNotFound(cfg config.Config) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/" {
			notFound(response, request)
			return
		}
		if !isLocalZone(cfg) {
			notFound(response, request)
			return
		}
		api.Index(response, request)
	}
}

func notFound(response http.ResponseWriter, request *http.Request) {
	_ = httpx.WriteError(response, request, http.StatusNotFound, httpx.NotFound())
}

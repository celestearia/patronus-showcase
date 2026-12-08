# Plans

Proposals and forward plans (things decided-in-principle or under design), split by
concern. A settled keystone decision belongs in [`../adr/`](../adr/README.md); a proposal
or deferred plan belongs here.

The governing build plan: [plan.md](plan.md).


## `design/` — product / model plans

| Document | Status |
| :-- | :-- |
| [finetune-target-model.md](design/finetune-target-model.md) | deferred |
| [eval-gate-before-training.md](design/eval-gate-before-training.md) | proposed |
| [ui-shell-backlog.md](design/ui-shell-backlog.md) | open (build-time UI/UX + a11y items) |
| [admin-settings.md](design/admin-settings.md) | proposed (Admin Settings IA and UX contracts) |
| [admin-settings-react-implementation.md](design/admin-settings-react-implementation.md) | proposed (Admin Settings React implementation plan) |
| [email-document-intake.md](design/email-document-intake.md) | open (Outlook email + PDF corpus sources) |
| [ui-build-contracts.md](design/ui-build-contracts.md) | proposed |
| [entity-disclosure-build.md](design/entity-disclosure-build.md) | Phase 1 landed (cases); Phases 2–3 pending |
| [mathematical-rag-algorithm.md](design/mathematical-rag-algorithm.md) | proposed; partially implemented + adversarially reviewed (§6): RRF+/MMR/grounding wired & fixed; cross-encoder/NLI deferred |
| [user_settings_and_admin_navigation.md](design/user_settings_and_admin_navigation.md) | proposed (User Settings IA and Admin Workspace navigation proposal) |
| [corpus-fidelity-and-structured-facets.md](design/corpus-fidelity-and-structured-facets.md) | proposed (recover path facets status/level/domain/instrument + fix broken image vision; status→atom-mass, not removal) |
| [canonical-part-locators.md](design/canonical-part-locators.md) | proposed (content-free `loc.doc.page.paragraph.position` document object model → figure-grounded answers + precise citations; geometry/tags/VLM anchoring; mtime freshness service) |
| [patronus-sharing.md](design/patronus-sharing.md) | proposed (carry a prompt+answer to a colleague; Phase 0 simulated prototype built; **Phase 1 superseded by [user-directory-and-authentication.md](design/user-directory-and-authentication.md)**, Phases 2–4 = the sharing hub, still proposed) |
| [user-directory-and-authentication.md](design/user-directory-and-authentication.md) | approved 2026-10-04 (named accounts replace the anonymous cookie; auth screen gates the whole app, data re-keyed to `user_id`, role replaces passcode elevation; ratified as [ADR-0017](../adr/0017-identity-and-authentication.md); SSO/OIDC is Phase 3) |
| [field-ergonomics-qol.md](design/field-ergonomics-qol.md) | approved (field usability & ergonomics: fuzzy entity normalizer, thought accordion, scoped doc QA, draft email, checklist, command palette) |
| [vision-data-ui-integration.md](design/vision-data-ui-integration.md) | proposed (how vision-transcribed tables and figures reach answers and the UI; the three blockers between ingest and the screen) |
| [product-portfolio-grounding.md](design/product-portfolio-grounding.md) | implemented (validated against 20-Q brutal benchmark, commit 795a602) |
| [subconscious-reflex-engine.md](design/subconscious-reflex-engine.md) | approved / implemented (unified subconscious reflex engine with ministral-3:3b & sensory retina with qwen3-embedding:0.6b) |
| [chat-aesthetics-and-ergonomics.md](design/chat-aesthetics-and-ergonomics.md) | approved (bottom-up ergonomics, turn scoping, smooth thought collapse, sunlight contrast, and unified canvas/disclosure layer) |
| [instrument-part-taxonomy.md](design/instrument-part-taxonomy.md) | shipped 2026-09-18 (five scattered hardware lists → one authored taxonomy in `pkg/taxonomy`; figures keyed by (part, instrument), closing the Aspen-photo-for-a-Vine-question defect; derived snapshot mirror for offline joins) |
| [deployment-vocabulary-decoupling.md](design/deployment-vocabulary-decoupling.md) | built — Phases 0–6 done; the tracked tree is **vendor-neutral** (fictional Acme / Arbor placeholder), a real deployment lives in git-ignored `*.local.*` overlays, byte-identity is proven by per-deployment prompt goldens (`make deployment-check`), and a CI guard stops the original names returning (§8) |



## `infra/` — infrastructure plans

| Document | Status |
| :-- | :-- |
| [admin-settings-api-schemas.md](infra/admin-settings-api-schemas.md) | proposed (Admin Settings backend API schemas) |
| [doc_cleaner_promotion.md](infra/doc_cleaner_promotion.md) | approved (promote the document cleaner to production; moved here from the `plans/` root — a plan lives in a subcategory, per [Docs/README.md](../README.md)) |
| [go-gateway-implementation.md](infra/go-gateway-implementation.md) | proposed (Go gateway implementation plan from Spike 06) |
| [go-multi-path-resolutions.md](infra/go-multi-path-resolutions.md) | proposed (Go Multi-Path Resolutions integration plan from Spike 12) |
| [go-rag-rewrite.md](infra/go-rag-rewrite.md) | **implemented / cut over** (query-time RAG runs in the Go gateway over the exported snapshot — ratified as [ADR-0016](../adr/0016-go-query-rag-cosine-sqlite.md); folds in Spikes 12+13; Lane B closed empirically) |
| [training-backend.md](infra/training-backend.md) | open (MLX vs PyTorch) |

| [gateway-hardening-backlog.md](infra/gateway-hardening-backlog.md) | closed (P1–P3 + test gaps landed 2026-07-27) |
| [server-side-session-persistence.md](infra/server-side-session-persistence.md) | proposed (gateway owns sessions+messages; ADR-0008 live capture; per-user semantic answer cache) |
| [mathematical-gateway-architecture.md](infra/mathematical-gateway-architecture.md) | proposed; partially implemented + reviewed (§6): breaker+limiter wired & fixed; cosine cache superseded, ring-SSE deferred |


## `security/` — security plans

| Document | Status |
| :-- | :-- |
| [oauth-app-registration.md](security/oauth-app-registration.md) | proposed (OAuth/app registration for Outlook, Salesforce, future clients) |
| [sf-external-client-app-request.md](security/sf-external-client-app-request.md) | ready to send (admin request for the read-only SF OAuth app) |

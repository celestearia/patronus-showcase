# Go gateway — security & conventions hardening backlog

**Status**: closed (P1–P3 + test gaps resolved 2026-07-27; see "Resolution" below).
**Source**: deep review of the gateway, 2026-07-27.
**Relates to**: [trust-boundary](../../security/trust-boundary.md) · [inter-service-contract](../../security/inter-service-contract.md) ·
[content-security](../../security/content-security.md) · [conventions](../../conventions.md)

The gateway is **low real-world risk today** (binds `127.0.0.1`, no Admin routes, fails closed,
no prompt/PII leak in errors). The debt is the security controls the gateway is meant to *be the
enforcement point for* — absent or stubbed. **Treat P1 #1–#5 as prerequisites before any Admin
route, non-loopback zone, or the live scraper lands.** Items marked ✅ were folded into the
token-streaming work.

## P1 — must fix

- **CSP header (none today).** Nonce-based CSP on both surfaces per content-security.md §3
  (`default-src 'self'`, `connect/img/font 'self'`, `object-src/frame-ancestors/base-uri 'none'`),
  plus `X-Content-Type-Options`/`X-Frame-Options`. Report-Only first, then enforce. A header
  middleware sibling to `withCORS`. **Biggest gap.**
- **Request body-size cap.** `http.MaxBytesReader` (+ `DisallowUnknownFields`) on every JSON
  handler; 413 on overflow. `inter-service-contract.md §6`. ✅ *(chat path done in streaming work)*
- **Input allowlist.** `prompt_type`/`verbosity` validated against known enums; `message` length
  capped; never interpolate free strings into the system-prompt scaffold. ✅ *(chat path done)*
- **Gateway↔worker channel auth.** Shared secret header or unix socket so no other local process
  can drive the worker; wire or remove the dead `WorkerAuthTokenRef`. `inter-service-contract.md §3`.
- **CORS coherence.** Drive the allowlist from a route set (include `/api/chat/sessions`); resolve
  credentials/`SameSite`/`Vary: Origin`; or make surfaces same-origin and drop CORS.

## P2 — should fix

- **Boot SQLite error swallowed** (`server.go:45`, one-line NASA-rule violation; blinds `/healthz`).
  ✅ *(fixed: logged + boot-visible)*
- **Bounded model-stream accumulation** (loop byte/iteration cap; sized `scanner.Buffer`). ✅ *(new
  streaming path is bounded)*
- Worker envelope should run the shared `validateAnswer` (parity with the Ollama path).
- Inbound timeouts (`ReadTimeout`/`IdleTimeout`; `http.TimeoutHandler` for non-SSE; SSE stays open).
- Panic-recovery middleware (sanitized log + error envelope; matters mid-SSE).
- Graceful shutdown: `New` returns a closer; `signal.NotifyContext` + `server.Shutdown` + `store.Close`.
- Audit sink now, so privileged routes adopt it as they're added (`trust-boundary §8`).

## P3 — polish

- Session cookie `Secure` + `SameSite=Strict` (zone-aware) when TLS/Admin land.
- 3-pillar comment coverage on `cors.go` (security-critical, currently uncommented) and `ollama.go`.
- Scope `OPTIONS`/preflight to allowlisted routes; `GET /` metadata disclosure gate before non-local.

## Test gaps

SQLite-unavailable → 503 path; oversized-body; `pkg/api` cookie/session logic; `pkg/config` env
overrides; cross-origin `/api/chat/sessions`; a `go test -race` concurrency pass.

## Resolution (2026-07-27)

All P1–P3 items and the test gaps are landed on `main`. Trail:

- **P1** — CSP + security headers + panic recovery; CORS route-set coherence; inbound timeouts +
  graceful shutdown; gateway↔worker shared-secret auth (`X-Patronus-Worker-Token`,
  constant-time check in the worker). Body-cap + input-allowlist shipped with token streaming.
- **P2** — shared `validateAnswerStructure` on the worker path (empty/malformed → fail closed);
  local audit sink (`pkg/audit`, PII-free) adopted by `chat.session.create`; body cap on
  `/api/chat/sessions`.
- **P3** — zone-aware session cookie (`Secure` + `SameSite=Strict` off-loopback); `GET /`
  metadata-disclosure gate; 3-pillar comment on `ollama.go` (`cors.go` already carried one).
- **Test gaps** — 503, oversized-body (413/400), `pkg/config` env overrides, zone cookie +
  metadata gate; race-safe cookie policy; **`go test -race ./...` green**.

Remaining is genuinely future work, not debt from this review: real Admin authN/CSRF, retiring the
`0.0.0.0` worker prototype bind (threat-model T4), and enforcing scraper token scope in the connector.

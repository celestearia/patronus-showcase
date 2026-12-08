// The retired local-session identity cookie.
//
// BUSINESS PURPOSE: this file used to BE the identity layer. It minted an anonymous per-browser id
// (lus_<hex>), set it as a 365-day cookie, and every per-user row in the database was keyed off it. Its
// own doc comment called it "a local/test harness identity cookie, not production auth", and ADR-0017
// retired it: identity is now a users row resolved from a bearer token (auth_session.go).
//
// WHAT IS LEFT, AND WHY. Only the cookie NAME survives, so that login can actively expire a stale
// cookie a browser is still holding. Nothing reads its value: a 365-day value that keys nothing is
// harmless, but a value that some surviving code path still keyed data off would recreate exactly the
// orphan-ownership problem migration v8 exists to end, so the minting, the validation and the policy
// globals are deleted rather than deprecated.
//
// The cookie POLICY moved to AuthGate as a field. It lived here as mutable package state
// (cookiePolicyMu plus two vars) installed once at boot, which meant two gateways in one process -- the
// test suite, in practice -- shared one policy. pkg/api/admin_cleaner.go had already rejected that
// pattern for the same reason.
//
// CRITICALITY: LOW, now that it carries no authority. It was CRITICAL; the comment is kept so the
// change of status is visible rather than inferred.
// INTERCONNECTIONS: AuthGate.SetAuthCookie expires this cookie on every login; pkg/httpx/limiter.go
// holds a second copy of the name for its bucket key.
package api

// LocalSessionCookieName is the retired identity cookie. Kept so login can expire it.
const LocalSessionCookieName = "patronus_local_session"

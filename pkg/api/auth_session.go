// Request identity: the one place an auth cookie becomes a signed-in user.
//
// BUSINESS PURPOSE: ADR-0017 made every surface authenticated, Chat included. This file resolves the
// bearer cookie to a user record once per request and hands it to the handler, so no handler ever asks
// "who is this?" twice and none of them answer it differently.
// CRITICALITY: CRITICAL - this is the authentication gate. It fails closed: anything other than a live
// token belonging to an active user is 401, with no detail about which part was wrong.
// INTERCONNECTIONS: upstream - pkg/server composes RequireUser around every non-public route and
// supplies the zone-derived cookie policy; pkg/auth mints the tokens; pkg/storage resolves them.
// Downstream - RequirePermission (authz_middleware.go) reads the user this sets, and every per-user
// handler takes its user_id from UserFromContext.
package api

import (
	"context"
	"net/http"
	"time"

	"patronus/pkg/audit"
	"patronus/pkg/auth"
	"patronus/pkg/httpx"
	"patronus/pkg/netid"
	"patronus/pkg/storage"
)

// AuthCookieName carries the session bearer token.
//
// It is a DIFFERENT name from the retired patronus_local_session, deliberately: a browser holding the
// old cookie must not be able to present it as a credential, and login actively expires that one.
const AuthCookieName = "patronus_auth"

// AuthSessionReader is the minimal read surface the gate needs (satisfied by the SQLite store).
type AuthSessionReader interface {
	LookupAuthSession(ctx context.Context, token string, now time.Time, networkID string) (storage.AuthSession, error)
}

// AuthGate turns the auth cookie into an identity, and owns the cookie policy.
//
// THE POLICY IS A FIELD, NOT A PACKAGE GLOBAL. The retired local-session cookie used mutable package
// state (cookiePolicyMu + two vars) installed at boot, which meant two gateways in one process -- the
// test suite, in practice -- shared one policy. pkg/api/admin_cleaner.go already rejected that pattern
// for the same reason; this is the same fix applied to the cookie that now carries a credential.
type AuthGate struct {
	sessions AuthSessionReader
	secure   bool
	sameSite http.SameSite
	// network reports the network the machine is on right now; see pkg/netid. It is a FUNCTION FIELD
	// rather than a direct netid.Current() call so a test can move the machine between networks
	// without touching the host's routing table -- which is the only way the "detected a move" branch
	// is testable at all.
	network func() string
}

// NewAuthGate builds the gate. A nil reader makes every request unauthenticated, which is the
// fail-closed direction: a gateway with no session store must refuse everyone, not admit everyone.
//
// secure comes from the network zone. sameSite does NOT: see authCookie.
func NewAuthGate(sessions AuthSessionReader, secure bool) *AuthGate {
	return &AuthGate{
		sessions: sessions,
		secure:   secure,
		sameSite: http.SameSiteStrictMode,
		network:  netid.Current,
	}
}

// WithNetworkProbe replaces the network fingerprint source. FOR TESTS ONLY -- production builds the
// gate with netid.Current. A nil probe is ignored rather than installed, because a nil network
// function would panic on the first authenticated request, and a gate that panics is worse than one
// that cannot detect a move.
func (g *AuthGate) WithNetworkProbe(probe func() string) *AuthGate {
	if g != nil && probe != nil {
		g.network = probe
	}
	return g
}

// currentNetwork is the nil-safe read of the probe. An empty string means "could not tell", which
// LookupAuthSession treats as "nothing to compare" -- so a machine with no route (airplane mode, a
// downed interface) keeps its session rather than being signed out by a measurement failure.
func (g *AuthGate) currentNetwork() string {
	if g == nil || g.network == nil {
		return ""
	}
	return g.network()
}

// userContextKey carries the resolved user down the chain.
type userContextKey struct{}

func withUser(r *http.Request, session storage.AuthSession) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), userContextKey{}, session))
}

// UserFromContext returns the authenticated user and whether RequireUser actually ran.
//
// THE BOOLEAN MATTERS. A caller that cannot tell "anonymous" from "RequireUser was never wired up" has
// no way to fail closed on a composition mistake, and the natural fallback -- treat the zero value as
// an ordinary user -- would hand an anonymous caller a logged-in session's worth of access.
func UserFromContext(r *http.Request) (storage.AuthSession, bool) {
	session, ok := r.Context().Value(userContextKey{}).(storage.AuthSession)
	if !ok || !session.Valid() {
		return storage.AuthSession{}, false
	}
	return session, true
}

// authTokenFromRequest reads the bearer token off the request, shape-checked.
//
// The shape check is a cheap pre-filter, not an authentication decision: it keeps a stale, hostile or
// multi-megabyte cookie from becoming a database round-trip, and bounds the input at the edge.
func authTokenFromRequest(r *http.Request) string {
	cookie, err := r.Cookie(AuthCookieName)
	if err != nil || !auth.LooksLikeSessionToken(cookie.Value) {
		return ""
	}
	return cookie.Value
}

// ResolveUser looks up the caller without requiring one. Used by the session endpoint, which must be
// able to answer "nobody is signed in" with a 200 rather than a 401.
func (g *AuthGate) ResolveUser(r *http.Request) storage.AuthSession {
	if g == nil || g.sessions == nil {
		return storage.AuthSession{}
	}
	token := authTokenFromRequest(r)
	if token == "" {
		return storage.AuthSession{}
	}
	session, err := g.sessions.LookupAuthSession(r.Context(), token, time.Now().UTC(), g.currentNetwork())
	if err != nil {
		// A storage fault is not an identity. Returning the zero value here means the request is
		// treated as unauthenticated, which is the fail-closed direction; the error is recorded so a
		// broken database does not look like a quiet wave of logouts.
		audit.Record(audit.Event{
			Action:    "auth.session.lookup",
			Outcome:   "error",
			RequestID: httpx.RequestID(r),
			Reason:    "store_unavailable",
		})
		return storage.AuthSession{}
	}
	return session
}

// RequireUser refuses the request unless a live session resolves to an active user WHO HAS CHOSEN
// THEIR OWN PASSWORD.
//
// Every authentication failure -- no cookie, a malformed one, an unknown token, an expired session, a
// deleted or suspended user, an unreachable store -- produces the SAME 401 with the same body. The
// store already collapses those cases into one zero value for the same reason: a difference a caller
// can see is a difference an attacker can measure.
//
// A TEMPORARY PASSWORD IS REFUSED HERE, NOT IN THE CLIENT, and that is what makes "you will be asked
// to choose a new one" true rather than a suggestion. The password an administrator typed is a
// handover credential — spoken aloud, written on a note, known to at least two people — so a session
// opened with one may do exactly one thing: replace it. Leaving the check to the UI would mean any
// other client, or a cURL command, simply carried on.
//
// It is a 403 with its own code rather than a 401: the session IS valid, so signing in again would
// change nothing, and treating it as a lost session would send the person back to a form they just
// completed. api.ts leans on that distinction — it logs a caller out on 401 and not on 403.
func (g *AuthGate) RequireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session := g.ResolveUser(r)
		if !session.Valid() {
			g.writeUnauthenticated(w, r)
			return
		}
		if session.PasswordTemporary {
			setSecureHeaders(w)
			_ = httpx.WriteError(w, r, http.StatusForbidden, httpx.ErrorDetail{
				Code:           DenialPasswordChangeRequired,
				Message:        "Choose your own password before continuing.",
				SafeNextAction: "Set a new password, then retry.",
			})
			audit.Record(audit.Event{
				Action: "authz.denied", Actor: session.UserID, Outcome: "denied",
				RequestID: httpx.RequestID(r), Reason: DenialPasswordChangeRequired,
			})
			return
		}
		next(w, withUser(r, session))
	}
}

// RequireUserEvenWithATemporaryPassword admits a session whose password was set by somebody else.
//
// EXACTLY ONE ROUTE USES IT: POST /api/v1/auth/password, the one that fixes the condition. The
// exemption is opt-in and visible at the route, which is the point — RequireUser is the default, so a
// route added without thinking about this refuses a handover session rather than quietly accepting it.
func (g *AuthGate) RequireUserEvenWithATemporaryPassword(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session := g.ResolveUser(r)
		if !session.Valid() {
			g.writeUnauthenticated(w, r)
			return
		}
		next(w, withUser(r, session))
	}
}

// writeUnauthenticated is the single 401 body.
//
// 401 rather than 403 is load-bearing for the UI: "sign in" and "ask your admin to change your role"
// are different instructions, and a surface that cannot tell them apart shows a dead end where it owes
// an action. RequirePermission owns the 403.
func (g *AuthGate) writeUnauthenticated(w http.ResponseWriter, r *http.Request) {
	setSecureHeaders(w)
	_ = httpx.WriteError(w, r, http.StatusUnauthorized, httpx.ErrorDetail{
		Code:           DenialUnauthenticated,
		Message:        "Sign in to continue.",
		SafeNextAction: "Sign in and retry the request.",
	})
}

// authCookie builds the session cookie.
//
// Three choices worth stating, because each one differs from the cookie this replaces:
//
//   - SameSite=Strict UNCONDITIONALLY, not derived from the network zone. Lax was right for a cookie
//     that only named a browser workspace and had to survive a cross-site top-level navigation. This
//     one authorizes an admin surface hosting a real PTY. When OIDC lands, its callback arrives as a
//     cross-site navigation and will need its own short-lived Lax state cookie -- not a relaxation of
//     this one.
//   - NO MaxAge and no Expires, so the browser drops it when the browser closes. The server-side
//     expires_at is the authority on lifetime; a persistent cookie would only widen the window on a
//     stolen cookie jar. "Remember me" is a separate feature, not a missing attribute.
//   - Secure still follows the zone, because a loopback deployment is served over plain http and a
//     Secure cookie would simply never be sent.
func (g *AuthGate) authCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     AuthCookieName,
		Value:    token,
		Path:     "/",
		SameSite: g.sameSite,
		Secure:   g.secure,
		HttpOnly: true,
	}
}

// SetAuthCookie issues the session cookie after a successful login or claim.
func (g *AuthGate) SetAuthCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, g.authCookie(token))
	// Expire the retired identity cookie in the same response. A browser that keeps it would otherwise
	// hold a 365-day value that now keys nothing, and any code path that still read it would recreate
	// exactly the orphan-ownership problem migration v8 exists to end.
	http.SetCookie(w, &http.Cookie{
		Name:     LocalSessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: g.sameSite,
		Secure:   g.secure,
		HttpOnly: true,
	})
}

// ClearAuthCookie expires the session cookie on logout.
func (g *AuthGate) ClearAuthCookie(w http.ResponseWriter) {
	cookie := g.authCookie("")
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
}

// auditActor returns the opaque user id for an audit record, or "" when there is no identity.
//
// It replaces SessionIDFromContext, which returned the anonymous cookie value. The id is deliberately
// the ONLY thing returned: this gate also resolves an email and a display name, and pkg/obs would
// happily log either of them, since its KindID check accepts any enum-shaped token and an email is
// enum-shaped. One helper with one return value is what keeps that from being a judgement call at every
// call site.
func auditActor(r *http.Request) string {
	if user, ok := UserFromContext(r); ok {
		return user.UserID
	}
	return ""
}

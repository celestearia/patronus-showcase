// Package api — permission resolution + enforcement middleware.
//
// BUSINESS PURPOSE: Turn an AUTHENTICATED USER into a role, then into a permission decision. Before
// ADR-0017 this file asked a different question -- "is this session elevated?" -- because there was no
// user to ask about; the role was a property of a passcode flag rather than of a person. The seam its
// package comment promised has now been taken: sessionRole is gone, and the role arrives on the users
// row that RequireUser resolved.
// CRITICALITY: CRITICAL - every privileged route's authorization flows through Can/RequirePermission,
// which fail CLOSED (deny) whenever identity is absent, the role store is unavailable, or the role
// cannot be read.
// DEPENDENCIES: AuthGate.RequireUser must run OUTSIDE this middleware (see RequirePermission);
// pkg/authz for the permission vocabulary; a RoleReader (pkg/storage) for the catalog.
package api

import (
	"context"
	"net/http"

	"patronus/pkg/audit"
	"patronus/pkg/authz"
	"patronus/pkg/httpx"
)

// RoleReader is the minimal read surface the resolver needs (satisfied by the SQLite store).
type RoleReader interface {
	GetRole(ctx context.Context, name string) (authz.Role, error)
}

// PermissionResolver maps a role name to its permissions and gates handlers on them.
//
// It no longer holds an AdminAuthenticator. It has nothing to ask one: elevation is not a role any
// more, and a resolver that could still consult a passcode would be a second answer to "is this an
// operator?" standing beside the users row -- the duplicated fact that made the old model confusing.
type PermissionResolver struct {
	roles RoleReader
}

// NewPermissionResolver builds a resolver. A nil RoleReader makes every check fail closed.
func NewPermissionResolver(roles RoleReader) *PermissionResolver {
	return &PermissionResolver{roles: roles}
}

// Can reports whether roleName may exercise perm. Fails closed on any lookup problem.
//
// An empty roleName fails closed too, and explicitly rather than by accident: it would otherwise reach
// GetRole as a lookup for the role named "", and relying on that to miss is relying on the catalog
// never containing a blank name.
func (p *PermissionResolver) Can(ctx context.Context, roleName string, perm authz.Permission) bool {
	if p.roles == nil || roleName == "" {
		return false
	}
	role, err := p.roles.GetRole(ctx, roleName)
	if err != nil {
		return false
	}
	return role.Has(perm)
}

// Denial codes a client can act on.
//
// DenialUnauthenticated is a 401 and means "sign in". DenialPermissionDenied is a 403 and means "your
// role does not carry this" -- which only an operator can change, so there is nothing for the person to
// retry.
//
// The retired third code, elevation_required, existed to answer "would re-entering the passcode grant
// this?" That question had a real answer while a role was something a passcode conferred. Now that the
// role is a property of the account, the answer is always no, and the distinction it carried -- prompt
// for a credential versus do not -- is exactly the 401/403 split, which every HTTP client already
// understands.
const (
	DenialUnauthenticated  = "unauthenticated"
	DenialPermissionDenied = "permission_denied"
	// DenialPasswordChangeRequired is a 403 on a VALID session: an administrator chose the password it
	// was opened with, so the owner must replace it before the gateway will do anything else. Signing
	// in again would not help, which is why it is not a 401.
	DenialPasswordChangeRequired = "password_change_required"
)

// RequirePermission wraps a handler so it runs only when the authenticated user's role holds perm.
//
// IT MUST BE COMPOSED INSIDE RequireUser:
//
//	gate.RequireUser(resolver.RequirePermission(perm, handler))
//
// and it DENIES rather than assuming anything when no user is in the context. That guard is what makes
// the ordering an enforced invariant instead of a documented convention. The alternative -- treating a
// missing identity as the default User role -- would hand an anonymous caller every permission the User
// role carries the first time somebody composed these the other way round, and every structural test
// would still pass while it happened.
func (p *PermissionResolver) RequirePermission(perm authz.Permission, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFromContext(r)
		if !ok {
			setSecureHeaders(w)
			_ = httpx.WriteError(w, r, http.StatusUnauthorized, httpx.ErrorDetail{
				Code:           DenialUnauthenticated,
				Message:        "Sign in to continue.",
				SafeNextAction: "Sign in and retry the request.",
			})
			audit.Record(audit.Event{
				Action:    "authz.denied",
				Outcome:   "denied",
				RequestID: httpx.RequestID(r),
				Perm:      string(perm),
				Reason:    "no_identity",
			})
			return
		}
		if !p.Can(r.Context(), user.RoleName, perm) {
			setSecureHeaders(w)
			_ = httpx.WriteError(w, r, http.StatusForbidden, httpx.ErrorDetail{
				Code:           DenialPermissionDenied,
				Message:        "Your role does not include: " + string(perm),
				SafeNextAction: "Ask an administrator to grant this permission to your role.",
			})
			audit.Record(audit.Event{
				// Actor is the opaque user id, NEVER the email or display name. pkg/obs permits any
				// enum-shaped token for a KindID and an email is enum-shaped, so it would be written to
				// the audit stream rather than dropped. The allowlist is not a net here; this is.
				Action:    "authz.denied",
				Actor:     user.UserID,
				Outcome:   "denied",
				RequestID: httpx.RequestID(r),
				Perm:      string(perm),
				Reason:    DenialPermissionDenied,
			})
			return
		}
		next(w, r)
	}
}

// Sign in, sign out, who-am-I, and claiming an unclaimed instance.
//
// BUSINESS PURPOSE: the HTTP surface of ADR-0017. Four routes, all public in the routing sense -- they
// have to be reachable before there is a session -- and all outside /api/v1/admin/ so they still work
// over the LAN, which `make SERVE-LAN` depends on.
// CRITICALITY: CRITICAL - this is where a password becomes a session. The failure direction is chosen
// per route and stated at each one.
// INTERCONNECTIONS: upstream - pkg/server registers these and supplies the AuthGate, the claim
// passcode and the store; pkg/httpx/limiter.go throttles login and claim. Downstream - pkg/auth
// verifies the credential, pkg/storage settles the races.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"patronus/pkg/audit"
	"patronus/pkg/auth"
	"patronus/pkg/authz"
	"patronus/pkg/httpx"
	"patronus/pkg/storage"
)

// maxAuthBodyBytes bounds every body on these routes. Four small JSON objects; anything larger is not
// a login attempt.
const maxAuthBodyBytes = 4 * 1024

// AuthUserStore is the slice of the store these handlers need.
type AuthUserStore interface {
	FindByIdentifier(ctx context.Context, folded string) (storage.User, bool, error)
	ClaimFirstUser(ctx context.Context, in storage.CreateUserInput) (storage.User, error)
	CountUsers(ctx context.Context) (int, error)
	SetUserPassword(ctx context.Context, in storage.SetPasswordInput) error
	UpgradePasswordHash(ctx context.Context, userID, hash string) error
	GetUser(ctx context.Context, userID string) (storage.User, error)
	TouchUserLogin(ctx context.Context, userID string, now time.Time) error
	CreateAuthSession(ctx context.Context, in storage.NewSessionInput) (time.Time, error)
	DeleteAuthSession(ctx context.Context, token string) error
}

// AuthHandler serves the four auth routes.
type AuthHandler struct {
	gate  *AuthGate
	users AuthUserStore
	claim *ClaimPasscode
}

// NewAuthHandler builds the handler and warms the decoy hash (see decoyHash).
func NewAuthHandler(gate *AuthGate, users AuthUserStore, claim *ClaimPasscode) *AuthHandler {
	_ = decoyHash()
	return &AuthHandler{gate: gate, users: users, claim: claim}
}

// decoyHash is a real, parseable hash of a password nobody knows.
//
// AN UNKNOWN EMAIL IS VERIFIED AGAINST IT, so that path spends the same ~200ms of key derivation the
// wrong-password path does. Returning early instead would be an account-enumeration oracle with a
// roughly thousandfold signal -- measurable over a LAN from a handful of samples, no statistics needed.
//
// It is computed once, lazily, and warmed at handler construction so the first login does not pay for
// it and therefore does not stand out. If the derivation itself fails the value is the empty string,
// which VerifyPassword rejects as malformed -- so a broken CSPRNG degrades to "every login fails",
// never to "the unknown-email path is fast again".
var decoyHash = sync.OnceValue(func() string {
	token, err := auth.NewSessionToken() // 32 bytes of CSPRNG, reused here as a throwaway secret
	if err != nil {
		return ""
	}
	hash, err := auth.HashPassword(token)
	if err != nil {
		return ""
	}
	return hash
})

// loginRequest is the sign-in payload.
//
// The field is `identifier`, not `email`: an account may be signed into by either, and a field named
// for one of two accepted things is a field that will be read as a restriction. The namespaces are
// disjoint (a username cannot contain "@", an email must), so one value is unambiguous.
type loginRequest struct {
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
}

// claimRequest creates the first Admin on an unclaimed instance.
type claimRequest struct {
	Passcode    string `json:"passcode"`
	Email       string `json:"email"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

// authUserResponse is the browser-safe shape of the signed-in user.
type authUserResponse struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// sessionResponse answers "who am I?".
//
// Claimed is what lets the login screen choose between a sign-in form and a claim form. It is the one
// piece of information these routes deliberately disclose to an anonymous caller: an unclaimed instance
// has to advertise that it is unclaimed, or nobody could ever claim it. It says nothing about who
// exists once the instance IS claimed.
type sessionResponse struct {
	OK             bool `json:"ok"`
	Authenticated  bool `json:"authenticated"`
	Claimed        bool `json:"claimed"`
	ClaimAvailable bool `json:"claim_available"`
	// PasswordChangeRequired means this session is real but may do almost nothing until the owner
	// replaces a password somebody else chose for them. It is reported so the client can show the
	// change-password screen; the gateway refuses the routes regardless, so a client that ignored this
	// would get a 403 with the same code rather than quiet access.
	PasswordChangeRequired bool              `json:"password_change_required,omitempty"`
	User                   *authUserResponse `json:"user,omitempty"`
	ExpiresInSeconds       int               `json:"expires_in_seconds,omitempty"`
}

// decodeAuthBody reads a bounded, strictly-typed body.
//
// DisallowUnknownFields is not decoration here: without it, adding a field to one of these structs
// later would silently let a client set it. On the claim route in particular, a tolerated unknown
// "role" field would be a privilege-escalation bug waiting for a refactor.
func decodeAuthBody(w http.ResponseWriter, r *http.Request, target any) bool {
	if r.ContentLength > maxAuthBodyBytes {
		setSecureHeaders(w)
		_ = httpx.WriteError(w, r, http.StatusRequestEntityTooLarge, httpx.ErrorDetail{
			Code: "request_too_large", Message: "The request body is too large.",
			SafeNextAction: "Retry with a smaller request.",
		})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		setSecureHeaders(w)
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "invalid_request", Message: "The request could not be read.",
			SafeNextAction: "Check the fields and try again.",
		})
		return false
	}
	return true
}

// foldLoginIdentifier folds what the person typed, validating it as an email when it contains "@" and
// as a username otherwise.
//
// The "@" test is the whole dispatch, and it is sound because ValidateUsername forbids "@" and
// ValidateEmail requires it — so the character that decides which validator runs is also the character
// that keeps the two namespaces from overlapping. A value that fails its validator folds to "", which
// FindByIdentifier treats as a miss; the caller still pays the decoy derivation, so an unparseable
// identifier costs the same as a wrong password.
func foldLoginIdentifier(identifier string) (string, error) {
	if strings.Contains(identifier, "@") {
		return storage.ValidateEmail(identifier)
	}
	return storage.ValidateUsername(identifier)
}

// writeInvalidCredentials is the single response for every failed sign-in.
//
// ONE BODY, ONE STATUS, NO HINTS. Unknown email and wrong password produce byte-identical responses,
// and the audit record carries no actor -- an operator who needs to know which accounts exist can read
// the directory, and making the log distinguish them would hand the distinction to anyone who can read
// the log too.
func writeInvalidCredentials(w http.ResponseWriter, r *http.Request, reason string) {
	setSecureHeaders(w)
	_ = httpx.WriteError(w, r, http.StatusUnauthorized, httpx.ErrorDetail{
		Code: "invalid_credentials",
		// "sign-in details" rather than "email or password": an account may be signed into by a
		// username too, and a message naming only one accepted identifier tells somebody their
		// username is the wrong KIND of thing when it is simply wrong. The vagueness is also the
		// point — this one sentence answers an unknown identifier and a wrong password alike.
		Message:        "Those sign-in details were not accepted.",
		SafeNextAction: "Check the username or email and the password, then try again.",
	})
	audit.Record(audit.Event{
		Action: "auth.login", Outcome: "denied", RequestID: httpx.RequestID(r), Reason: reason,
	})
}

// HandleLogin handles POST /api/v1/auth/login.
func (h *AuthHandler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload loginRequest
	if !decodeAuthBody(w, r, &payload) {
		return
	}
	if h.users == nil {
		setSecureHeaders(w)
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "Sign-in is unavailable.", SafeNextAction: "Retry shortly.",
		})
		return
	}

	// Shape-check the identifier before the lookup, as EITHER an email or a username depending on
	// whether it carries an "@". A malformed one cannot match anything, but it must still cost the same
	// as a well-formed miss, so this falls through to the decoy verification below rather than
	// returning here.
	folded, identifierErr := foldLoginIdentifier(payload.Identifier)

	var (
		user  storage.User
		found bool
	)
	if identifierErr == nil {
		var err error
		user, found, err = h.users.FindByIdentifier(r.Context(), folded)
		if err != nil {
			setSecureHeaders(w)
			_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
				Code: "sqlite_unavailable", Message: "Sign-in is unavailable.", SafeNextAction: "Retry shortly.",
			})
			return
		}
	}

	// THE TIMING EQUALISER. Both branches run one key derivation; only the stored hash differs.
	stored := decoyHash()
	if found {
		stored = user.PasswordHash
	}
	ok, _ := auth.VerifyPassword(stored, payload.Password)
	// Belt: a decoy collision is impossible in practice, and "impossible in practice" is not a thing to
	// leave an authentication decision resting on.
	if !found {
		ok = false
	}
	if !ok {
		writeInvalidCredentials(w, r, "invalid_credentials")
		return
	}
	// THE STATUS CHECK IS HERE, AFTER THE DERIVATION, not in the lookup's WHERE clause. Filtering
	// suspended accounts out in SQL would make them answer at unknown-email speed, which leaks both
	// that the account exists and that it is suspended.
	if !user.Active() {
		writeInvalidCredentials(w, r, "suspended")
		return
	}

	// Upgrade a hash made at a lower cost. This is the ONLY moment the plaintext exists, so it has to
	// happen here rather than in startSession -- widening a signature to carry a plaintext one more
	// frame is how plaintexts end up somewhere they should not be.
	//
	// Best-effort: a failure leaves the old hash working, which still verifies. The alternative --
	// refusing a correct password because a cost upgrade failed -- would be strictly worse. It goes
	// through UpgradePasswordHash rather than SetUserPassword precisely so it does NOT revoke sessions
	// or disturb the temporary flag: the secret has not changed, only how expensively it is stored.
	if auth.NeedsRehash(user.PasswordHash) {
		if upgraded, hashErr := auth.HashPassword(payload.Password); hashErr == nil {
			if err := h.users.UpgradePasswordHash(r.Context(), user.ID, upgraded); err != nil {
				audit.Record(audit.Event{
					Action: "auth.password.rehash", Actor: user.ID, Outcome: "error",
					RequestID: httpx.RequestID(r), Reason: "store_failed",
				})
			} else {
				audit.Record(audit.Event{
					Action: "auth.password.rehash", Actor: user.ID, Outcome: "ok",
					RequestID: httpx.RequestID(r), Reason: "cost_raised",
				})
			}
		}
	}

	h.startSession(w, r, user, "auth.login")
}

// startSession mints a token, records the session, and sets the cookie. Shared by login and claim so
// the two cannot drift on fixation handling or cookie attributes.
func (h *AuthHandler) startSession(w http.ResponseWriter, r *http.Request, user storage.User, action string) {
	token, err := auth.NewSessionToken()
	if err != nil {
		// A failed CSPRNG is a broken machine. Refusing to issue a credential is the only safe answer;
		// there is deliberately no fallback token generator to reach for.
		setSecureHeaders(w)
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "token_unavailable", Message: "Sign-in is unavailable.", SafeNextAction: "Retry shortly.",
		})
		audit.Record(audit.Event{Action: action, Actor: user.ID, Outcome: "error", RequestID: httpx.RequestID(r), Reason: "csprng_failed"})
		return
	}
	// The presented token is passed as `replacing` so it is deleted in the same transaction as the
	// insert: signing in while the browser holds a live session for somebody else must not leave that
	// session alive.
	//
	// Lifetime is NoTimeExpiry and the NETWORK is what bounds the session instead: it ends when the
	// machine is seen on a different network, not after a fixed number of hours. The fingerprint is
	// taken HERE, at sign-in, so it records where the person was when they authenticated; every later
	// request compares against it. An empty fingerprint (no route, no usable interface) is stored as
	// "unknown", and a session with no recorded network is never refused for a mismatch -- a
	// measurement failure must not sign anybody out.
	now := time.Now().UTC()
	expiresAt, err := h.users.CreateAuthSession(r.Context(), storage.NewSessionInput{
		UserID:    user.ID,
		Token:     token,
		Replacing: authTokenFromRequest(r),
		Now:       now,
		Lifetime:  storage.NoTimeExpiry,
		NetworkID: h.gate.currentNetwork(),
	})
	if err != nil {
		setSecureHeaders(w)
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "Sign-in is unavailable.", SafeNextAction: "Retry shortly.",
		})
		audit.Record(audit.Event{Action: action, Actor: user.ID, Outcome: "error", RequestID: httpx.RequestID(r), Reason: "session_store_failed"})
		return
	}

	// Both of these are bookkeeping, and both are deliberately best-effort: refusing a valid sign-in
	// because a last_login_at write or a cost upgrade failed would be the worse outcome by far.
	if err := h.users.TouchUserLogin(r.Context(), user.ID, now); err != nil {
		audit.Record(audit.Event{Action: action, Actor: user.ID, Outcome: "error", RequestID: httpx.RequestID(r), Reason: "touch_failed"})
	}

	h.gate.SetAuthCookie(w, token)
	setSecureHeaders(w)
	audit.Record(audit.Event{
		Action: action, Actor: user.ID, Outcome: "ok", RequestID: httpx.RequestID(r), Reason: "session_issued",
	})
	_ = json.NewEncoder(w).Encode(sessionResponse{
		OK:                     true,
		Authenticated:          true,
		Claimed:                true,
		PasswordChangeRequired: user.PasswordTemporary,
		User:                   toAuthUserResponse(user),
		ExpiresInSeconds:       secondsUntilExpiry(expiresAt),
	})
}

// HandleLogout handles POST /api/v1/auth/logout.
//
// IT ALWAYS SUCCEEDS. This is the one deliberate exception to the fail-closed habit everywhere else in
// the auth path: an unknown or already-expired token still returns 200, because a sign-out button that
// errors after an expiry is a dead end for the person pressing it, and refusing to confirm would reveal
// whether the token was real.
func (h *AuthHandler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := authTokenFromRequest(r)
	actor := ""
	if user, ok := UserFromContext(r); ok {
		actor = user.UserID
	}
	if h.users != nil && token != "" {
		if err := h.users.DeleteAuthSession(r.Context(), token); err != nil {
			// The cookie is still cleared below. A revocation that failed server-side while the client
			// believes it logged out is worth recording, because the session stays live until it expires.
			audit.Record(audit.Event{
				Action: "auth.logout", Actor: actor, Outcome: "error",
				RequestID: httpx.RequestID(r), Reason: "revoke_failed",
			})
		}
	}
	h.gate.ClearAuthCookie(w)
	setSecureHeaders(w)
	audit.Record(audit.Event{Action: "auth.logout", Actor: actor, Outcome: "ok", RequestID: httpx.RequestID(r)})
	_ = json.NewEncoder(w).Encode(sessionResponse{OK: true, Authenticated: false, Claimed: true})
}

// HandleSession handles GET /api/v1/auth/session.
//
// IT IS NOT WRAPPED IN RequireUser, deliberately. The login screen has to call this to decide between a
// sign-in form and a claim form, and a 401 would be a worse answer than a 200 saying "nobody is signed
// in" -- the client would have to treat an expected state as an error.
func (h *AuthHandler) HandleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setSecureHeaders(w)

	claimed := true
	if h.users != nil {
		if count, err := h.users.CountUsers(r.Context()); err == nil {
			claimed = count > 0
		}
		// On a read error `claimed` stays true, which hides the claim form rather than offering it. An
		// instance that cannot count its users must not invite a stranger to create an administrator.
	}

	session := h.gate.ResolveUser(r)
	if !session.Valid() {
		_ = json.NewEncoder(w).Encode(sessionResponse{
			OK: true, Authenticated: false, Claimed: claimed,
			ClaimAvailable: !claimed && h.claim.Enabled(),
		})
		return
	}
	_ = json.NewEncoder(w).Encode(sessionResponse{
		OK: true, Authenticated: true, Claimed: true,
		PasswordChangeRequired: session.PasswordTemporary,
		User: &authUserResponse{
			ID: session.UserID, Email: session.Email, Username: session.Username,
			DisplayName: session.DisplayName, Role: session.RoleName,
		},
		ExpiresInSeconds: secondsUntilExpiry(session.ExpiresAt),
	})
}

// secondsUntilExpiry renders a deadline for the client, and reports ZERO for a session that has no
// clock deadline at all.
//
// THE ZERO IS NOT A ROUNDING ARTEFACT, it is the whole point. Sessions no longer expire by the clock,
// so ExpiresAt is the zero time, and int(time.Until(zero).Seconds()) is -9223372036 (MEASURED: the
// interval from year 1 overflows a Duration, which saturates at minInt64). The field's `omitempty`
// serialises that happily, and the UI would render it as an expiry 292 years in the past. Omitting
// the field is the honest answer to "when does this end?" when the answer is "not on a timer".
func secondsUntilExpiry(deadline time.Time) int {
	if deadline.IsZero() {
		return 0
	}
	remaining := int(time.Until(deadline).Seconds())
	if remaining < 0 {
		return 0
	}
	return remaining
}

// HandleClaim handles POST /api/v1/auth/claim: create the first Admin on an unclaimed instance.
//
// Three refusals, in this order, and the order matters. A disabled passcode is reported before the
// passcode is checked (there is nothing to check against, and saying so lets the UI explain why no form
// is offered). A wrong passcode is reported before the instance is examined, so a stranger cannot learn
// whether an instance is claimable by guessing. "Already claimed" comes last and is decided by the
// INSERT, not by a prior count.
func (h *AuthHandler) HandleClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload claimRequest
	if !decodeAuthBody(w, r, &payload) {
		return
	}
	setSecureHeaders(w)

	if !h.claim.Enabled() {
		_ = httpx.WriteError(w, r, http.StatusForbidden, httpx.ErrorDetail{
			Code:           "claim_disabled",
			Message:        "This instance cannot be claimed from the browser.",
			SafeNextAction: "Set PATRONUS_ADMIN_PASSCODE on the gateway host and restart it.",
		})
		audit.Record(audit.Event{Action: "auth.claim", Outcome: "denied", RequestID: httpx.RequestID(r), Reason: "disabled"})
		return
	}
	if !h.claim.Verify(strings.TrimSpace(payload.Passcode)) {
		_ = httpx.WriteError(w, r, http.StatusUnauthorized, httpx.ErrorDetail{
			Code:           "invalid_passcode",
			Message:        "That operator passcode is not correct.",
			SafeNextAction: "Check PATRONUS_ADMIN_PASSCODE on the gateway host.",
		})
		audit.Record(audit.Event{Action: "auth.claim", Outcome: "denied", RequestID: httpx.RequestID(r), Reason: "bad_passcode"})
		return
	}
	if h.users == nil {
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "Claiming is unavailable.", SafeNextAction: "Retry shortly.",
		})
		return
	}
	if err := auth.ValidatePassword(payload.Password); err != nil {
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "weak_password", Message: err.Error(), SafeNextAction: "Choose a longer password.",
		})
		audit.Record(audit.Event{Action: "auth.claim", Outcome: "denied", RequestID: httpx.RequestID(r), Reason: "weak_password"})
		return
	}
	hash, err := auth.HashPassword(payload.Password)
	if err != nil {
		_ = httpx.WriteError(w, r, http.StatusInternalServerError, httpx.ErrorDetail{
			Code: "hash_failed", Message: "Could not set that password.", SafeNextAction: "Retry shortly.",
		})
		return
	}

	user, err := h.users.ClaimFirstUser(r.Context(), storage.CreateUserInput{
		Email:        payload.Email,
		Username:     payload.Username,
		DisplayName:  payload.DisplayName,
		RoleName:     authz.RoleAdmin,
		PasswordHash: hash,
	})
	switch {
	case errors.Is(err, storage.ErrUserExists):
		_ = httpx.WriteError(w, r, http.StatusConflict, httpx.ErrorDetail{
			Code:           "already_claimed",
			Message:        "This instance already has an administrator.",
			SafeNextAction: "Sign in instead.",
		})
		audit.Record(audit.Event{Action: "auth.claim", Outcome: "denied", RequestID: httpx.RequestID(r), Reason: "already_claimed"})
		return
	case errors.Is(err, storage.ErrInvalidEmail), errors.Is(err, storage.ErrInvalidName),
		errors.Is(err, storage.ErrInvalidUsername), errors.Is(err, storage.ErrUsernameTaken):
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "invalid_request", Message: err.Error(), SafeNextAction: "Correct the details and try again.",
		})
		audit.Record(audit.Event{Action: "auth.claim", Outcome: "denied", RequestID: httpx.RequestID(r), Reason: "invalid_input"})
		return
	case err != nil:
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "Could not create the account.", SafeNextAction: "Retry shortly.",
		})
		audit.Record(audit.Event{Action: "auth.claim", Outcome: "error", RequestID: httpx.RequestID(r), Reason: "store_failed"})
		return
	}

	// Claiming signs you in. Otherwise the first thing the new administrator does is retype the password
	// they chose ten seconds ago.
	h.startSession(w, r, user, "auth.claim")
}

func toAuthUserResponse(user storage.User) *authUserResponse {
	return &authUserResponse{
		ID: user.ID, Email: user.Email, Username: user.Username,
		DisplayName: user.DisplayName, Role: user.RoleName,
	}
}

// changePasswordRequest is the self-service password change.
type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// HandleChangePassword handles POST /api/v1/auth/password: the signed-in person replaces their own
// password.
//
// IT REQUIRES THE CURRENT PASSWORD, although the caller already holds a valid session. The session
// alone would be enough to be convenient and not enough to be safe: whoever borrowed a signed-in
// browser could then change the password and lock the owner out of their own account. Asking for the
// current one costs the owner a few seconds during a forced change — they typed it a moment ago — and
// costs a thief the whole attack.
//
// It is the ONE route a session with a temporary password may reach, which is why it is wrapped in
// RequireUserEvenWithATemporaryPassword rather than RequireUser. Everything else refuses until this
// has been done.
func (h *AuthHandler) HandleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload changePasswordRequest
	if !decodeAuthBody(w, r, &payload) {
		return
	}
	setSecureHeaders(w)

	session, ok := UserFromContext(r)
	if !ok || h.users == nil {
		_ = httpx.WriteError(w, r, http.StatusUnauthorized, httpx.ErrorDetail{
			Code: DenialUnauthenticated, Message: "Sign in to continue.", SafeNextAction: "Sign in and retry.",
		})
		return
	}
	if err := auth.ValidatePassword(payload.NewPassword); err != nil {
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code: "weak_password", Message: err.Error(), SafeNextAction: "Choose a longer password.",
		})
		return
	}

	// The stored hash is not on the session, so it is read here. A failure to read is a 503 rather
	// than a refusal: telling somebody their current password is wrong when the database is unwell
	// would send them looking for the wrong problem.
	user, err := h.users.GetUser(r.Context(), session.UserID)
	if err != nil {
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "Could not change the password.", SafeNextAction: "Retry shortly.",
		})
		return
	}
	if verified, _ := auth.VerifyPassword(user.PasswordHash, payload.CurrentPassword); !verified {
		_ = httpx.WriteError(w, r, http.StatusUnauthorized, httpx.ErrorDetail{
			Code:           "invalid_credentials",
			Message:        "That current password is not correct.",
			SafeNextAction: "Re-enter the password you signed in with.",
		})
		audit.Record(audit.Event{
			Action: "auth.password.change", Actor: session.UserID, Outcome: "denied",
			RequestID: httpx.RequestID(r), Reason: "invalid_credentials",
		})
		return
	}
	// Refusing a no-op change is not pedantry: somebody told to replace a handover password who simply
	// retypes it would otherwise be told "done" and remain exactly where they were.
	if payload.NewPassword == payload.CurrentPassword {
		_ = httpx.WriteError(w, r, http.StatusBadRequest, httpx.ErrorDetail{
			Code:           "password_unchanged",
			Message:        "That is the password you already have.",
			SafeNextAction: "Choose a different password.",
		})
		return
	}

	hash, err := auth.HashPassword(payload.NewPassword)
	if err != nil {
		_ = httpx.WriteError(w, r, http.StatusInternalServerError, httpx.ErrorDetail{
			Code: "hash_failed", Message: "Could not set that password.", SafeNextAction: "Retry shortly.",
		})
		return
	}
	// KeepSessionToken is this caller's own token: every OTHER device is signed out, which is the
	// usual contract for a password change, and this one survives so a forced change does not bounce
	// the person back to sign-in to type the new password a second time. Temporary clears, because
	// this is the person choosing it.
	if err := h.users.SetUserPassword(r.Context(), storage.SetPasswordInput{
		UserID:           session.UserID,
		Hash:             hash,
		Temporary:        false,
		KeepSessionToken: authTokenFromRequest(r),
	}); err != nil {
		_ = httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.ErrorDetail{
			Code: "sqlite_unavailable", Message: "Could not change the password.", SafeNextAction: "Retry shortly.",
		})
		audit.Record(audit.Event{
			Action: "auth.password.change", Actor: session.UserID, Outcome: "error",
			RequestID: httpx.RequestID(r), Reason: "store_failed",
		})
		return
	}
	audit.Record(audit.Event{
		Action: "auth.password.change", Actor: session.UserID, Outcome: "ok",
		RequestID: httpx.RequestID(r), Reason: "changed",
	})
	_ = json.NewEncoder(w).Encode(sessionResponse{OK: true, Authenticated: true, Claimed: true})
}

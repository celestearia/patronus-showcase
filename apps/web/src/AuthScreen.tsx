// AuthScreen — the sign-in and claim screens, and the gate that chooses between them.
//
// BUSINESS PURPOSE: ADR-0017 made every surface authenticated, Chat included. This is the only thing a
// person sees before they are signed in, and on a brand-new install it is also how the first
// administrator account comes into being.
//
// WHY THE GATE WRAPS <App/> RATHER THAN LIVING INSIDE IT. App has five mount effects that fire before
// its single return — /healthz, user settings, the admin launcher, the session list, and a
// POST /api/chat/sessions that CREATES A ROW. An early return inside App would run all of that for
// somebody who has not signed in, so the gate has to sit outside it. App's own header comment says the
// same thing from the other direction: new display code goes in a child module, not in that file.
//
// CRITICALITY: HIGH - it is the first and only thing an unauthenticated visitor can reach. It enforces
// nothing: the gateway refuses every route independently, and this screen would be a decoration if it
// were the only check.
// DEPENDENCIES: api.fetchAuthSession / login / claimInstance / onSessionLost.
import { useCallback, useEffect, useRef, useState } from "react";
import type React from "react";

import { changeOwnPassword, claimInstance, fetchAuthSession, login, logout, onSessionLost } from "./api";
import { LockClosed, PatronusMark, ShieldCheck } from "./icons";
import { PasswordField } from "./PasswordField";
import type { AuthSessionResponse } from "./types";

// MIN_PASSWORD mirrors pkg/auth.MinPasswordBytes. The gateway is the authority and refuses a short
// password regardless; checking here lets the form say how many characters it actually measured, which
// is what distinguishes a real verdict from a hint that merely looks like one.
const MIN_PASSWORD = 12;

// What the gate is currently showing. "checking" is its own state rather than a boolean, because
// rendering the sign-in form while the session request is still in flight makes a returning person
// watch a form flash past on every reload.
type GateState =
  | { phase: "checking" }
  | { phase: "signIn"; claimAvailable: boolean; notice: string }
  | { phase: "claim" }
  // The session is valid but opened with a password somebody else chose. The gateway refuses almost
  // every route until it is replaced, so this is a screen rather than a banner — there is nothing
  // behind it that would work.
  | { phase: "choosePassword" }
  | { phase: "ready" }
  | { phase: "unreachable" };

export function AuthGate(props: { children: React.ReactNode }) {
  const [state, setState] = useState<GateState>({ phase: "checking" });

  const check = useCallback(async (notice: string) => {
    try {
      const session = await fetchAuthSession();
      setState(gateStateFor(session, notice));
    } catch {
      // The gateway did not answer. This is NOT the sign-in screen: offering a password box to somebody
      // whose gateway is down invites them to conclude their password is wrong.
      setState({ phase: "unreachable" });
    }
  }, []);

  useEffect(() => {
    void check("");
  }, [check]);

  // A session can end underneath the person — it expires, an operator suspends the account, somebody
  // resets the password. api.ts turns the first 401 into exactly one notification, and the answer is to
  // put them back in front of the sign-in screen WITH A REASON, because a form that silently reappears
  // is indistinguishable from a mis-click.
  useEffect(
    () =>
      onSessionLost(() => {
        setState((current) =>
          current.phase === "ready"
            ? { phase: "signIn", claimAvailable: false, notice: "Your session ended. Sign in to carry on." }
            : current
        );
      }),
    []
  );

  switch (state.phase) {
    case "checking":
      // Deliberately not a spinner: this resolves in a few milliseconds on loopback, and a spinner that
      // flashes is more distracting than a quiet moment.
      return <div className="auth-screen" aria-busy="true" />;
    case "unreachable":
      return (
        <AuthShell title="Patronus is not answering" icon={<LockClosed size={20} />}>
          <p className="settings-hint">
            The gateway did not respond, so there is nothing to sign in to yet. Check that it is running
            on this machine, then reload.
          </p>
          <div className="auth-actions">
            <button type="button" className="settings-save" onClick={() => void check("")}>
              Try again
            </button>
          </div>
        </AuthShell>
      );
    case "claim":
      return <ClaimScreen onClaimed={(changeRequired) =>
        setState({ phase: changeRequired ? "choosePassword" : "ready" })} />;
    case "choosePassword":
      return <ChoosePasswordScreen onChosen={() => setState({ phase: "ready" })} />;
    case "signIn":
      return (
        <SignInScreen
          notice={state.notice}
          claimAvailable={state.claimAvailable}
          onSignedIn={(changeRequired) =>
            setState({ phase: changeRequired ? "choosePassword" : "ready" })}
          onClaim={() => setState({ phase: "claim" })}
        />
      );
    case "ready":
      return <>{props.children}</>;
  }
}

// gateStateFor maps one session response onto what to show.
//
// An unclaimed instance with NO configured passcode is the awkward case, and it gets the sign-in screen
// with an explanation rather than a claim form: there is no credential that would let the claim succeed,
// so offering the form would be offering a dead end.
function gateStateFor(session: AuthSessionResponse, notice: string): GateState {
  if (session.authenticated) {
    return session.password_change_required ? { phase: "choosePassword" } : { phase: "ready" };
  }
  if (!session.claimed) {
    return session.claim_available
      ? { phase: "claim" }
      : {
          phase: "signIn",
          claimAvailable: false,
          notice:
            "This instance has no accounts yet, and no operator passcode is configured, so one cannot be created from here. Set PATRONUS_ADMIN_PASSCODE on the gateway host and restart it."
        };
  }
  return { phase: "signIn", claimAvailable: false, notice };
}

// AuthShell is the chrome both screens share: the brand, a heading, and a single column.
//
// It renders OUTSIDE .app-shell, so it carries its own ground rather than inheriting the frame's.
function AuthShell(props: { title: string; icon: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="auth-screen">
      <main className="auth-card" aria-labelledby="auth-heading">
        <header className="auth-head">
          <span className="auth-mark" aria-hidden="true">
            <PatronusMark size={28} />
          </span>
          <h1 className="auth-title" id="auth-heading">
            {props.title}
          </h1>
          <span className="auth-head-icon" aria-hidden="true">
            {props.icon}
          </span>
        </header>
        {props.children}
      </main>
    </div>
  );
}

// liveValue reads what the FIELD actually holds, falling back to component state.
//
// WHY THIS EXISTS, because it looks redundant next to a controlled input: a password manager (and
// Chrome's own autofill) can write to an input's .value WITHOUT firing React's synthetic onChange. The
// component's state then stays empty while the field visibly holds a password, and anything derived
// from that state is wrong — a submit button disabled for "incompleteness", most damagingly, which
// leaves somebody looking at a filled 17-character password next to a dead button and a hint reading
// "at least 12 characters". That was a real report, and this is the fix: at submit time the DOM is the
// authority, because the DOM is what the person can see.
function liveValue(ref: React.RefObject<HTMLInputElement | null>, fallback: string): string {
  return ref.current?.value ?? fallback;
}

function SignInScreen(props: {
  notice: string;
  claimAvailable: boolean;
  onSignedIn: (passwordChangeRequired: boolean) => void;
  onClaim: () => void;
}) {
  const [identifier, setIdentifier] = useState("");
  const [password, setPassword] = useState("");
  const [status, setStatus] = useState<"idle" | "submitting" | "error">("idle");
  const [message, setMessage] = useState("");
  const identifierRef = useRef<HTMLInputElement | null>(null);
  const passwordRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    identifierRef.current?.focus();
  }, []);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (status === "submitting") {
      return;
    }
    const identifierValue = liveValue(identifierRef, identifier).trim();
    const passwordValue = liveValue(passwordRef, password);
    // Checked HERE rather than by disabling the button. A disabled control states no reason, so
    // whatever text sits nearest gets read as the cause — which is exactly how a static "at least 12
    // characters" hint came to look like a complaint about a 17-character password.
    if (identifierValue === "" || passwordValue === "") {
      setStatus("error");
      setMessage("Enter your username or email, and your password.");
      return;
    }
    setStatus("submitting");
    try {
      const session = await login(identifierValue, passwordValue);
      // A handover password signs in successfully and then goes no further: the gateway refuses every
      // other route, so the client has to show the change screen rather than the app.
      props.onSignedIn(session.password_change_required === true);
    } catch (error) {
      const tag = error instanceof Error ? error.message : "";
      setStatus("error");
      setPassword(""); // never leave a rejected credential in the field
      // Keyed on the CAUSE where the gateway gives one. It deliberately does NOT distinguish an unknown
      // identifier from a wrong password — the gateway returns one answer for both so that this screen
      // cannot tell somebody which accounts exist, and inventing a distinction here would undo that.
      setMessage(
        tag.includes("invalid_credentials") || tag.includes(":401")
          ? "Those sign-in details were not accepted."
          : tag.includes("sqlite_unavailable") || tag.includes(":503")
            ? "Patronus cannot sign anyone in right now. Try again in a moment."
            : tag.includes(":429")
              ? "Too many attempts. Wait a moment and try again."
              : "Sign-in was refused, and the gateway did not say why. Check the gateway log."
      );
    }
  }

  const describedBy = status === "error" ? "auth-error" : props.notice ? "auth-notice" : undefined;

  return (
    <AuthShell title="Sign in to Patronus" icon={<LockClosed size={20} />}>
      <form className="auth-form" onSubmit={(e) => void submit(e)}>
        {props.notice ? (
          <p className="settings-hint" id="auth-notice" role="status">
            {props.notice}
          </p>
        ) : null}
        <div className="settings-field">
          <label className="settings-label" htmlFor="auth-identifier">
            Username or email
          </label>
          {/* type="text", NOT type="email". An email input makes the browser refuse to submit a bare
              username as "not a valid email address" — a validation message about the wrong rule, from
              the one layer that cannot be told the field accepts two kinds of thing. */}
          <input
            id="auth-identifier"
            ref={identifierRef}
            type="text"
            className="settings-input"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            value={identifier}
            onChange={(e) => setIdentifier(e.target.value)}
            aria-invalid={status === "error"}
            aria-describedby={describedBy}
          />
        </div>
        <PasswordField
          id="auth-password"
          label="Password"
          value={password}
          onChange={setPassword}
          autoComplete="current-password"
          invalid={status === "error"}
          inputRef={passwordRef}
        />
        {status === "error" ? (
          <p className="settings-note-error" id="auth-error" role="alert">
            {message}
          </p>
        ) : null}
        <div className="auth-actions">
          {/* Disabled ONLY while a request is in flight. Gating it on "completeness" read from React
              state is what broke under autofill, and a button that is dead for an unexplained reason is
              worse than one that explains itself on click. */}
          <button type="submit" className="settings-save" disabled={status === "submitting"}>
            {status === "submitting" ? "Signing in…" : "Sign in"}
          </button>
        </div>
        {props.claimAvailable ? (
          <button type="button" className="auth-link" onClick={props.onClaim}>
            Set up the first administrator instead
          </button>
        ) : null}
        <p className="settings-hint auth-foot">
          Patronus runs on this machine. Nothing you type here leaves it, and there is no password reset
          — an administrator sets passwords from the Access section.
        </p>
      </form>
    </AuthShell>
  );
}

// ClaimScreen creates the first administrator on an instance that has no accounts.
//
// It asks for the operator passcode as well as the new account's details, because the passcode is what
// proves the person at the browser is the one who installed the gateway. It is the ONLY thing the
// passcode still does.
function ClaimScreen(props: { onClaimed: (passwordChangeRequired: boolean) => void }) {
  const [passcode, setPasscode] = useState("");
  const [email, setEmail] = useState("");
  const [username, setUsername] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [status, setStatus] = useState<"idle" | "submitting" | "error">("idle");
  const [message, setMessage] = useState("");
  const passcodeRef = useRef<HTMLInputElement | null>(null);
  const nameRef = useRef<HTMLInputElement | null>(null);
  const emailRef = useRef<HTMLInputElement | null>(null);
  const usernameRef = useRef<HTMLInputElement | null>(null);
  const passwordRef = useRef<HTMLInputElement | null>(null);
  const confirmRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    passcodeRef.current?.focus();
  }, []);

  // The live mismatch warning is driven from state, which is all it can be — it has to update as the
  // person types. It is only a hint; submit() re-checks from the fields, so autofill filling both
  // boxes at once cannot produce a false mismatch.
  const mismatch = confirm !== "" && confirm !== password;
  // Set when SUBMIT found a mismatch. Needed because autofill can fill both boxes without React
  // seeing either, in which case `mismatch` above is false and the inline message would never appear.
  const [submitMismatch, setSubmitMismatch] = useState(false);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (status === "submitting") {
      return;
    }
    // Read the fields, not the state. See liveValue.
    const passcodeValue = liveValue(passcodeRef, passcode).trim();
    const nameValue = liveValue(nameRef, displayName).trim();
    const emailValue = liveValue(emailRef, email).trim();
    const usernameValue = liveValue(usernameRef, username).trim();
    const passwordValue = liveValue(passwordRef, password);
    const confirmValue = liveValue(confirmRef, confirm);

    // Each refusal NAMES the field and MOVES FOCUS to it, and the short-password one states the count
    // it measured.
    //
    // That count is the whole point: "that password is 9 characters, use at least 12" cannot be
    // mistaken for a wrong complaint about a 17-character password, which is what a bare "at least 12
    // characters" sitting under a filled field managed to be.
    //
    // The mismatch case carries an EMPTY message on purpose. The confirm field already renders its own
    // field-scoped error, wired to it by aria-describedby, and adding a form-level copy put the same
    // fact on screen twice in two different wordings — which is worse than saying it once. Focus is the
    // whole response there: it takes the person to the message that already exists.
    const problems: { message: string; field: React.RefObject<HTMLInputElement | null> }[] = [
      { message: passcodeValue === "" ? "Enter the operator passcode." : "", field: passcodeRef },
      { message: nameValue === "" ? "Enter your name." : "", field: nameRef },
      { message: emailValue === "" ? "Enter your email." : "", field: emailRef },
      {
        // Checked here so the person is told the rule before a round-trip, and told WHICH rule. The
        // gateway refuses the same value independently; this only saves them the trip.
        message: usernameValue.includes("@")
          ? "A username cannot contain an at-sign. Leave it blank to sign in with your email."
          : "",
        field: usernameRef
      },
      {
        message:
          passwordValue.length < MIN_PASSWORD
            ? `That password is ${passwordValue.length} character${passwordValue.length === 1 ? "" : "s"}. Use at least ${MIN_PASSWORD}.`
            : "",
        field: passwordRef
      }
    ];
    const firstEmpty = problems.find((candidate) => candidate.message !== "");
    const mismatched = confirmValue !== passwordValue;
    setSubmitMismatch(mismatched && !firstEmpty);
    if (firstEmpty || mismatched) {
      const target = firstEmpty ?? { message: "", field: confirmRef };
      setStatus("error");
      setMessage(target.message);
      target.field.current?.focus();
      return;
    }

    setStatus("submitting");
    try {
      const session = await claimInstance({
        passcode: passcodeValue,
        email: emailValue,
        username: usernameValue,
        displayName: nameValue,
        password: passwordValue
      });
      // Claiming never produces a handover password — the person choosing it IS the owner — but the
      // response is read rather than assumed, so the two cannot drift.
      props.onClaimed(session.password_change_required === true);
    } catch (error) {
      const tag = error instanceof Error ? error.message : "";
      setStatus("error");
      setMessage(
        tag.includes("invalid_passcode")
          ? "That operator passcode was not accepted. It is PATRONUS_ADMIN_PASSCODE on the gateway host."
          : tag.includes("claim_disabled")
            ? "No operator passcode is configured, so this instance cannot be claimed from here. Set PATRONUS_ADMIN_PASSCODE and restart the gateway."
            : tag.includes("already_claimed")
              ? "This instance already has an administrator. Reload and sign in instead."
              : tag.includes("weak_password")
                ? "That password is too short. Use at least 12 characters."
                : tag.includes("invalid_request")
                  ? "Check the email and name and try again."
                  : "Setup was refused, and the gateway did not say why. Check the gateway log."
      );
    }
  }

  return (
    <AuthShell title="Set up Patronus" icon={<ShieldCheck size={20} />}>
      <form className="auth-form" onSubmit={(e) => void submit(e)}>
        <p className="settings-hint">
          This instance has no accounts yet. The operator passcode confirms you are setting up the
          machine Patronus runs on; the account you create here holds the Admin role and can add the
          rest of your team from the Access section.
        </p>
        <div className="settings-field">
          <label className="settings-label" htmlFor="claim-passcode">
            Operator passcode
          </label>
          <input
            id="claim-passcode"
            ref={passcodeRef}
            type="password"
            className="settings-input"
            autoComplete="off"
            value={passcode}
            onChange={(e) => setPasscode(e.target.value)}
            aria-invalid={status === "error"}
          />
          <p className="settings-hint">Set as PATRONUS_ADMIN_PASSCODE on this machine.</p>
        </div>
        <div className="settings-row-2">
          <div className="settings-field">
            <label className="settings-label" htmlFor="claim-name">
              Your name
            </label>
            <input
              id="claim-name"
              ref={nameRef}
              type="text"
              className="settings-input"
              autoComplete="name"
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
            />
          </div>
          <div className="settings-field">
            <label className="settings-label" htmlFor="claim-email">
              Email
            </label>
            <input
              id="claim-email"
              ref={emailRef}
              type="email"
              className="settings-input"
              autoComplete="username"
              autoCapitalize="none"
              spellCheck={false}
              value={email}
              onChange={(e) => setEmail(e.target.value)}
            />
          </div>
        </div>
        <div className="settings-field">
          {/* The chip is a SIBLING of the label, not a child. Inside it, the label's text content
              becomes "Username optional" — which is the field's accessible name, and is also what any
              by-label lookup has to match. Keeping it outside leaves the name exactly "Username".
              Optionality is not lost: it is in the hint this input points at with aria-describedby,
              where it belongs as a description rather than welded into the control's name. */}
          <div className="settings-label-row">
            <label className="settings-label" htmlFor="claim-username">
              Username
            </label>
            <span className="auth-optional" aria-hidden="true">
              optional
            </span>
          </div>
          <input
            id="claim-username"
            ref={usernameRef}
            type="text"
            className="settings-input"
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            value={username}
            aria-describedby="claim-username-hint"
            onChange={(e) => setUsername(e.target.value)}
          />
          <p className="settings-hint" id="claim-username-hint">
            Optional. A shorter handle to sign in with instead of your email — no at-sign, no spaces.
            Leave it blank and your email is the only way in.
          </p>
        </div>
        {/* Hint phrased as a requirement rather than a measurement: "At least 12 characters" sitting
            under a filled field reads as a complaint about what is in it. The verdict, when there is
            one, names the count it measured. */}
        <PasswordField
          id="claim-password"
          label="Password"
          value={password}
          onChange={setPassword}
          autoComplete="new-password"
          hint={`Must be at least ${MIN_PASSWORD} characters. There is no reset, so pick something you keep.`}
          inputRef={passwordRef}
        />
        <div className="settings-field">
          <PasswordField
            id="claim-confirm"
            label="Confirm password"
            value={confirm}
            onChange={setConfirm}
            autoComplete="new-password"
            invalid={mismatch || submitMismatch}
            inputRef={confirmRef}
          />
          {mismatch || submitMismatch ? (
            <p className="settings-note-error" id="claim-mismatch" role="alert">
              These two passwords do not match.
            </p>
          ) : null}
        </div>
        {status === "error" && message !== "" ? (
          <p className="settings-note-error" role="alert">
            {message}
          </p>
        ) : null}
        <div className="auth-actions">
          {/* In-flight only, for the same reason as the sign-in button. */}
          <button type="submit" className="settings-save" disabled={status === "submitting"}>
            {status === "submitting" ? "Creating…" : "Create administrator"}
          </button>
        </div>
      </form>
    </AuthShell>
  );
}

// ChoosePasswordScreen is the forced change: the person signed in with a password an administrator
// chose, and the gateway refuses almost everything until they replace it.
//
// IT HAS NO WAY PAST IT except choosing a password, and that is deliberate — the gateway would refuse
// the app anyway, so offering a "later" button would offer a door into a wall. Signing out is the one
// alternative, because being stuck with no exit at all is worse than leaving.
function ChoosePasswordScreen(props: { onChosen: () => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [status, setStatus] = useState<"idle" | "submitting" | "error">("idle");
  const [message, setMessage] = useState("");
  const currentRef = useRef<HTMLInputElement | null>(null);
  const nextRef = useRef<HTMLInputElement | null>(null);
  const confirmRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    currentRef.current?.focus();
  }, []);

  const mismatch = confirm !== "" && confirm !== next;

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (status === "submitting") {
      return;
    }
    const currentValue = liveValue(currentRef, current);
    const nextValue = liveValue(nextRef, next);
    const confirmValue = liveValue(confirmRef, confirm);

    const problem =
      currentValue === ""
        ? "Enter the password you just signed in with."
        : nextValue.length < MIN_PASSWORD
          ? `That password is ${nextValue.length} character${nextValue.length === 1 ? "" : "s"}. Use at least ${MIN_PASSWORD}.`
          : nextValue === currentValue
            ? "Choose a password different from the one you were given."
            : confirmValue !== nextValue
              ? "The two new passwords do not match."
              : "";
    if (problem !== "") {
      setStatus("error");
      setMessage(problem);
      return;
    }

    setStatus("submitting");
    try {
      await changeOwnPassword(currentValue, nextValue);
      props.onChosen();
    } catch (error) {
      const tag = error instanceof Error ? error.message : "";
      setStatus("error");
      setMessage(
        tag.includes("invalid_credentials")
          ? "That is not the password you signed in with."
          : tag.includes("password_unchanged")
            ? "That is the password you already have. Choose a different one."
            : tag.includes("weak_password")
              ? `Use at least ${MIN_PASSWORD} characters.`
              : tag.includes("sqlite_unavailable")
                ? "Patronus could not save that. Try again in a moment."
                : "The change was refused, and the gateway did not say why. Check the gateway log."
      );
    }
  }

  return (
    <AuthShell title="Choose your own password" icon={<LockClosed size={20} />}>
      <form className="auth-form" onSubmit={(e) => void submit(e)}>
        <p className="settings-hint">
          The password you signed in with was set by an administrator, so more than one person knows
          it. Choose one only you know to carry on. Your other devices will be signed out.
        </p>
        <PasswordField
          id="change-current"
          label="Password you signed in with"
          value={current}
          onChange={setCurrent}
          autoComplete="current-password"
          invalid={status === "error"}
          inputRef={currentRef}
        />
        <PasswordField
          id="change-next"
          label="New password"
          value={next}
          onChange={setNext}
          autoComplete="new-password"
          hint={`Must be at least ${MIN_PASSWORD} characters. There is no reset, so pick something you keep.`}
          inputRef={nextRef}
        />
        <div className="settings-field">
          <PasswordField
            id="change-confirm"
            label="Confirm new password"
            value={confirm}
            onChange={setConfirm}
            autoComplete="new-password"
            invalid={mismatch}
            inputRef={confirmRef}
          />
          {mismatch ? (
            <p className="settings-note-error" role="alert">
              The two new passwords do not match.
            </p>
          ) : null}
        </div>
        {status === "error" && message !== "" ? (
          <p className="settings-note-error" role="alert">
            {message}
          </p>
        ) : null}
        <div className="auth-actions">
          <button type="submit" className="settings-save" disabled={status === "submitting"}>
            {status === "submitting" ? "Saving…" : "Set my password"}
          </button>
        </div>
        {/* The only alternative. Being stuck behind a screen with no exit is worse than leaving, and
            the gateway refuses the app regardless, so there is nothing else honest to offer.
            A FAILED sign-out is reported rather than dropped: this chained .then(reload) off a logout()
            documented as "always succeeds", so a gateway that did not answer rejected the promise and
            the button did nothing at all — no reload, no message, on the one screen with no other way
            out. */}
        <button
          type="button"
          className="auth-link"
          onClick={() => {
            logout().then(
              () => window.location.reload(),
              (err: unknown) => {
                setStatus("error");
                setMessage(
                  (err instanceof Error ? err.message : "The sign-out did not complete.") + " Try again."
                );
              }
            );
          }}
        >
          Sign out instead
        </button>
      </form>
    </AuthShell>
  );
}

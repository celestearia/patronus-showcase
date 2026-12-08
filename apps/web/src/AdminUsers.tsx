// AdminUsers — the user directory, in the admin plane's Access section.
//
// BUSINESS PURPOSE: the operator-to-role mapping this section used to carry a card ADMITTING was
// missing ("there is no user directory yet… what is missing is the operator-to-role mapping, which
// arrives with the identity layer"). This is that mapping. It is also the only way to add a second
// person to an instance, so without it a claimed gateway would be a directory of one.
//
// CRITICALITY: HIGH - these controls can grant somebody else the Admin role, which reaches a surface
// that hosts a real PTY. Every refusal shown here comes from the gateway rather than being re-derived:
// "the last remaining administrator cannot be removed" is a fact only the gateway can establish, and a
// client-side guess would eventually disagree with it.
// DEPENDENCIES: api.fetchAdminUsers / createAdminUser / updateAdminUser / setAdminUserPassword /
// deleteAdminUser; the role catalog comes from the Roles card beside this one, which already fetches it.
import { useCallback, useEffect, useRef, useState } from "react";

import {
  createAdminUser,
  deleteAdminUser,
  fetchAdminUsers,
  fetchAuthSession,
  setAdminUserPassword,
  updateAdminUser
} from "./api";
import { Check, LockClosed, Trash2, Warning } from "./icons";
import { PasswordField } from "./PasswordField";
import type { AdminUser } from "./types";

// MIN_PASSWORD mirrors pkg/auth.MinPasswordBytes. It is duplicated deliberately and narrowly: the
// gateway is the authority and refuses a short password regardless, but disabling the button locally
// saves a round-trip to be told something the form already knew. The comment is the link between them.
const MIN_PASSWORD = 12;

// liveValue reads what the FIELD holds, falling back to component state.
//
// Same reason as AuthScreen's copy, and the same bug: a password manager can write to an input's
// .value without firing React's onChange, so state stays empty while the field visibly holds a
// password. A "new password" field is the MOST likely place for that — generating one is exactly when
// a manager writes directly — and anything gated on that state then goes dead with no reason given.
//
// Duplicated rather than shared: these are two unrelated screens, and a four-line helper in each is a
// smaller cost than a module existing only to be imported twice.
function liveValue(ref: React.RefObject<HTMLInputElement | null>, fallback: string): string {
  return ref.current?.value ?? fallback;
}

type Draft = { displayName: string; username: string; role: string; status: string };

export function UserDirectoryCard(props: { roles: string[] }) {
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [confirmDelete, setConfirmDelete] = useState("");
  const [resetting, setResetting] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const newPasswordRef = useRef<HTMLInputElement | null>(null);
  // Who is doing the resetting, read from the session rather than threaded down through App and
  // AdminSurface as a prop — it is needed in exactly one place, to word one hint.
  //
  // The GATEWAY decides whether a reset is a handover: it compares the actor with the target. This is
  // only used to say the right thing beforehand, and it fails toward the HANDOVER wording when
  // unknown, which is the common case and the one with consequences worth warning about.
  const [actorId, setActorId] = useState("");
  useEffect(() => {
    fetchAuthSession()
      .then((session) => setActorId(session.user?.id ?? ""))
      .catch(() => setActorId(""));
  }, []);

  const load = useCallback(() => {
    fetchAdminUsers()
      .then((page) => {
        setUsers(page.users);
        setDrafts({}); // a reload discards half-made edits rather than re-applying them to new rows
      })
      .catch(() => setError("Could not read the directory from the gateway."));
  }, []);
  useEffect(load, [load]);

  // run wraps every mutation: it shows the gateway's own refusal, and reloads on success so what is on
  // screen is what the gateway holds rather than what this component hoped it would hold.
  const run = (key: string, action: () => Promise<void>) => {
    setBusy(key);
    setError("");
    action()
      .then(load)
      .catch((cause: Error) => setError(cause.message))
      .finally(() => setBusy(""));
  };

  const draftFor = (user: AdminUser): Draft =>
    drafts[user.id] ?? {
      displayName: user.display_name,
      username: user.username,
      role: user.role,
      status: user.status
    };

  const edit = (user: AdminUser, change: Partial<Draft>) =>
    setDrafts((all) => ({ ...all, [user.id]: { ...draftFor(user), ...change } }));

  const dirty = (user: AdminUser) => {
    const draft = draftFor(user);
    return (
      draft.displayName !== user.display_name ||
      draft.username !== user.username ||
      draft.role !== user.role ||
      draft.status !== user.status
    );
  };

  if (!users) {
    return (
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">People</h3>
        {error ? <p className="admin-note-box">{error}</p> : <p className="admin-card-loading">Reading the directory…</p>}
      </section>
    );
  }

  return (
    <>
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">People</h3>
        <p className="admin-card-sub">
          Who has an account, and which role each one holds. A role decides what the gateway lets that
          person do; the permissions behind each role are the card above.
        </p>
        {error ? <p className="admin-note-box">{error}</p> : null}

        {/* The wrapper scrolls rather than the page: a table is one of the three things layout.md lets
            exceed the viewport width, and it keeps the rest of the card readable on a narrow window. */}
        <div className="admin-table-scroll" role="region" aria-label="User directory" tabIndex={0}>
          <table className="admin-table">
            <thead>
              <tr>
                <th scope="col">Person</th>
                <th scope="col">Username</th>
                <th scope="col">Role</th>
                <th scope="col">Status</th>
                <th scope="col" className="admin-table-num">Sessions</th>
                <th scope="col">Last signed in</th>
                <th scope="col">
                  {/* An empty header would read as a missing label to a screen reader. */}
                  <span className="admin-table-sr">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {users.map((user) => {
                const draft = draftFor(user);
                const rowBusy = busy === user.id;
                return (
                  <tr key={user.id}>
                    <th scope="row">
                      <input
                        className="settings-input admin-table-input"
                        type="text"
                        aria-label={`Display name for ${user.email}`}
                        value={draft.displayName}
                        disabled={rowBusy}
                        onChange={(event) => edit(user, { displayName: event.target.value })}
                      />
                      <span className="admin-table-meta">{user.email}</span>
                    </th>
                    <td>
                      {/* Optional, and the placeholder has to say so as an INVITATION. It read "email
                          only", which describes the ACCOUNT ("signs in by email only") but parses as a
                          rule about the FIELD ("this box takes an email") — so an admin looking for
                          where to add a handle read an editable input as locked, and concluded the
                          product could not do what its own sign-in screen offers. The emptiness already
                          carries the account fact: the column is "Username", the row shows the email
                          under the name, so a blank cell IS "email only". What the placeholder owes the
                          reader is that typing here is allowed. */}
                      <input
                        className="settings-input admin-table-input"
                        type="text"
                        autoCapitalize="none"
                        spellCheck={false}
                        placeholder="add a username"
                        aria-label={`Username for ${user.email}`}
                        value={draft.username}
                        disabled={rowBusy}
                        onChange={(event) => edit(user, { username: event.target.value })}
                      />
                    </td>
                    <td>
                      <select
                        className="settings-input admin-table-input"
                        aria-label={`Role for ${user.email}`}
                        value={draft.role}
                        disabled={rowBusy}
                        onChange={(event) => edit(user, { role: event.target.value })}
                      >
                        {/* The person's CURRENT role is offered even if the catalog no longer lists it,
                            so a row never silently re-assigns itself to whatever happens to be first. */}
                        {(props.roles.includes(draft.role) ? props.roles : [draft.role, ...props.roles]).map(
                          (role) => (
                            <option key={role} value={role}>
                              {role}
                            </option>
                          )
                        )}
                      </select>
                    </td>
                    <td>
                      <select
                        className="settings-input admin-table-input"
                        aria-label={`Status for ${user.email}`}
                        value={draft.status}
                        disabled={rowBusy}
                        onChange={(event) => edit(user, { status: event.target.value })}
                      >
                        <option value="active">Active</option>
                        <option value="suspended">Suspended</option>
                      </select>
                      {/* A handover that has not landed yet. It tells an operator the difference
                          between "I gave them a password" and "they have made it their own", which is
                          the only way to know whether to chase somebody. */}
                      {user.temporary_password ? (
                        <span className="admin-table-chip">temporary password</span>
                      ) : null}
                    </td>
                    {/* Right-aligned and tabular, per components.md: a column of counts is read by
                        comparing digits, which proportional figures make harder. */}
                    <td className="admin-table-num settings-mono">{user.signed_in_sessions}</td>
                    <td className="admin-table-meta">{user.last_login_at ? formatStamp(user.last_login_at) : "never"}</td>
                    <td>
                      {/* ICON BUTTONS, each with an aria-label naming the action AND the person.
                          Three word-labelled buttons per row cost more width than the data they sit
                          beside, and in a directory the row is the content. The label is not optional
                          decoration here: with one row per person, "Delete" alone would be ambiguous
                          to anyone navigating by control, so every label carries the email. `title`
                          gives the same text to a sighted mouse user on hover. */}
                      <div className="admin-table-actions">
                        <button
                          type="button"
                          className="admin-icon-btn"
                          disabled={!dirty(user) || draft.displayName.trim() === "" || rowBusy}
                          aria-label={`Save changes to ${user.email}`}
                          title={rowBusy ? "Saving…" : "Save changes"}
                          onClick={() =>
                            run(user.id, () =>
                              updateAdminUser(user.id, {
                                displayName: draft.displayName.trim(),
                                username: draft.username.trim(),
                                role: draft.role,
                                status: draft.status
                              })
                            )
                          }
                        >
                          <Check size={16} />
                        </button>
                        <button
                          type="button"
                          className="admin-icon-btn"
                          disabled={rowBusy}
                          aria-label={`Set a new password for ${user.email}`}
                          aria-expanded={resetting === user.id}
                          title="Set a new password"
                          onClick={() => {
                            setResetting(resetting === user.id ? "" : user.id);
                            setNewPassword("");
                          }}
                        >
                          <LockClosed size={16} />
                        </button>
                        {/* Two-click delete, the same shape the Threads tab uses: one click arms, the
                            second commits. A native confirm() cannot be styled, cannot be tested, and
                            is blocked outright in some contexts.
                            ARMING CHANGES THE ICON AND THE LABEL, not just a colour: an icon-only
                            control whose only armed signal was a tint would be invisible to anyone who
                            cannot see it, and indistinguishable from its resting state to anyone who
                            can but was not looking. */}
                        <button
                          type="button"
                          className={`admin-icon-btn admin-icon-btn--danger ${confirmDelete === user.id ? "is-armed" : ""}`}
                          disabled={rowBusy}
                          aria-label={
                            confirmDelete === user.id
                              ? `Confirm deleting ${user.email}`
                              : `Delete ${user.email}`
                          }
                          title={confirmDelete === user.id ? "Click again to delete" : "Delete"}
                          onClick={() => {
                            if (confirmDelete === user.id) {
                              setConfirmDelete("");
                              run(user.id, () => deleteAdminUser(user.id));
                              return;
                            }
                            setConfirmDelete(user.id);
                          }}
                        >
                          {confirmDelete === user.id ? <Warning size={16} /> : <Trash2 size={16} />}
                        </button>
                      </div>
                      {resetting === user.id ? (
                        <div className="admin-table-reset">
                          <PasswordField
                            id={`reset-${user.id}`}
                            label={`New password for ${user.email}`}
                            value={newPassword}
                            onChange={setNewPassword}
                            autoComplete="new-password"
                            hint={
                              user.id === actorId
                                ? `At least ${MIN_PASSWORD} characters. This is your own account, so it stays yours — you will not be asked to change it again.`
                                : `At least ${MIN_PASSWORD} characters. They will be asked to replace it the first time they sign in, and every device of theirs is signed out now.`
                            }
                            inputRef={newPasswordRef}
                          />
                          {/* Disabled only while the row is busy. Gating it on a length read from
                              React state is what goes dead under autofill. */}
                          <button
                            type="button"
                            className="admin-action-btn"
                            disabled={rowBusy}
                            onClick={() => {
                              const value = liveValue(newPasswordRef, newPassword);
                              if (value.length < MIN_PASSWORD) {
                                setError(
                                  `That password is ${value.length} character${value.length === 1 ? "" : "s"}. Use at least ${MIN_PASSWORD}.`
                                );
                                return;
                              }
                              run(user.id, () =>
                                setAdminUserPassword(user.id, value).then(() => {
                                  setResetting("");
                                  setNewPassword("");
                                })
                              );
                            }}
                          >
                            Set
                          </button>
                        </div>
                      ) : null}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <p className="admin-card-hint">
          Setting a password also signs that person out everywhere, which is the point when a password is
          being reset because it leaked. Suspending does the same and is reversible; deleting removes
          their threads with them.
        </p>
      </section>

      <NewUserCard roles={props.roles} busy={busy === "__new"} onCreate={(input) =>
        run("__new", () => createAdminUser(input))
      } />
    </>
  );
}

function NewUserCard(props: {
  roles: string[];
  busy: boolean;
  onCreate: (input: { email: string; username: string; displayName: string; role: string; password: string }) => void;
}) {
  const [email, setEmail] = useState("");
  const [username, setUsername] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [role, setRole] = useState("");
  const [password, setPassword] = useState("");
  const [problem, setProblem] = useState("");
  const nameRef = useRef<HTMLInputElement | null>(null);
  const emailRef = useRef<HTMLInputElement | null>(null);
  const usernameRef = useRef<HTMLInputElement | null>(null);
  const passwordRef = useRef<HTMLInputElement | null>(null);

  // The role defaults to the catalog's first entry once it arrives, rather than to a hardcoded "User":
  // an instance whose roles were renamed would otherwise offer a role that does not exist.
  const chosenRole = role || props.roles[0] || "";

  return (
    <section className="admin-card">
      <h3 className="admin-card-title">Add someone</h3>
      <div className="settings-fields">
        <div className="settings-field">
          <label className="settings-label" htmlFor="new-user-name">Name</label>
          <input
            id="new-user-name"
            ref={nameRef}
            className="settings-input"
            type="text"
            value={displayName}
            disabled={props.busy}
            onChange={(event) => setDisplayName(event.target.value)}
          />
        </div>
        <div className="settings-field">
          <label className="settings-label" htmlFor="new-user-email">Email</label>
          <input
            id="new-user-email"
            ref={emailRef}
            className="settings-input"
            type="email"
            autoCapitalize="none"
            spellCheck={false}
            value={email}
            disabled={props.busy}
            onChange={(event) => setEmail(event.target.value)}
          />
        </div>
        <div className="settings-field">
          {/* Chip outside the label, so the accessible name stays exactly "Username"; optionality is
              carried by the hint this input points at. Same reasoning as the setup form. */}
          <div className="settings-label-row">
            <label className="settings-label" htmlFor="new-user-username">
              Username
            </label>
            <span className="auth-optional" aria-hidden="true">
              optional
            </span>
          </div>
          <input
            id="new-user-username"
            ref={usernameRef}
            className="settings-input"
            type="text"
            autoCapitalize="none"
            spellCheck={false}
            value={username}
            disabled={props.busy}
            aria-describedby="new-user-username-hint"
            onChange={(event) => setUsername(event.target.value)}
          />
          <p className="settings-hint" id="new-user-username-hint">
            Optional. A handle they can sign in with instead of their email — no at-sign, no spaces.
            Leave it blank and the email is the only way in.
          </p>
        </div>
        <div className="settings-field">
          <label className="settings-label" htmlFor="new-user-role">Role</label>
          <select
            id="new-user-role"
            className="settings-input"
            value={chosenRole}
            disabled={props.busy}
            onChange={(event) => setRole(event.target.value)}
          >
            {props.roles.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </select>
        </div>
        {/* Phrased as the rule, not as a measurement: "at least 12 characters" under a filled field
            reads as a complaint about what is in it. The verdict, when there is one, names the count. */}
        <PasswordField
          id="new-user-password"
          label="Password"
          value={password}
          onChange={setPassword}
          autoComplete="new-password"
          disabled={props.busy}
          hint={`Must be at least ${MIN_PASSWORD} characters. Tell them in person — this is a handover password, and they will be asked to choose their own the first time they sign in.`}
          inputRef={passwordRef}
        />
        {problem !== "" ? (
          <p className="settings-note-error" role="alert">
            {problem}
          </p>
        ) : null}
        <div className="admin-table-actions">
          {/* Disabled only while a create is in flight, and it says what is missing on click. */}
          <button
            type="button"
            className="admin-action-btn"
            disabled={props.busy}
            onClick={() => {
              const nameValue = liveValue(nameRef, displayName).trim();
              const emailValue = liveValue(emailRef, email).trim();
              const usernameValue = liveValue(usernameRef, username).trim();
              const passwordValue = liveValue(passwordRef, password);
              const refusal =
                nameValue === ""
                  ? "Enter a name."
                  : emailValue === ""
                    ? "Enter an email."
                    : usernameValue.includes("@")
                      ? "A username cannot contain an at-sign. Leave it blank to sign in by email."
                      : chosenRole === ""
                      ? "Pick a role."
                      : passwordValue.length < MIN_PASSWORD
                        ? `That password is ${passwordValue.length} character${passwordValue.length === 1 ? "" : "s"}. Use at least ${MIN_PASSWORD}.`
                        : "";
              if (refusal !== "") {
                setProblem(refusal);
                return;
              }
              setProblem("");
              props.onCreate({
                email: emailValue,
                username: usernameValue,
                displayName: nameValue,
                role: chosenRole,
                password: passwordValue
              });
              setEmail("");
              setUsername("");
              setDisplayName("");
              setPassword("");
            }}
          >
            {props.busy ? "Creating…" : "Create account"}
          </button>
        </div>
      </div>
    </section>
  );
}

// formatStamp renders a timestamp in the viewer's locale, or returns it unchanged when it cannot be
// parsed — showing the raw value beats showing "Invalid Date", which tells the operator nothing about
// whether the problem is the row or the renderer.
function formatStamp(value: string): string {
  const when = new Date(value);
  if (Number.isNaN(when.getTime())) {
    return value;
  }
  return when.toLocaleString();
}

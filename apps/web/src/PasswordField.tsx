// PasswordField — a password input that can be shown as text.
//
// BUSINESS PURPOSE: choosing a password you cannot see is how typos become lockouts, and this
// deployment has no password-reset email to recover from one. An FSE at a bench, often in gloves and
// bad light, needs to be able to check what they typed.
//
// CRITICALITY: MEDIUM. It handles a credential but decides nothing about it; the value still goes
// wherever its owner sends it.
//
// IT DEFAULTS TO HIDDEN and reveals only while asked. The toggle is a real <button> with an
// aria-label and aria-pressed rather than a checkbox styled as an icon, so its state is announced
// rather than inferred from a glyph, and `autoComplete` is passed through by the caller because
// "new-password" and "current-password" lead a password manager to behave very differently.
//
// DEPENDENCIES: icons.tsx (Eye / EyeSlash). Used by AuthScreen.tsx and AdminUsers.tsx.
import { useId, useState } from "react";
import type React from "react";

import { Eye, EyeSlash } from "./icons";

export function PasswordField(props: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  autoComplete: "new-password" | "current-password";
  /** Rendered under the field and pointed at by aria-describedby, so it is announced. */
  hint?: string;
  disabled?: boolean;
  invalid?: boolean;
  inputRef?: React.RefObject<HTMLInputElement | null>;
  /** A visual "optional" marker. Sits OUTSIDE the label so the accessible name stays the label. */
  optional?: boolean;
}) {
  const [shown, setShown] = useState(false);
  const hintId = useId();

  return (
    <div className="settings-field">
      <div className="settings-label-row">
        <label className="settings-label" htmlFor={props.id}>
          {props.label}
        </label>
        {props.optional ? (
          <span className="auth-optional" aria-hidden="true">
            optional
          </span>
        ) : null}
      </div>
      <div className="password-field">
        <input
          id={props.id}
          ref={props.inputRef}
          type={shown ? "text" : "password"}
          className="settings-input password-field-input"
          autoComplete={props.autoComplete}
          autoCapitalize="none"
          spellCheck={false}
          value={props.value}
          disabled={props.disabled}
          aria-invalid={props.invalid}
          aria-describedby={props.hint ? hintId : undefined}
          onChange={(event) => props.onChange(event.target.value)}
        />
        {/* aria-pressed carries the state, so it is announced rather than left to the icon. The label
            names the ACTION ("Show password"), which is what a button's name should be; the pressed
            state says which way it currently is. */}
        <button
          type="button"
          className="password-field-reveal"
          aria-label={shown ? "Hide password" : "Show password"}
          aria-pressed={shown}
          aria-controls={props.id}
          title={shown ? "Hide password" : "Show password"}
          disabled={props.disabled}
          onClick={() => setShown((current) => !current)}
        >
          {shown ? <EyeSlash size={16} /> : <Eye size={16} />}
        </button>
      </div>
      {props.hint ? (
        <p className="settings-hint" id={hintId}>
          {props.hint}
        </p>
      ) : null}
    </div>
  );
}

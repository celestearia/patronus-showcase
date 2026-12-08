import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { PasswordField } from "./PasswordField";

function Harness(props: { hint?: string }) {
  return (
    <PasswordField
      id="pw"
      label="Password"
      value="CorrectHorseBatte"
      onChange={vi.fn()}
      autoComplete="new-password"
      hint={props.hint}
    />
  );
}

describe("PasswordField", () => {
  // Choosing a password you cannot see is how typos become lockouts, and this deployment has no
  // password-reset email to recover from one.
  it("hides the value by default and shows it on request", () => {
    render(<Harness />);
    const field = screen.getByLabelText("Password") as HTMLInputElement;
    expect(field.type).toBe("password");

    const toggle = screen.getByRole("button", { name: "Show password" });
    // aria-pressed carries the state, so it is announced rather than left to a glyph.
    expect(toggle).toHaveAttribute("aria-pressed", "false");

    fireEvent.click(toggle);
    expect((screen.getByLabelText("Password") as HTMLInputElement).type).toBe("text");

    // The button's NAME describes the action it will now perform, which is what a button's name is
    // for; the pressed state says which way it currently is.
    const hide = screen.getByRole("button", { name: "Hide password" });
    expect(hide).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(hide);
    expect((screen.getByLabelText("Password") as HTMLInputElement).type).toBe("password");
  });

  it("keeps the accessible name as the label, and announces the hint as a description", () => {
    render(<Harness hint="Must be at least 12 characters." />);
    const field = screen.getByLabelText("Password");
    expect(field).toHaveAccessibleName("Password");
    expect(field).toHaveAccessibleDescription("Must be at least 12 characters.");
  });

  it("marks the reveal as controlling the field it reveals", () => {
    render(<Harness />);
    expect(screen.getByRole("button", { name: "Show password" })).toHaveAttribute("aria-controls", "pw");
  });
});

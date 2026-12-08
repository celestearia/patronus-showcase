// AuthScreen — the gate, the sign-in form, and first-run setup.
//
// The most valuable test here is the LAST one: that none of App's boot fetches fire before somebody is
// signed in. That is the single reason the gate wraps App instead of living inside it, and it is the
// kind of thing that regresses silently the moment someone "simplifies" the placement.
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AuthGate } from "./AuthScreen";
import { resetAppStorage } from "./test/appStorage";

function json(body: object, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// gateway stubs fetch with a session answer, and records every URL asked for so a test can assert what
// was NOT called as well as what was.
function gateway(options: {
  session: object | "unreachable";
  login?: { status: number; body?: object };
  claim?: { status: number; body?: object };
}) {
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL) => {
      const url = String(input);
      calls.push(url);
      if (url === "/api/v1/auth/session") {
        return options.session === "unreachable"
          ? Promise.reject(new Error("network"))
          : Promise.resolve(json(options.session));
      }
      if (url === "/api/v1/auth/login") {
        const spec = options.login ?? { status: 200 };
        return Promise.resolve(json(spec.body ?? { ok: true, authenticated: true, claimed: true }, spec.status));
      }
      if (url === "/api/v1/auth/claim") {
        const spec = options.claim ?? { status: 200 };
        return Promise.resolve(json(spec.body ?? { ok: true, authenticated: true, claimed: true }, spec.status));
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    })
  );
  return calls;
}

// Sentinel child, so "the app rendered" is a single unambiguous assertion rather than a guess about
// App's own chrome.
const APP = <p>the application</p>;

describe("AuthGate", () => {
  beforeEach(() => resetAppStorage());
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    resetAppStorage();
  });

  it("renders the app for a signed-in caller", async () => {
    gateway({ session: { ok: true, authenticated: true, claimed: true, user: { id: "usr_1", email: "a@b.test", display_name: "A", role: "User" } } });
    render(<AuthGate>{APP}</AuthGate>);
    expect(await screen.findByText("the application")).toBeInTheDocument();
  });

  it("shows the sign-in form on a claimed instance with no session", async () => {
    gateway({ session: { ok: true, authenticated: false, claimed: true } });
    render(<AuthGate>{APP}</AuthGate>);
    expect(await screen.findByRole("heading", { name: "Sign in to Patronus" })).toBeInTheDocument();
    expect(screen.queryByText("the application")).not.toBeInTheDocument();
  });

  it("shows first-run setup on an unclaimed instance that can be claimed", async () => {
    gateway({ session: { ok: true, authenticated: false, claimed: false, claim_available: true } });
    render(<AuthGate>{APP}</AuthGate>);
    expect(await screen.findByRole("heading", { name: "Set up Patronus" })).toBeInTheDocument();
    expect(screen.getByLabelText("Operator passcode")).toBeInTheDocument();
  });

  // The awkward case, and the one worth getting right: unclaimed but NO passcode configured. Offering
  // the claim form would be offering a dead end, because no credential exists that would let it
  // succeed. It gets the sign-in screen plus the one instruction that actually helps.
  it("explains itself when an unclaimed instance has no passcode configured", async () => {
    gateway({ session: { ok: true, authenticated: false, claimed: false, claim_available: false } });
    render(<AuthGate>{APP}</AuthGate>);
    expect(await screen.findByRole("heading", { name: "Sign in to Patronus" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Operator passcode")).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(/PATRONUS_ADMIN_PASSCODE/);
  });

  // An unreachable gateway must NOT produce the sign-in form. Offering a password box to somebody whose
  // gateway is down invites them to conclude their password is wrong and start changing things.
  it("says the gateway is not answering rather than asking for a password", async () => {
    gateway({ session: "unreachable" });
    render(<AuthGate>{APP}</AuthGate>);
    expect(await screen.findByRole("heading", { name: "Patronus is not answering" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  it("signs in and reveals the app", async () => {
    gateway({ session: { ok: true, authenticated: false, claimed: true } });
    render(<AuthGate>{APP}</AuthGate>);
    await screen.findByRole("heading", { name: "Sign in to Patronus" });

    fireEvent.change(screen.getByLabelText("Username or email"), { target: { value: "a@b.test" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "a-long-enough-password" } });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByText("the application")).toBeInTheDocument();
  });

  // The point of the whole identifier change: a bare handle, with no at-sign, must be accepted and
  // sent. The field is type="text" rather than type="email" for exactly this reason — an email input
  // would have the browser refuse it as "not a valid email address", which is a validation message
  // about the wrong rule from the one layer that cannot be told the field takes two kinds of thing.
  it("signs in with a bare username, not just an email", async () => {
    const bodies: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/v1/auth/session") {
          return Promise.resolve(json({ ok: true, authenticated: false, claimed: true }));
        }
        if (url === "/api/v1/auth/login") {
          bodies.push(JSON.parse(String(init?.body)));
          return Promise.resolve(json({ ok: true, authenticated: true, claimed: true }));
        }
        return Promise.reject(new Error(`unexpected fetch ${url}`));
      })
    );
    render(<AuthGate>{APP}</AuthGate>);
    await screen.findByRole("heading", { name: "Sign in to Patronus" });

    const field = screen.getByLabelText("Username or email") as HTMLInputElement;
    // A browser will not block a bare username on a text input; an email input would.
    expect(field.type).toBe("text");

    fireEvent.change(field, { target: { value: "adal" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "a-long-enough-password" } });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByText("the application")).toBeInTheDocument();
    // Sent as `identifier`, not `email`: the gateway accepts either and the field name must not
    // describe only one of them.
    expect(bodies).toEqual([{ identifier: "adal", password: "a-long-enough-password" }]);
  });

  it("reports a refused sign-in without saying which half was wrong, and clears the password", async () => {
    gateway({
      session: { ok: true, authenticated: false, claimed: true },
      login: { status: 401, body: { error: { code: "invalid_credentials", message: "Invalid email or password." } } }
    });
    render(<AuthGate>{APP}</AuthGate>);
    await screen.findByRole("heading", { name: "Sign in to Patronus" });

    fireEvent.change(screen.getByLabelText("Username or email"), { target: { value: "a@b.test" } });
    const password = screen.getByLabelText("Password") as HTMLInputElement;
    fireEvent.change(password, { target: { value: "wrong-but-long-enough" } });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Those sign-in details were not accepted.");
    // The message must not distinguish an unknown email from a wrong password: the gateway returns one
    // answer for both so this screen cannot tell anyone which addresses have accounts.
    expect(alert.textContent).not.toMatch(/unknown|no such|not found|no account/i);
    // A rejected credential must not be left sitting in the field.
    expect(password.value).toBe("");
    expect(screen.queryByText("the application")).not.toBeInTheDocument();
  });

  // REGRESSION — "a 17-character password counted as under 12".
  //
  // Reported from a real browser. The cause was not a length check: a password manager writes to an
  // input's .value WITHOUT firing React's onChange, so the component's state stayed empty while the
  // field visibly held a password. The submit button was gated on that state, so it went dead, and the
  // only text near the field was a static "At least 12 characters" hint — which then read as a verdict
  // on a password that was nothing of the kind.
  //
  // Two things are pinned here: the button is never disabled for "incompleteness", and the value that
  // gets SENT is read from the field rather than from state.
  it("signs in with a password only autofill ever touched, and never disables the button for incompleteness", async () => {
    const calls: { url: string; body: unknown }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url === "/api/v1/auth/session") {
          return Promise.resolve(json({ ok: true, authenticated: false, claimed: true }));
        }
        if (url === "/api/v1/auth/login") {
          calls.push({ url, body: JSON.parse(String(init?.body)) });
          return Promise.resolve(json({ ok: true, authenticated: true, claimed: true }));
        }
        return Promise.reject(new Error(`unexpected fetch ${url}`));
      })
    );
    render(<AuthGate>{APP}</AuthGate>);
    await screen.findByRole("heading", { name: "Sign in to Patronus" });

    // An empty form must NOT present a dead button: it explains itself on click instead.
    const submit = screen.getByRole("button", { name: "Sign in" });
    expect(submit).toBeEnabled();

    // Write straight to the DOM nodes, as a password manager does — no fireEvent.change, so React
    // never learns about it.
    const identifierField = screen.getByLabelText("Username or email") as HTMLInputElement;
    const passwordField = screen.getByLabelText("Password") as HTMLInputElement;
    identifierField.value = "ada@example.test";
    passwordField.value = "CorrectHorseBatte"; // 17 characters

    fireEvent.click(submit);

    expect(await screen.findByText("the application")).toBeInTheDocument();
    expect(calls).toHaveLength(1);
    expect(calls[0].body).toEqual({ identifier: "ada@example.test", password: "CorrectHorseBatte" });
  });

  it("says what is missing instead of presenting a dead button", async () => {
    gateway({ session: { ok: true, authenticated: false, claimed: true } });
    render(<AuthGate>{APP}</AuthGate>);
    await screen.findByRole("heading", { name: "Sign in to Patronus" });

    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Enter your username or email, and your password."
    );
  });

  describe("first-run setup", () => {
    async function mountClaim(claim?: { status: number; body?: object }) {
      gateway({ session: { ok: true, authenticated: false, claimed: false, claim_available: true }, claim });
      render(<AuthGate>{APP}</AuthGate>);
      await screen.findByRole("heading", { name: "Set up Patronus" });
    }

    function fill(password: string, confirm: string) {
      fireEvent.change(screen.getByLabelText("Operator passcode"), { target: { value: "operator-pass" } });
      fireEvent.change(screen.getByLabelText("Your name"), { target: { value: "First Admin" } });
      fireEvent.change(screen.getByLabelText("Email"), { target: { value: "first@example.test" } });
      fireEvent.change(screen.getByLabelText("Password"), { target: { value: password } });
      fireEvent.change(screen.getByLabelText("Confirm password"), { target: { value: confirm } });
    }

    it("creates the administrator and reveals the app", async () => {
      await mountClaim();
      fill("a-long-enough-password", "a-long-enough-password");
      fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));
      expect(await screen.findByText("the application")).toBeInTheDocument();
    });

    // A typo guard, checked client-side on purpose: the gateway has no business knowing a field was
    // typed twice, and it cannot tell a mismatch from a wrong password anyway.
    it("refuses to submit two passwords that do not match", async () => {
      await mountClaim();
      fill("a-long-enough-password", "a-long-enough-passwore");
      // The live warning appears as they type…
      expect(await screen.findByRole("alert")).toHaveTextContent("These two passwords do not match.");
      // …and clicking through says the same thing rather than doing nothing.
      fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));
      expect(await screen.findByRole("alert")).toHaveTextContent(/do not match/);
    });

    it("sends an optional username, and refuses one containing an at-sign before asking the gateway", async () => {
      const bodies: unknown[] = [];
      let claimCalls = 0;
      vi.stubGlobal(
        "fetch",
        vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
          const url = String(input);
          if (url === "/api/v1/auth/session") {
            return Promise.resolve(
              json({ ok: true, authenticated: false, claimed: false, claim_available: true })
            );
          }
          if (url === "/api/v1/auth/claim") {
            claimCalls += 1;
            bodies.push(JSON.parse(String(init?.body)));
            return Promise.resolve(json({ ok: true, authenticated: true, claimed: true }));
          }
          return Promise.reject(new Error(`unexpected fetch ${url}`));
        })
      );
      render(<AuthGate>{APP}</AuthGate>);
      await screen.findByRole("heading", { name: "Set up Patronus" });

      // An at-sign is refused locally, so the person is told WHICH rule without a round-trip. The
      // gateway refuses the same value independently — this only saves them the trip.
      fireEvent.change(screen.getByLabelText("Operator passcode"), { target: { value: "operator-pass" } });
      fireEvent.change(screen.getByLabelText("Your name"), { target: { value: "Ada" } });
      fireEvent.change(screen.getByLabelText("Email"), { target: { value: "ada@example.test" } });
      fireEvent.change(screen.getByLabelText("Username"), { target: { value: "ada@example.test" } });
      fireEvent.change(screen.getByLabelText("Password"), { target: { value: "a-long-enough-password" } });
      fireEvent.change(screen.getByLabelText("Confirm password"), { target: { value: "a-long-enough-password" } });
      fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("cannot contain an at-sign");
      expect(claimCalls).toBe(0);

      // A plain handle goes through, and travels as `username`.
      fireEvent.change(screen.getByLabelText("Username"), { target: { value: "adal" } });
      fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));
      expect(await screen.findByText("the application")).toBeInTheDocument();
      expect(bodies).toEqual([
        {
          passcode: "operator-pass",
          email: "ada@example.test",
          username: "adal",
          display_name: "Ada",
          password: "a-long-enough-password"
        }
      ]);
    });

    // REGRESSION — the same autofill path on the setup form, which is where it was reported.
    it("accepts a 17-character password only autofill ever touched", async () => {
      const bodies: unknown[] = [];
      vi.stubGlobal(
        "fetch",
        vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
          const url = String(input);
          if (url === "/api/v1/auth/session") {
            return Promise.resolve(
              json({ ok: true, authenticated: false, claimed: false, claim_available: true })
            );
          }
          if (url === "/api/v1/auth/claim") {
            bodies.push(JSON.parse(String(init?.body)));
            return Promise.resolve(json({ ok: true, authenticated: true, claimed: true }));
          }
          return Promise.reject(new Error(`unexpected fetch ${url}`));
        })
      );
      render(<AuthGate>{APP}</AuthGate>);
      await screen.findByRole("heading", { name: "Set up Patronus" });

      expect(screen.getByRole("button", { name: "Create administrator" })).toBeEnabled();

      const PW = "CorrectHorseBatte"; // 17 characters
      for (const [label, value] of [
        ["Operator passcode", "operator-pass"],
        ["Your name", "Ada Lovelace"],
        ["Email", "ada@example.test"],
        ["Password", PW],
        ["Confirm password", PW]
      ] as const) {
        (screen.getByLabelText(label) as HTMLInputElement).value = value;
      }
      fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));

      expect(await screen.findByText("the application")).toBeInTheDocument();
      expect(bodies).toEqual([
        {
          passcode: "operator-pass",
          email: "ada@example.test",
          username: "",
          display_name: "Ada Lovelace",
          password: PW
        }
      ]);
    });

    // And when a password really IS short, the message states the count it measured — which is what
    // makes it impossible to confuse with a complaint about a long one.
    it("names the number of characters it measured when a password is genuinely short", async () => {
      await mountClaim();
      fill("ninechars", "ninechars");
      fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("That password is 9 characters. Use at least 12.");
    });

    // Four refusals in one test, so each iteration must leave nothing behind.
    //
    // IT USES cleanup(), NOT `document.body.innerHTML = ""`. Wiping the body leaves React holding a
    // root over detached nodes: the component is never unmounted, its effects never tear down, and the
    // next iteration's queries can match a stale tree. That is a cross-test leak waiting for an
    // unlucky ordering, which is exactly what --sequence.shuffle exists to surface, and it is not
    // worth leaving in place to find out.
    it("reports each refusal with the one instruction that fixes it", async () => {
      for (const [code, expected] of [
        ["invalid_passcode", /PATRONUS_ADMIN_PASSCODE on the gateway host/],
        ["claim_disabled", /Set PATRONUS_ADMIN_PASSCODE and restart/],
        ["already_claimed", /already has an administrator/],
        ["weak_password", /at least 12 characters/]
      ] as const) {
        await mountClaim({ status: 400, body: { error: { code, message: "no" } } });
        fill("a-long-enough-password", "a-long-enough-password");
        fireEvent.click(screen.getByRole("button", { name: "Create administrator" }));
        expect(await screen.findByRole("alert")).toHaveTextContent(expected);
        cleanup();
        vi.unstubAllGlobals();
      }
    });
  });

  // A handover password — one an administrator typed — signs in and then goes no further. The GATEWAY
  // refuses every other route with a 403, so this screen is not a courtesy: there is nothing behind it
  // that would work.
  describe("a password somebody else chose", () => {
    function gatewayFor(options: { changeRequired: boolean; change?: { status: number; body?: object } }) {
      const calls: { url: string; body: unknown }[] = [];
      vi.stubGlobal(
        "fetch",
        vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
          const url = String(input);
          if (url === "/api/v1/auth/session") {
            return Promise.resolve(json({ ok: true, authenticated: false, claimed: true }));
          }
          if (url === "/api/v1/auth/login") {
            return Promise.resolve(
              json({
                ok: true,
                authenticated: true,
                claimed: true,
                password_change_required: options.changeRequired
              })
            );
          }
          if (url === "/api/v1/auth/password") {
            calls.push({ url, body: JSON.parse(String(init?.body)) });
            const spec = options.change ?? { status: 200 };
            return Promise.resolve(json(spec.body ?? { ok: true }, spec.status));
          }
          if (url === "/api/v1/auth/logout") {
            return Promise.resolve(json({ ok: true }));
          }
          return Promise.reject(new Error(`unexpected fetch ${url}`));
        })
      );
      return calls;
    }

    async function signIn() {
      render(<AuthGate>{APP}</AuthGate>);
      await screen.findByRole("heading", { name: "Sign in to Patronus" });
      fireEvent.change(screen.getByLabelText("Username or email"), { target: { value: "handover@example.test" } });
      fireEvent.change(screen.getByLabelText("Password"), { target: { value: "the-admin-typed-this" } });
      fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    }

    it("lands on the change screen instead of the app", async () => {
      gatewayFor({ changeRequired: true });
      await signIn();
      expect(await screen.findByRole("heading", { name: "Choose your own password" })).toBeInTheDocument();
      expect(screen.queryByText("the application")).not.toBeInTheDocument();
    });

    it("reveals the app once a password is chosen, and sends both halves", async () => {
      const calls = gatewayFor({ changeRequired: true });
      await signIn();
      await screen.findByRole("heading", { name: "Choose your own password" });

      fireEvent.change(screen.getByLabelText("Password you signed in with"), {
        target: { value: "the-admin-typed-this" }
      });
      fireEvent.change(screen.getByLabelText("New password"), { target: { value: "a-password-i-chose" } });
      fireEvent.change(screen.getByLabelText("Confirm new password"), { target: { value: "a-password-i-chose" } });
      fireEvent.click(screen.getByRole("button", { name: "Set my password" }));

      expect(await screen.findByText("the application")).toBeInTheDocument();
      // The current password travels too: the session alone would let whoever borrowed a signed-in
      // browser lock the owner out of their own account.
      expect(calls).toEqual([
        {
          url: "/api/v1/auth/password",
          body: { current_password: "the-admin-typed-this", new_password: "a-password-i-chose" }
        }
      ]);
    });

    // Retyping the handover password is the most likely way somebody tries to escape the screen, and
    // it is refused BEFORE a request — the gateway refuses it too, so this only saves the trip.
    it("refuses the password they were given as the new one", async () => {
      const calls = gatewayFor({ changeRequired: true });
      await signIn();
      await screen.findByRole("heading", { name: "Choose your own password" });

      for (const [label, value] of [
        ["Password you signed in with", "the-admin-typed-this"],
        ["New password", "the-admin-typed-this"],
        ["Confirm new password", "the-admin-typed-this"]
      ] as const) {
        fireEvent.change(screen.getByLabelText(label), { target: { value } });
      }
      fireEvent.click(screen.getByRole("button", { name: "Set my password" }));

      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Choose a password different from the one you were given."
      );
      expect(calls).toHaveLength(0);
      expect(screen.queryByText("the application")).not.toBeInTheDocument();
    });

    it("offers signing out as the only other way off the screen", async () => {
      gatewayFor({ changeRequired: true });
      await signIn();
      await screen.findByRole("heading", { name: "Choose your own password" });
      // There is no "later" or "skip": the gateway refuses the app regardless, so a dismissal would
      // open a door into a wall.
      expect(screen.queryByRole("button", { name: /later|skip|not now/i })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Sign out instead" })).toBeInTheDocument();
    });

    it("goes straight into the app when the password is the person's own", async () => {
      gatewayFor({ changeRequired: false });
      await signIn();
      expect(await screen.findByText("the application")).toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "Choose your own password" })).not.toBeInTheDocument();
    });

    // And every password field on the screen can be read back, which is the point of having one.
    it("lets each new password be shown as text", async () => {
      gatewayFor({ changeRequired: true });
      await signIn();
      await screen.findByRole("heading", { name: "Choose your own password" });
      expect(screen.getAllByRole("button", { name: "Show password" })).toHaveLength(3);
    });
  });

  // THE LANDMINE THE GATE'S PLACEMENT EXISTS TO AVOID.
  //
  // App has five mount effects that fire before its single return, and one of them POSTs
  // /api/chat/sessions, which CREATES A ROW. If the gate were an early return inside App rather than a
  // wrapper around it, every one of those would run for somebody who has not signed in — a visitor
  // would create chat sessions by loading the page.
  //
  // The sentinel child here is a real stand-in: anything App would have fetched, it cannot, because it
  // was never rendered. The assertion is on the ABSENCE of those calls, which is why the stub records
  // every URL it is asked for.
  it("fires none of the app's boot requests before anyone is signed in", async () => {
    const calls = gateway({ session: { ok: true, authenticated: false, claimed: true } });
    render(
      <AuthGate>
        <BootProbe />
      </AuthGate>
    );
    await screen.findByRole("heading", { name: "Sign in to Patronus" });

    // Give any stray effect a turn of the event loop to misbehave in.
    await waitFor(() => expect(calls).toContain("/api/v1/auth/session"));

    for (const forbidden of [
      "/healthz",
      "/api/chat/sessions",
      "/api/v1/user/settings",
      "/api/v1/admin/nav/launcher"
    ]) {
      expect(calls).not.toContain(forbidden);
    }
    expect(screen.queryByText("the application")).not.toBeInTheDocument();
  });
});

// BootProbe stands in for App: it fetches on mount exactly as App does, so if the gate ever renders its
// children before authenticating, the call shows up in the recorded list.
function BootProbe() {
  void fetch("/healthz");
  void fetch("/api/chat/sessions", { method: "POST" });
  return <p>the application</p>;
}

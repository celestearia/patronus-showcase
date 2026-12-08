import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { UserSettingsSheet } from "./UserSettingsSheet";

// THE REPORTED GAP: there was no way to sign out. POST /api/v1/auth/logout existed, api.logout()
// existed, and the only caller was the forced-password screen's "Sign out instead" — so an ordinary
// signed-in engineer had no exit. On a shared bench machine that defeats having accounts at all.
// Flat, because UserSettingsResponse extends UserSettings — there is no `settings` wrapper. Getting
// that wrong made ProfileTab throw, which is how this fixture earned its comment.
const settingsPayload = {
  ok: true,
  profile: { display_name: "Aria", email: "aria@example.test", role: "FSE", territory: "EMEA", service_pod_id: "POD-1", configured: true },
  cache: { max_cache_mb: 256, retention: "7d", last_purged_at: "" },
  memory: { semantic_memory_enabled: true, entity_disclosure_level: "full", context_window_tokens: 8192 },
  threads: []
};

function stub(logoutImpl: (init?: RequestInit) => Promise<unknown>) {
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push(url);
      if (url.startsWith("/api/v1/auth/logout")) {
        return logoutImpl(init);
      }
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(settingsPayload) });
    })
  );
  return calls;
}

describe("sign out", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("is reachable from the user settings sheet and POSTs to the logout route", async () => {
    const calls = stub(() => Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true }) }));
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, reload });

    render(<UserSettingsSheet open onClose={() => {}} />);
    fireEvent.click(await screen.findByRole("button", { name: /sign out/i }));

    await waitFor(() => expect(calls.some((u) => u.startsWith("/api/v1/auth/logout"))).toBe(true));
    // The shell must not stay up holding the previous person's threads.
    await waitFor(() => expect(reload).toHaveBeenCalled());
  });

  // The cookie is HttpOnly, so a sign-out the gateway never received leaves the session LIVE. Showing
  // the sign-in screen anyway would tell the operator they had left when they had not.
  it("says the session is still open when the gateway does not answer, and does NOT reload", async () => {
    stub(() => Promise.reject(new TypeError("Failed to fetch")));
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, reload });

    render(<UserSettingsSheet open onClose={() => {}} />);
    fireEvent.click(await screen.findByRole("button", { name: /sign out/i }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/still open/i);
    expect(reload).not.toHaveBeenCalled();
  });

  // A non-200 is the same situation: the session may still exist server-side.
  it("treats a refused sign-out as a failure rather than success", async () => {
    stub(() => Promise.resolve({ ok: false, status: 503, json: () => Promise.resolve({}) }));
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, reload });

    render(<UserSettingsSheet open onClose={() => {}} />);
    fireEvent.click(await screen.findByRole("button", { name: /sign out/i }));

    expect((await screen.findByRole("alert")).textContent).toMatch(/still open/i);
    expect(reload).not.toHaveBeenCalled();
  });

  // The control must survive the gateway being too unwell to serve settings — that is precisely when
  // somebody wants out, and burying it inside a loaded tab panel would hide it exactly then.
  it("is still offered when the settings themselves fail to load", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) =>
        String(input).startsWith("/api/v1/auth/logout")
          ? Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true }) })
          : Promise.reject(new Error("gateway down"))
      )
    );
    render(<UserSettingsSheet open onClose={() => {}} />);
    expect(await screen.findByRole("button", { name: /sign out/i })).toBeEnabled();
  });
});

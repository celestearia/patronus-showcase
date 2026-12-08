// App-level integration for the Chat -> Admin surface switch.
//
// WHAT CHANGED WITH ADR-0017: this test used to click the Admin badge, expect a passcode modal, type
// the passcode and watch the surface appear. There is no passcode modal — admin access is a property of
// the signed-in account — so the two halves of the old assertion are now two separate facts worth
// pinning: a role that carries admin.access gets the badge AND the surface, and a role that does not
// never sees the badge at all.
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { App } from "./App";
import { resetAppStorage } from "./test/appStorage";

function json(body: object, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// mountApp stubs the gateway with a launcher that answers isAdmin for the role under test.
//
// Note App is rendered DIRECTLY here, not through AuthGate: this test is about the surface switch, and
// the gate has its own suite. The launcher is what App reads to decide about the badge, so stubbing it
// is the same thing the gate's session would eventually produce.
function mountApp(isAdmin: boolean) {
  vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
    const url = String(input);
    if (url === "/healthz") {
      return Promise.resolve(json({ request_id: "r", service: "gw", status: "ok", model: { status: "available", chat_model: "ornith:latest" } }));
    }
    if (url === "/api/chat/sessions") {
      return Promise.resolve(json({ request_id: "r", session: { id: "s1", title: "New", snippet: "", created_at: "2026-08-14T00:00:00Z", updated_at: "2026-08-14T00:00:00Z", message_count: 0 } }, 201));
    }
    if (url === "/api/v1/admin/nav/launcher") {
      return Promise.resolve(json({
        ok: true,
        is_admin: isAdmin,
        route: "/admin",
        shortcut_key: "Cmd+Shift+A",
        cleaner_status: isAdmin ? "READY" : "",
        message: isAdmin ? "Admin Workspace Navigation Active" : "Your role does not include admin access"
      }));
    }
    return Promise.reject(new Error(`unexpected fetch ${url}`));
  }));
  return render(<App />);
}

describe("App admin surface switch", () => {
  beforeEach(() => {
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    resetAppStorage();
  });

  it("lets a user whose role carries admin access into the operator surface and back", async () => {
    mountApp(true);
    await screen.findByLabelText("How to use Patronus"); // chat mounted

    const badge = await screen.findByRole("button", { name: /Admin/ });
    fireEvent.click(badge);

    // No credential prompt stands between the badge and the surface any more.
    await waitFor(() => expect(screen.getByText("Operator admin & corpus control")).toBeInTheDocument());
    expect(screen.queryByRole("dialog", { name: /passcode/i })).not.toBeInTheDocument();
    expect(screen.getByText("Operator")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Return to chat/ }));
    await waitFor(() => expect(screen.queryByText("Operator admin & corpus control")).not.toBeInTheDocument());
  });

  // The other half, and the one that would be easy to get wrong: a role without admin.access must not
  // be offered a door. Showing the badge and letting the gateway 403 would be a worse surface than
  // hiding it -- the person would be told no by a wall of failed cards with nothing to do about it.
  it("never offers the admin badge to a role that lacks admin access", async () => {
    mountApp(false);
    await screen.findByLabelText("How to use Patronus");

    // Give the launcher a chance to answer before concluding the badge is absent, or this passes
    // vacuously on a slow render.
    await waitFor(() => expect(fetch).toHaveBeenCalledWith(
      "/api/v1/admin/nav/launcher",
      expect.objectContaining({ credentials: "same-origin" })
    ));
    expect(screen.queryByRole("button", { name: /Admin/ })).not.toBeInTheDocument();
    expect(screen.queryByText("Operator admin & corpus control")).not.toBeInTheDocument();
  });
});

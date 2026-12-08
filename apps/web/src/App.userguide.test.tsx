// The two ways into the guide, exercised through the real app shell. The dialog's own behaviour is covered
// in UserGuide.test.tsx; these are about the entry points, which is where a wiring mistake would hide.
import { describe, it, expect, vi, beforeAll, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { App } from "./App";
import { resetAppStorage } from "./test/appStorage";

/** The brand lockup, matched exactly: a loose /patronus/i also catches the profile onboarding banner,
 *  which appears asynchronously once the profile fetch resolves. */
function brandButton() {
  return screen.getByRole("button", { name: /^patronus\.?$/i });
}

function jsonResponse(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });
}

beforeAll(() => {
  // jsdom implements no layout, so neither of these exists; the app's thread autoscroll and the guide's
  // jump-to-section both call them. Same class of gap as the Range patch in test/setup.ts.
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = vi.fn();
  }
  Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });
});

beforeEach(() => {
  resetAppStorage();
  vi.restoreAllMocks();
  vi.spyOn(globalThis, "fetch").mockImplementation((input: RequestInfo | URL) => {
    const url = String(input);
    if (url === "/healthz") {
      return Promise.resolve(
        jsonResponse({
          request_id: "r1",
          service: "patronus-go-gateway",
          status: "ok",
          local_user_session_id: "lus_test_user",
          model: { status: "available", chat_model: "ornith:latest" }
        })
      );
    }
    return Promise.resolve(jsonResponse({}));
  });
});

describe("opening the user guide", () => {
  it("opens from the Patronus mark in the header", async () => {
    render(<App />);
    expect(screen.queryByRole("dialog", { name: "User guide" })).toBeNull();

    const brand = brandButton();
    expect(brand, "the mark must advertise that it opens a dialog").toHaveAttribute("aria-haspopup", "dialog");
    expect(brand).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(brand);
    await waitFor(() => expect(screen.getByRole("dialog", { name: "User guide" })).toBeInTheDocument());
    expect(brandButton()).toHaveAttribute("aria-expanded", "true");
  });

  it("keeps the mark a heading, so the page still has one", () => {
    render(<App />);
    // The button lives INSIDE the h1 rather than replacing it — making the lockup activatable must not
    // cost the document its top-level heading.
    const heading = screen.getByRole("heading", { level: 1 });
    expect(within(heading).getByRole("button", { name: /^patronus\.?$/i })).toBeInTheDocument();
  });

  it("closes again and gives focus back to the mark", async () => {
    render(<App />);
    const brand = brandButton();
    fireEvent.click(brand);
    await waitFor(() => expect(screen.getByRole("dialog", { name: "User guide" })).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: /close the user guide/i }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "User guide" })).toBeNull());
    expect(document.activeElement).toBe(brandButton());
  });

  it("opens from the command palette, and the palette gets out of the way", async () => {
    render(<App />);
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const search = await screen.findByRole("combobox", { name: /search or run a command/i });
    fireEvent.change(search, { target: { value: "user guide" } });

    const command = await screen.findByText("User guide");
    fireEvent.click(command);

    await waitFor(() => expect(screen.getByRole("dialog", { name: "User guide" })).toBeInTheDocument());
    // The palette closed: its input is gone, so Tab inside the guide cannot reach it.
    expect(screen.queryByRole("combobox", { name: /search or run a command/i })).toBeNull();
  });

  it("is reachable by the keyboard alone from the header", async () => {
    render(<App />);
    const brand = brandButton();
    brand.focus();
    expect(document.activeElement).toBe(brand);
    fireEvent.keyDown(brand, { key: "Enter" });
    fireEvent.click(brand); // Enter on a <button> fires click in a browser; jsdom needs it spelled out
    await waitFor(() => expect(screen.getByRole("dialog", { name: "User guide" })).toBeInTheDocument());
  });
});

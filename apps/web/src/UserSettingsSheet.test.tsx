import { createRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import { UserSettingsSheet } from "./UserSettingsSheet";

const SETTINGS = {
  ok: true,
  // The post-v12 shape: identity comes from the ACCOUNT (read-only here), and only the last two are
  // the engineer's to write.
  profile: {
    display_name: "Aria FSE",
    username: "aceleste",
    email: "aria@example.com",
    job_title: "Field Service Engineer",
    location: "North America East / POD-MAX-889",
    configured: true
  },
  cache: { max_cache_mb: 500, retention: "7d", last_purged_at: "2026-08-01T00:00:00Z" },
  memory: { semantic_memory_enabled: true, entity_disclosure_level: "full", context_window_tokens: 16384 },
  threads: [
    { id: "t1", title: "Thread One", created_at: "2026-08-01T00:00:00Z", updated_at: "2026-08-02T00:00:00Z", message_count: 3, is_archived: false },
    { id: "t2", title: "Thread Two", created_at: "2026-08-01T00:00:00Z", updated_at: "2026-08-02T00:00:00Z", message_count: 8, is_archived: false }
  ]
};

// Route fetch calls; capture POSTs for assertions.
function stubFetch() {
  const calls: { url: string; init?: RequestInit }[] = [];
  vi.stubGlobal("fetch", vi.fn((url: string, init?: RequestInit) => {
    calls.push({ url, init });
    if (url === "/api/v1/user/settings" && (!init || init.method !== "POST")) {
      return Promise.resolve(new Response(JSON.stringify(SETTINGS), { status: 200, headers: { "Content-Type": "application/json" } }));
    }
    if (url === "/api/v1/user/settings") {
      return Promise.resolve(new Response(JSON.stringify(SETTINGS), { status: 200, headers: { "Content-Type": "application/json" } }));
    }
    if (url === "/api/v1/user/threads/bulk") {
      return Promise.resolve(new Response(JSON.stringify({ ok: true, action: "delete", affected_count: 1 }), { status: 200, headers: { "Content-Type": "application/json" } }));
    }
    return Promise.resolve(new Response("{}", { status: 200 }));
  }));
  return calls;
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("UserSettingsSheet", () => {
  it("renders nothing when closed", () => {
    const { container } = render(<UserSettingsSheet open={false} onClose={() => {}} />);
    expect(container.firstChild).toBeNull();
  });

  it("loads and shows profile values on open", async () => {
    stubFetch();
    render(<UserSettingsSheet open onClose={() => {}} />);
    // Identity is SHOWN, not asked for: the gateway already knows it, and these boxes used to sit
    // empty asking the engineer to retype what the operator directory held under a different value.
    expect(await screen.findByText("Aria FSE")).toBeInTheDocument();
    expect(screen.getByText("aceleste")).toBeInTheDocument();
    expect(screen.getByText("aria@example.com")).toBeInTheDocument();
    // ...and is not editable here, with the destination named rather than left a dead end.
    expect(screen.queryByDisplayValue("Aria FSE")).toBeNull();
    expect(screen.getByText(/Operator . Access . People/)).toBeInTheDocument();
    // The two fields that ARE the engineer's.
    expect(screen.getByDisplayValue("Field Service Engineer")).toBeInTheDocument();
    expect(screen.getByDisplayValue("North America East / POD-MAX-889")).toBeInTheDocument();
  });

  it("switches to the Threads tab and lists threads", async () => {
    stubFetch();
    render(<UserSettingsSheet open onClose={() => {}} />);
    await screen.findByText("Aria FSE");

    fireEvent.click(screen.getByRole("tab", { name: "Threads" }));
    expect(screen.getByText("Thread One")).toBeInTheDocument();
    expect(screen.getByText("Thread Two")).toBeInTheDocument();
  });

  it("requires a confirmation click before a bulk delete fires", async () => {
    const calls = stubFetch();
    render(<UserSettingsSheet open onClose={() => {}} />);
    await screen.findByText("Aria FSE");
    fireEvent.click(screen.getByRole("tab", { name: "Threads" }));

    // Select the first thread.
    const row = screen.getByText("Thread One").closest("li") as HTMLElement;
    fireEvent.click(within(row).getByRole("checkbox"));

    // First Delete click only arms the confirmation — no request yet.
    fireEvent.click(screen.getByRole("button", { name: /^Delete$/ }));
    expect(calls.some((c) => c.url === "/api/v1/user/threads/bulk")).toBe(false);

    // Confirm actually calls the bulk endpoint with the selected id + delete action.
    fireEvent.click(screen.getByRole("button", { name: /Confirm delete/ }));
    await waitFor(() => {
      const bulk = calls.find((c) => c.url === "/api/v1/user/threads/bulk");
      expect(bulk).toBeTruthy();
      expect(JSON.parse(String(bulk!.init!.body))).toEqual({ thread_ids: ["t1"], action: "delete" });
    });
  });

  it("calls onClose from the close button", async () => {
    stubFetch();
    const onClose = vi.fn();
    render(<UserSettingsSheet open onClose={onClose} />);
    await screen.findByText("Aria FSE");
    fireEvent.click(screen.getByRole("button", { name: "Close settings" }));
    expect(onClose).toHaveBeenCalled();
  });

  it("closes on an outside pointer-down (no scrim — it is a dropdown)", async () => {
    stubFetch();
    const onClose = vi.fn();
    render(<UserSettingsSheet open onClose={onClose} />);
    await screen.findByText("Aria FSE");
    fireEvent.mouseDown(document.body);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("ignores a pointer-down on the invoking avatar (so opening does not self-close)", async () => {
    stubFetch();
    const onClose = vi.fn();
    const invokerRef = createRef<HTMLButtonElement>();
    render(
      <>
        <button type="button" ref={invokerRef}>Avatar</button>
        <UserSettingsSheet open onClose={onClose} invokerRef={invokerRef} />
      </>
    );
    await screen.findByText("Aria FSE");
    fireEvent.mouseDown(screen.getByRole("button", { name: "Avatar" }));
    expect(onClose).not.toHaveBeenCalled();
  });

  it("renders inside the shared .header-reveal dropdown card", async () => {
    stubFetch();
    const { container } = render(<UserSettingsSheet open onClose={() => {}} />);
    await screen.findByText("Aria FSE");
    const card = container.querySelector(".header-reveal");
    expect(card).not.toBeNull();
    // Same shared card as the command search, with the settings-specific sizing modifier + dialog role.
    expect(card).toHaveClass("header-reveal-settings");
    expect(card).toHaveAttribute("role", "dialog");
  });
});

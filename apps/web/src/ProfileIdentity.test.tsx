import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { UserSettingsSheet } from "./UserSettingsSheet";

// THE REPORTED GAP: User settings and the operator directory held two separate identities per person.
// The sheet asked for a Name, Email and Role the gateway already knew, saved them into a second record,
// and customer email drafts were signed from whichever copy had been filled in. Identity now comes from
// the ACCOUNT and the sheet writes only what nobody else can supply.
const payload = {
  ok: true,
  profile: {
    display_name: "Aria Celeste",
    username: "aceleste",
    email: "aria@example.test",
    job_title: "",
    location: "",
    configured: false
  },
  cache: { max_cache_mb: 500, retention: "7d", last_purged_at: "" },
  memory: { semantic_memory_enabled: true, entity_disclosure_level: "full", context_window_tokens: 8192 },
  threads: []
};

function stub() {
  const posts: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string, init?: RequestInit) => {
      if (init?.method === "POST" && url === "/api/v1/user/settings") {
        posts.push(JSON.parse(String(init.body)));
        return Promise.resolve(new Response(JSON.stringify(payload), { status: 200 }));
      }
      return Promise.resolve(new Response(JSON.stringify(payload), { status: 200 }));
    })
  );
  return posts;
}

describe("profile identity", () => {
  afterEach(() => vi.unstubAllGlobals());

  // The decisive assertion: the body carries ONLY the engineer's own fields. The gateway decodes
  // strictly, so a stray display_name would be a 400 — and before this change it was sent every time.
  it("saves only the job title and location, never the account identity", async () => {
    const posts = stub();
    render(<UserSettingsSheet open onClose={() => {}} />);
    fireEvent.change(await screen.findByLabelText("Job title"), { target: { value: "Field Service Engineer" } });
    fireEvent.change(screen.getByLabelText("Location"), { target: { value: "EMEA / POD-1" } });
    fireEvent.click(screen.getByRole("button", { name: /save/i }));

    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0]).toEqual({ profile: { job_title: "Field Service Engineer", location: "EMEA / POD-1" } });
    const sent = JSON.stringify(posts[0]);
    for (const forbidden of ["display_name", "username", "email", "territory", "service_pod_id", "role"]) {
      expect(sent).not.toContain(forbidden);
    }
  });

  // An unconfigured profile still shows the identity — the half that used to come back blank.
  it("shows the account identity even when the profile was never saved", async () => {
    stub();
    render(<UserSettingsSheet open onClose={() => {}} />);
    expect(await screen.findByText("Aria Celeste")).toBeInTheDocument();
    expect(screen.getByText("aceleste")).toBeInTheDocument();
    expect(screen.getByText("aria@example.test")).toBeInTheDocument();
    // And the two fields it legitimately does not know are empty and waiting.
    expect((screen.getByLabelText("Job title") as HTMLInputElement).value).toBe("");
    expect((screen.getByLabelText("Location") as HTMLInputElement).value).toBe("");
  });

  // "Role" was the same word as the directory's authz Role, which made a free-text job title look like
  // a permission. It must not come back under that label.
  it("does not label the job title 'Role'", async () => {
    stub();
    render(<UserSettingsSheet open onClose={() => {}} />);
    await screen.findByLabelText("Job title");
    expect(screen.queryByLabelText("Role")).toBeNull();
  });
});

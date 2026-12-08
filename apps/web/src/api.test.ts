import { afterEach, describe, expect, it, vi } from "vitest";
import {
  claimInstance,
  bulkThreadAction,
  createGatewayChatSession,
  fetchAdminLauncher,
  fetchUserSettings,
  parseSSEEvents,
  updateUserSettings
} from "./api";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("parseSSEEvents", () => {
  it("parses named JSON SSE events", () => {
    const events = parseSSEEvents('event: error\ndata: {"code":"runtime_unavailable"}\n\n');
    expect(events).toEqual([{ event: "error", data: { code: "runtime_unavailable" } }]);
  });

  it("keeps non-json payloads readable", () => {
    const events = parseSSEEvents("event: token\ndata: hello\n\n");
    expect(events).toEqual([{ event: "token", data: "hello" }]);
  });
});

describe("createGatewayChatSession", () => {
  it("posts through the gateway with same-origin credentials", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(JSON.stringify({
      request_id: "req_session",
      local_user_session_id: "lus_test_user",
      session: {
        id: "session_clean",
        title: "New support thread",
        snippet: "No prompt sent yet",
        created_at: "2026-07-27T12:00:00Z",
        updated_at: "2026-07-27T12:00:00Z",
        message_count: 0
      }
    }), { status: 201, headers: { "Content-Type": "application/json" } }))));

    const response = await createGatewayChatSession();

    expect(fetch).toHaveBeenCalledWith("/api/chat/sessions", { method: "POST", credentials: "same-origin" });
    expect(response.session.id).toBe("session_clean");
  });
});

describe("user settings api", () => {
  it("fetches settings with same-origin credentials", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(JSON.stringify({ ok: true }),
      { status: 200, headers: { "Content-Type": "application/json" } }))));

    await fetchUserSettings();
    expect(fetch).toHaveBeenCalledWith("/api/v1/user/settings", { credentials: "same-origin" });
  });

  it("posts a partial update as JSON with same-origin credentials", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(JSON.stringify({ ok: true }),
      { status: 200, headers: { "Content-Type": "application/json" } }))));

    await updateUserSettings({ cache: { max_cache_mb: 250, retention: "24h", last_purged_at: "" } });
    const [url, init] = (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls[0];
    expect(url).toBe("/api/v1/user/settings");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("same-origin");
    expect(JSON.parse(init.body).cache.max_cache_mb).toBe(250);
  });

  it("throws a tagged error when the gateway rejects invalid input (400)", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(JSON.stringify({ ok: false }),
      { status: 400 }))));

    await expect(
      updateUserSettings({ cache: { max_cache_mb: -1, retention: "24h", last_purged_at: "" } })
    ).rejects.toThrow("user_settings_update_failed:400");
  });

  it("sends thread ids + action for a bulk operation", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(
      JSON.stringify({ ok: true, action: "delete", affected_count: 2 }),
      { status: 200, headers: { "Content-Type": "application/json" } }))));

    const res = await bulkThreadAction(["t1", "t2"], "delete");
    const [url, init] = (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls[0];
    expect(url).toBe("/api/v1/user/threads/bulk");
    expect(JSON.parse(init.body)).toEqual({ thread_ids: ["t1", "t2"], action: "delete" });
    expect(res.affected_count).toBe(2);
  });
});

describe("admin nav api", () => {
  it("reads the launcher with same-origin credentials", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(
      JSON.stringify({ ok: true, is_admin: false, route: "/admin", shortcut_key: "Cmd+Shift+A", cleaner_status: "", message: "" }),
      { status: 200, headers: { "Content-Type": "application/json" } }))));

    const res = await fetchAdminLauncher();
    const [launcherUrl] = (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls[0];
    expect(launcherUrl).toBe("/api/v1/admin/nav/launcher");
    expect(res.is_admin).toBe(false);
  });

  // The escalation tests that used to sit here are gone with the route: ADR-0017 deleted
  // /api/v1/admin/nav/escalate. Claiming is what still takes the operator passcode, and it is the only
  // route that does, so it inherits the coverage.
  it("posts the operator passcode and the new admin's details when claiming", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(
      JSON.stringify({ ok: true, authenticated: true, claimed: true }),
      { status: 200, headers: { "Content-Type": "application/json" } }))));

    await claimInstance({
      passcode: "operator-pass",
      email: "first@example.test",
      username: "first",
      displayName: "First Admin",
      password: "a-sufficiently-long-password"
    });
    const [url, init] = (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls[0];
    expect(url).toBe("/api/v1/auth/claim");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("same-origin");
    // The wire shape is snake_case, matching the Go struct. A camelCase display_name would be rejected
    // by DisallowUnknownFields with a 400 the UI could only report as "the request could not be read".
    expect(JSON.parse(init.body)).toEqual({
      passcode: "operator-pass",
      email: "first@example.test",
      username: "first",
      display_name: "First Admin",
      password: "a-sufficiently-long-password"
    });
  });

  // The thrown error carries the gateway's CODE, not just the status: four refusals share two statuses
  // and each needs a different sentence on screen.
  it("tags a failed claim with the gateway's own refusal code", async () => {
    for (const [status, code] of [
      [401, "invalid_passcode"],
      [403, "claim_disabled"],
      [409, "already_claimed"],
      [400, "weak_password"]
    ] as const) {
      vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(
        JSON.stringify({ error: { code, message: "no" } }), { status }))));
      await expect(claimInstance({
        passcode: "x", email: "a@b.test", username: "", displayName: "A", password: "a-long-password"
      })).rejects.toThrow(`claim_failed:${status}:${code}`);
    }
  });
});

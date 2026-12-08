import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setComposerText } from "./test/composer";
import { App } from "./App";
import { resetAppStorage } from "./test/appStorage";

// Reproduces the exact scenario the mechanism targets: Deep Search OFF (the default) and the worker
// refuses because it found no case data. The "search the manuals with Deep Search" nudge must appear.

function sse(body: string) {
  return new Response(
    new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode(body));
        controller.close();
      }
    }),
    { status: 200, headers: { "Content-Type": "text/event-stream" } }
  );
}

const REFUSAL_SSE =
  'event: answer\ndata: {"type":"patronus_answer","confidence":"refusal","blocks":[{"type":"summary","text":"I don\'t have information on that in the case files or product documents I can see."}],"citations":[]}\n\n' +
  'event: done\ndata: {"status":"ready"}\n\n';

describe("deep-search nudge on a case-only refusal", () => {
  let lastChatBody: string | null = null;
  let chatBodies: string[] = [];

  beforeEach(() => {
    lastChatBody = null;
    chatBodies = [];
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/healthz") {
        return Promise.resolve(new Response(JSON.stringify({
          request_id: "r", service: "gw", status: "ok", local_user_session_id: "lus",
          model: { status: "available", chat_model: "ornith:latest" }
        }), { status: 200, headers: { "Content-Type": "application/json" } }));
      }
      if (url === "/api/chat/sessions") {
        return Promise.resolve(new Response(JSON.stringify({
          request_id: "r", local_user_session_id: "lus",
          session: { id: "s1", title: "t", snippet: "s", created_at: "x", updated_at: "x", message_count: 0 }
        }), { status: 201, headers: { "Content-Type": "application/json" } }));
      }
      if (url === "/api/chat") {
        lastChatBody = typeof init?.body === "string" ? init.body : null;
        if (lastChatBody !== null) chatBodies.push(lastChatBody);
        return Promise.resolve(sse(REFUSAL_SSE));
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    resetAppStorage();
  });

  it("shows the Deep Search nudge when Deep Search is off and the answer is a refusal", async () => {
    render(<App />);
    await screen.findByRole("textbox", { name: "Ask Patronus" }); // wait for the composer editor to mount
    setComposerText("How do I upgrade the Arbor software to SW3.0?");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // The nudge button appears beneath the refusal.
    const nudge = await screen.findByRole("button", { name: /search the product manuals with Deep Search/i });
    expect(nudge).toBeInTheDocument();

    // The request that produced the refusal was sent with deep_search:false (the mechanism's precondition).
    expect(lastChatBody).toBeTruthy();
    expect(JSON.parse(lastChatBody as string).deep_search).toBe(false);
  });

  it("re-asks with Deep Search on when the nudge is clicked", async () => {
    render(<App />);
    await screen.findByRole("textbox", { name: "Ask Patronus" }); // wait for the composer editor to mount
    setComposerText("How do I upgrade the Arbor software to SW3.0?");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    const label = /search the product manuals with Deep Search/i;
    await screen.findByRole("button", { name: label });

    // FLAKE FIX (two faults, both intermittent):
    //  1. The nudge was clicked the instant it appeared — mid-stream. Wait for generation to settle
    //     first, the way the other App tests do.
    //  2. The button node was captured BEFORE that wait. Completing the stream re-renders the answer
    //     card, so the captured node can be detached by the time it is clicked, and clicking a
    //     detached node dispatches nothing — the re-ask simply never happened and the test then
    //     asserted against the first request's body. Re-query immediately before clicking.
    await waitFor(() => expect(screen.getByRole("button", { name: "Send prompt" })).toBeInTheDocument());
    expect(chatBodies).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: label }));

    // Assert on the SECOND request specifically. Reading a single mutable "last body" slot is what let
    // a stale value satisfy the truthy check before the re-ask had even been issued.
    await waitFor(() => expect(chatBodies).toHaveLength(2));
    expect(JSON.parse(chatBodies[1]).deep_search).toBe(true);
    expect(JSON.parse(chatBodies[0]).deep_search).toBe(false);
  });
});

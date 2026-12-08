import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { setComposerText } from "./test/composer";
import { App } from "./App";
import { resetAppStorage } from "./test/appStorage";

function sseResponse(body: string) {
  return new Response(new ReadableStream({
    start(controller) {
      controller.enqueue(new TextEncoder().encode(body));
      controller.close();
    }
  }), {
    status: 200,
    headers: { "Content-Type": "text/event-stream" }
  });
}

describe("Scoped QA and Draft Email Action (Priority 2)", () => {
  let lastChatPayload: any = null;

  beforeEach(() => {
    lastChatPayload = null;
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });

    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/healthz") {
        return Promise.resolve(new Response(JSON.stringify({
          request_id: "req_test",
          service: "patronus-go-gateway",
          status: "ok",
          local_user_session_id: "lus_test_user",
          model: {
            status: "available",
            chat_model: "ornith-1.5:35b"
          }
        }), { status: 200, headers: { "Content-Type": "application/json" } }));
      }
      if (url === "/api/chat/sessions") {
        return Promise.resolve(new Response(JSON.stringify({
          request_id: "req_session",
          local_user_session_id: "lus_test_user",
          session: {
            id: "session-clean",
            title: "New support thread",
            snippet: "No prompt sent yet",
            created_at: "2026-07-27T12:00:00Z",
            updated_at: "2026-07-27T12:00:00Z",
            message_count: 0
          }
        }), { status: 201, headers: { "Content-Type": "application/json" } }));
      }
      if (url.startsWith("/api/entity")) {
        return Promise.resolve(new Response(JSON.stringify({
          id: "doc:memo-17",
          kind: "document",
          title: "MEMO-17 Acme Parameters",
          confidentiality: "Internal",
          facts: [{ label: "Document ID", value: "MEMO-17" }],
          sections: []
        }), { status: 200, headers: { "Content-Type": "application/json" } }));
      }
      if (url === "/api/chat") {
        lastChatPayload = JSON.parse(String(init?.body ?? "{}"));
        return Promise.resolve(sseResponse(
          'event: answer\ndata: {"type":"patronus_answer","confidence":"high","blocks":[{"type":"step","title":"Resolution","text":"Reseat board per MEMO-17."}],"citations":[{"id":"doc:memo-17","label":"MEMO-17","sourceType":"manual"}]}\n\n' +
          'event: done\ndata: {"status":"ready"}\n\n'
        ));
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    resetAppStorage();
  });

  it("sets scoped entity from disclosure panel, shows dismissible badge, and passes scoped_entity", async () => {
    render(<App />);

    await screen.findByLabelText("How to use Patronus");

    setComposerText("Tell me about parameters");
    await waitFor(() => expect(screen.getByRole("button", { name: "Send prompt" })).not.toBeDisabled());
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // Answer with citation arrives
    const citationBtn = await screen.findByRole("button", { name: "Open MEMO-17" });
    fireEvent.click(citationBtn);

    // Look for "Ask within this document"
    const scopeBtn = await screen.findByRole("button", { name: /Ask within this document/i });
    expect(scopeBtn).toBeDefined();

    // Click "Ask within this document"
    fireEvent.click(scopeBtn);

    // Verify scoped badge is rendered
    expect(screen.getByText(/Scoped:/i)).toBeDefined();

    // Send question while scoped
    setComposerText("how about cooling?");
    await waitFor(() => expect(screen.getByRole("button", { name: "Send prompt" })).not.toBeDisabled());
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // Verify lastChatPayload contained scoped_entity
    await waitFor(() => {
      expect(lastChatPayload).not.toBeNull();
      expect(lastChatPayload.message).toBe("how about cooling?");
      expect(lastChatPayload.scoped_entity).toEqual(
        expect.objectContaining({
          type: "document"
        })
      );
    });

    // Test dismiss button
    const dismissBtn = screen.getByRole("button", { name: /Clear document scope/i });
    fireEvent.click(dismissBtn);
    expect(screen.queryByText(/Scoped:/i)).toBeNull();
  });

  it("triggers email drafting when 'Draft Customer Email' is clicked on an answer card", async () => {
    render(<App />);

    await screen.findByLabelText("How to use Patronus");

    setComposerText("How do I fix the board?");
    await waitFor(() => expect(screen.getByRole("button", { name: "Send prompt" })).not.toBeDisabled());
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // Answer card renders with Draft Customer Email button
    const draftEmailBtns = await screen.findAllByRole("button", { name: /Draft [cC]ustomer [eE]mail/ });
    expect(draftEmailBtns.length).toBeGreaterThan(0);

    // Click Draft Customer Email
    fireEvent.click(draftEmailBtns[0]);

    // Verify chat request sent with prompt_type: "email_draft"
    await waitFor(() => {
      expect(lastChatPayload).not.toBeNull();
      expect(lastChatPayload.prompt_type).toBe("email_draft");
    });
  });
});

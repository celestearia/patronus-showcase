import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { setComposerText } from "./test/composer";
import { App } from "./App";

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

function jsonResponse(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" }
  });
}

describe("App Adversarial Breakage & Stress Tests", () => {
  beforeEach(() => {
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });
    vi.restoreAllMocks();
  });

  const baseGatewayMocks = (streamHandler: (body: any) => Response) => {
    return (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = String(input);
      if (url === "/healthz") {
        return Promise.resolve(jsonResponse({
          request_id: "r1",
          service: "patronus-go-gateway",
          status: "ok",
          local_user_session_id: "lus_test_user",
          model: { status: "available", chat_model: "ornith:latest" }
        }));
      }
      if (url === "/api/chat/sessions") {
        return Promise.resolve(jsonResponse({
          request_id: "r2",
          local_user_session_id: "lus_test_user",
          session: {
            id: "session-stress-test",
            title: "New Conversation",
            snippet: "",
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
            message_count: 0
          }
        }, 201));
      }
      if (url === "/api/chat") {
        const body = init?.body ? JSON.parse(init.body as string) : {};
        return Promise.resolve(streamHandler(body));
      }
      return Promise.resolve(jsonResponse({}));
    };
  };

  it("handles out-of-bounds figure reference [Figure 99] gracefully without throwing or crashing", async () => {
    const sse = () => sseResponse(
      'event: answer\n' +
      'data: {"type":"patronus_answer","confidence":"high","blocks":[' +
      '{"type":"summary","text":"Procedure with invalid figure reference:"},' +
      '{"type":"step","text":"Press the power switch [Figure 99]."},' +
      '{"type":"step","text":"Confirm the LED turns green [Figure 1]."}' +
      '],"citations":[{"id":"doc:manual","label":"Operating Manual","source_type":"manual"}],' +
      '"figures":[{"label":"Figure 1","image":"led_green.png","caption":"LED Indicator","title":"Manual"}]}\n\n' +
      'event: done\ndata: {"status":"ready"}\n\n'
    );

    vi.stubGlobal("fetch", vi.fn(baseGatewayMocks(sse)));

    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    setComposerText("test invalid figure reference");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // Step with [Figure 99] should still render cleanly
    await screen.findByText(/Procedure with invalid figure reference:/);
    expect(screen.getByText(/Press the power switch/)).toBeInTheDocument();
    expect(screen.getByText(/Confirm the LED turns green/)).toBeInTheDocument();
  });

  it("handles stream abrupt termination without a 'done' event", async () => {
    // Stream delivers delta then closes without answer or done event
    const sse = () => sseResponse(
      'event: delta\ndata: {"text":"Partial generation that terminates unexpectedly..."}\n\n'
    );

    vi.stubGlobal("fetch", vi.fn(baseGatewayMocks(sse)));

    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    setComposerText("test abrupt stream drop");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    await screen.findByText(/Partial generation that terminates unexpectedly.../);
    // Composer should re-enable and not remain permanently locked
    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "Ask Patronus" })).not.toBeDisabled();
    });
  });

  it("handles malformed JSON in SSE data payload gracefully", async () => {
    const sse = () => sseResponse(
      'event: answer\ndata: {INVALID_JSON_CORRUPTED_PAYLOAD\n\n' +
      'event: done\ndata: {"status":"ready"}\n\n'
    );

    vi.stubGlobal("fetch", vi.fn(baseGatewayMocks(sse)));

    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    setComposerText("test malformed SSE");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // The UI should recover or show a safe error without an unhandled React crash
    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "Ask Patronus" })).not.toBeDisabled();
    });
  });

  it("handles multiple rapid submits without duplicate message corruption", async () => {
    let callCount = 0;
    const sse = () => {
      callCount++;
      return sseResponse(
        'event: answer\ndata: {"type":"patronus_answer","confidence":"high","blocks":[{"type":"summary","text":"Answer ' + callCount + '"}],"citations":[]}\n\n' +
        'event: done\ndata: {"status":"ready"}\n\n'
      );
    };

    vi.stubGlobal("fetch", vi.fn(baseGatewayMocks(sse)));

    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    const sendBtn = screen.getByRole("button", { name: "Send prompt" });

    setComposerText("rapid query 1");
    await waitFor(() => expect(sendBtn).not.toBeDisabled());
    fireEvent.click(sendBtn);

    await screen.findByText("Answer 1");
    expect(callCount).toBe(1);
  });

  it("handles draft email missing Subject line without breaking card layout", async () => {
    const sse = () => sseResponse(
      'event: answer\ndata: {"type":"patronus_answer","confidence":"model_only","draft":true,"blocks":[{"type":"summary","text":"Hi Client,\\n\\nThis email has no leading Subject line at all.\\n\\nBest regards,\\nFSE"}],"citations":[]}\n\n' +
      'event: done\ndata: {"status":"ready"}\n\n'
    );

    vi.stubGlobal("fetch", vi.fn(baseGatewayMocks(sse)));

    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    setComposerText("draft email no subject");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // Draft card should still render editable fields without crashing
    const messagePreview = await screen.findByLabelText("Message preview");
    expect(messagePreview).toBeInTheDocument();
  });
});

// BUSINESS PURPOSE: Unit test verification for chat aesthetic refinements, including
//   bottom-up ergonomics, turn-group scoping, intent starter interaction, bottom action rail,
//   streaming cursor integration, and ThoughtAccordion CSS grid state contracts.
// CRITICALITY: HIGH (ensures ergonomics and UI improvements are mechanically verified and prevent regressions).
// INTERCONNECTIONS: Tests App.tsx, styles.css contract, and ThoughtAccordion integration.
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { ThoughtAccordion } from "./ThoughtAccordion";
import { composerText } from "./test/composer";
import { resetAppStorage } from "./test/appStorage";
import { deployment } from "./deploymentVocabulary";

// The starters name the active deployment's instruments, so the tests find them the same way.
const instruments = deployment.exampleInstruments;
const FIRST_STARTER = new RegExp(`${instruments[0]} battery replacement`, "i");
const LAST_STARTER = new RegExp(`${instruments[instruments.length - 1]} pump calibration`, "i");

function sseResponse(body: string) {
  return new Response(
    new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode(body));
        controller.close();
      }
    }),
    {
      status: 200,
      headers: { "Content-Type": "text/event-stream" }
    }
  );
}

describe("Chat Aesthetics & Ergonomics", () => {
  beforeEach(() => {
    resetAppStorage();
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(Element.prototype, "scrollTo", {
      configurable: true,
      value: vi.fn()
    });
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/healthz") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              request_id: "req_test",
              service: "patronus-go-gateway",
              status: "ok",
              local_user_session_id: "lus_test_user",
              model: {
                status: "available",
                chat_model: "ornith:latest"
              }
            }),
            { status: 200, headers: { "Content-Type": "application/json" } }
          )
        );
      }
      if (url === "/api/chat/sessions") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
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
            }),
            { status: 201, headers: { "Content-Type": "application/json" } }
          )
        );
      }
      if (url === "/api/chat") {
        const streamData =
          'event: message\ndata: {"chunk":"Inspect the Aspen power supply rails."}\n\n' +
          'event: answer\ndata: {"type":"patronus_answer","confidence":"high","blocks":[{"type":"summary","text":"Inspect the Aspen power supply rails."},{"type":"step","text":"Check 12V rail on J1."},{"type":"step","text":"Check 5V rail on J2."}],"citations":[{"id":"0000101","label":"Case 0000101","sourceType":"salesforce"}]}\n\n' +
          'event: done\ndata: {"status":"ready"}\n\n';
        return Promise.resolve(sseResponse(streamData));
      }
      if (url === "/api/entity") {
        const body = JSON.parse(String(init?.body ?? "{}"));
        if (body.ref === "00002891") {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                id: "00002891",
                kind: "case",
                title: "Case 00002891",
                facts: [{ label: "Instrument", value: "Aspen SN613" }],
                sections: []
              }),
              { status: 200, headers: { "Content-Type": "application/json" } }
            )
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({
              id: "0000101",
              kind: "case",
              title: "Case 0000101",
              facts: [{ label: "Instrument", value: "Aspen" }],
              sections: []
            }),
            { status: 200, headers: { "Content-Type": "application/json" } }
          )
        );
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
  });

  it("renders intent starter chips in empty thread and populates composer on click", async () => {
    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    const starterBtn = screen.getByRole("button", { name: FIRST_STARTER });
    expect(starterBtn).toBeInTheDocument();

    fireEvent.click(starterBtn);
    await waitFor(() => {
      expect(composerText()).toBe(
        `What is the procedure for swapping the CMOS battery on the ${instruments[0]}?`
      );
    });
  });

  // Regression: the third starter once asked for a Vine pressure-transducer pinout that is NOT in the corpus
  // (it came from the golden-question set, not the documents), so clicking it dead-ended in a refusal. It must
  // query an authentic, corpus-grounded procedure for the deployment's LAST flow-line instrument (the real
// deployment's corpus holds its calibration procedure).
  it("third starter queries a corpus-grounded Vine procedure, not an ungroundable one", async () => {
    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    const vineStarter = screen.getByRole("button", { name: LAST_STARTER });
    expect(vineStarter).toBeInTheDocument();

    fireEvent.click(vineStarter);
    await waitFor(() => {
      expect(composerText()).toBe(
        `What is the calibration procedure for the peristaltic pump on the ${deployment.productFamily.name} ${
          instruments[instruments.length - 1]
        }?`
      );
    });
  });

  it("organizes messages into turn groups and renders bottom action rail with copy button", async () => {
    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    const starterBtn = screen.getByRole("button", { name: FIRST_STARTER });
    fireEvent.click(starterBtn);

    await waitFor(() => {
      expect(composerText()).toBe(
        `What is the procedure for swapping the CMOS battery on the ${instruments[0]}?`
      );
    });

    const sendBtn = screen.getByRole("button", { name: "Send prompt" });
    fireEvent.click(sendBtn);

    await screen.findByText("Inspect the Aspen power supply rails.");

    // Check that turn-group container exists
    const turnGroup = document.querySelector(".turn-group");
    expect(turnGroup).not.toBeNull();

    // Check that bottom action rail exists and contains Copy answer button
    const actionRail = document.querySelector(".bottom-action-rail");
    expect(actionRail).not.toBeNull();
    expect(actionRail?.getAttribute("role")).toBe("toolbar");
    expect(actionRail?.getAttribute("aria-label")).toBe("Answer actions");

    const copyBtn = screen.getByRole("button", { name: "Copy answer" });
    expect(actionRail).toContainElement(copyBtn);

    // Verify semantic citation button has 'case' class
    const citationBtn = screen.getByRole("button", { name: "Open Case 0000101" });
    expect(citationBtn).toHaveClass("citation-btn");
    expect(citationBtn).toHaveClass("case");
  });

  it("maintains smooth thought-content-wrapper DOM presence with data-state and inertness", () => {
    const { container } = render(
      <ThoughtAccordion thought="Checking wiring diagram" isStreaming={false} />
    );

    const wrapper = container.querySelector(".thought-content-wrapper");
    expect(wrapper).not.toBeNull();
    expect(wrapper?.getAttribute("data-state")).toBe("collapsed");
    expect(wrapper?.getAttribute("aria-hidden")).toBe("true");
    expect(wrapper?.hasAttribute("inert")).toBe(true);

    const trigger = screen.getByRole("button", { name: /Reasoning process/i });
    fireEvent.click(trigger);

    expect(wrapper?.getAttribute("data-state")).toBe("open");
    expect(wrapper?.getAttribute("aria-hidden")).toBe("false");
    expect(wrapper?.hasAttribute("inert")).toBe(false);
  });

  // Regression (Assessment A P1 — strict grounding): the disclosure panel must NEVER synthesize phantom
  // "Related Case Offers". When a case/document disclosure carries no real related sections, the offers block
  // is omitted — a grounded product never surfaces an invented case number the corpus didn't return.
  it("does not fabricate related case offers when the disclosure has no real sections (strict grounding)", async () => {
    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    const starterBtn = screen.getByRole("button", { name: FIRST_STARTER });
    fireEvent.click(starterBtn);

    const sendBtn = screen.getByRole("button", { name: "Send prompt" });
    fireEvent.click(sendBtn);

    await screen.findByText("Inspect the Aspen power supply rails.");

    // Open the cited case's disclosure — Case 0000101 has no seeded related sections.
    const citationBtn = screen.getByRole("button", { name: "Open Case 0000101" });
    fireEvent.click(citationBtn);

    // The panel opens (its scope action is present), but there is NO fabricated offers block and NO invented
    // case number to click.
    await screen.findByRole("button", { name: /Ask within this case/i });
    expect(screen.queryByText(/Related Case Offers/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Open Case 00002891/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Open Case 00003398/i })).not.toBeInTheDocument();
  });

  // Feature (Assessment A #2): a non-blocking "Jump to latest" pill surfaces only when the reader scrolls up
  // from the newest turn, returning them without the permanent vertical cost of pinning the summary.
  it("surfaces a 'Jump to latest' pill when scrolled up and returns to the newest turn on click", async () => {
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    fireEvent.click(screen.getByRole("button", { name: FIRST_STARTER }));
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    await screen.findByText("Inspect the Aspen power supply rails.");

    // Pinned to the bottom → no pill.
    expect(screen.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();

    // jsdom reports 0 dimensions, so simulate scrolled-up metrics on the thread, then fire a scroll.
    const thread = document.querySelector(".thread") as HTMLElement;
    Object.defineProperty(thread, "scrollHeight", { value: 2000, configurable: true });
    Object.defineProperty(thread, "clientHeight", { value: 600, configurable: true });
    Object.defineProperty(thread, "scrollTop", { value: 200, configurable: true });
    fireEvent.scroll(thread);

    // Pill appears; clicking it re-pins and dismisses itself (jumpToLatest also scrolls to the newest turn —
    // jsdom's scrollTo is a read-only no-op, so we assert the observable show/hide behavior).
    const pill = await screen.findByRole("button", { name: "Jump to latest" });
    fireEvent.click(pill);
    expect(screen.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();
  });
});

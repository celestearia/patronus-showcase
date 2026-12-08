import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { setComposerText } from "./test/composer";
import { App } from "./App";
import { normalizeCanvas } from "./envelope";
import { resetAppStorage } from "./test/appStorage";

const CMOS_IMAGE = "Arbor_Barcode_Reader_Troubleshooting_Replacement_Rev_1-pdfimg-002-010.jpg";

function sseResponse(body: string) {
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
function jsonResponse(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });
}
function gatewayMocks(answerBody: string) {
  return (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = String(input);
    if (url === "/healthz") {
      return Promise.resolve(jsonResponse({ request_id: "r1", service: "patronus-go-gateway", status: "ok", local_user_session_id: "lus_test_user", model: { status: "available", chat_model: "ornith:latest" } }));
    }
    if (url === "/api/chat/sessions") {
      return Promise.resolve(jsonResponse({ request_id: "r2", local_user_session_id: "lus_test_user", session: { id: "s1", title: "New", snippet: "", created_at: "2026-07-27T12:00:00Z", updated_at: "2026-07-27T12:00:00Z", message_count: 0 } }, 201));
    }
    if (url === "/api/chat") {
      return Promise.resolve(sseResponse(answerBody));
    }
    return Promise.resolve(jsonResponse({}));
  };
}

const canvasAnswer = (withCanvas: boolean) =>
  'event: answer\ndata: ' +
  JSON.stringify({
    type: "patronus_answer",
    confidence: "high",
    blocks: [
      { type: "summary", text: "Power the instrument down before you begin." },
      { type: "step", text: "Open the rear panel and locate the coin cell." }
    ],
    citations: [],
    ...(withCanvas
      ? { canvas: { kind: "schematic", part: "CMOS battery", figure: { label: "", image: CMOS_IMAGE, caption: "A close-up of the CMOS battery on the SBC", title: "Arbor Barcode Reader Troubleshooting" } } }
      : {})
  }) +
  '\n\nevent: done\ndata: {"status":"ready"}\n\n';

describe("Canvas (part spotlight)", () => {
  beforeEach(() => {
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 }); // wide -> auto-open
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });
    vi.restoreAllMocks();
    resetAppStorage();
  });

  it("normalizeCanvas is fail-closed: valid -> directive, malformed -> undefined", () => {
    const ok = normalizeCanvas({ kind: "schematic", part: "CMOS battery", figure: { image: CMOS_IMAGE, caption: "c", title: "t" } });
    expect(ok?.kind).toBe("schematic");
    if (ok?.kind !== "schematic") throw new Error("expected schematic");
    expect(ok.part).toBe("CMOS battery");
    expect(ok.figure.image).toBe(CMOS_IMAGE);
    // Malformed shapes are dropped so the Canvas never opens on a broken/spoofed payload.
    expect(normalizeCanvas({ kind: "schematic", part: "x", figure: {} })).toBeUndefined(); // no image
    expect(normalizeCanvas({ kind: "schematic", part: "", figure: { image: CMOS_IMAGE } })).toBeUndefined(); // no part
    expect(normalizeCanvas({ kind: "bogus" })).toBeUndefined(); // unknown kind
    expect(normalizeCanvas(null)).toBeUndefined();
  });

  it("normalizeCanvas accepts a well-formed table and drops a malformed one", () => {
    const t = normalizeCanvas({ kind: "table", table: { title: "Table 3", source: "BIO 50056", headers: ["Reagent", "Vendor"], rows: [["T7", "NEB"], [1, null]] } });
    expect(t?.kind).toBe("table");
    if (t?.kind !== "table") throw new Error("expected table");
    expect(t.table.headers).toEqual(["Reagent", "Vendor"]);
    expect(t.table.rows).toEqual([["T7", "NEB"], ["1", ""]]); // odd cells coerced to strings, not dropped
    expect(t.table.source).toBe("BIO 50056");
    // Degenerate tables are dropped.
    expect(normalizeCanvas({ kind: "table", table: { headers: ["only one"], rows: [["x"]] } })).toBeUndefined(); // <2 headers
    expect(normalizeCanvas({ kind: "table", table: { headers: ["a", "b"], rows: [] } })).toBeUndefined(); // no rows
    expect(normalizeCanvas({ kind: "table", table: { headers: ["a", "b"] } })).toBeUndefined(); // rows missing
    expect(normalizeCanvas({ kind: "table" })).toBeUndefined(); // table missing
  });

  it("auto-opens the right-panel Canvas (wide) when the answer carries a spotlight", async () => {
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(true))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("how do I change the CMOS battery");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // The Canvas mode opens on its own and shows the part + its reticled figure.
    const heading = await screen.findByRole("heading", { name: "CMOS battery" });
    expect(heading).toBeInTheDocument();
    // "Spotlight" appears TWICE by design — the mode tab and the kind badge above the part name — so each is
    // asserted specifically. A bare getByText would throw on the ambiguity, and getAllByText would pass even
    // if the badge silently disappeared.
    expect(screen.getByRole("tab", { name: "Spotlight" })).toHaveAttribute("aria-selected", "true");
    expect(heading.previousElementSibling).toHaveTextContent("Spotlight");
    expect(screen.getByRole("img", { name: "A close-up of the CMOS battery on the SBC" })).toBeInTheDocument();
  });

  it("re-opens the Canvas when the same query is re-asked after the user closed it (per-answer, not per-content)", async () => {
    // Regression: the auto-open guard was keyed by canvas CONTENT, so re-asking the same procedural question —
    // a NEW answer with an identical spotlight — looked "already opened" and never re-opened. Keying by ANSWER
    // fixes it: each new answer re-opens, while a streaming re-render of the same answer still does not.
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(true))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");

    setComposerText("how do I change the CMOS battery");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    expect(await screen.findByRole("heading", { name: "CMOS battery" })).toBeInTheDocument();

    // The FSE closes the panel.
    fireEvent.click(screen.getByRole("button", { name: "Close panel" }));
    await waitFor(() => expect(screen.queryByRole("heading", { name: "CMOS battery" })).toBeNull());

    // Re-asking the same thing must auto-open the Canvas again (a new answer, even with identical content).
    setComposerText("how do I change the CMOS battery");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    expect(await screen.findByRole("heading", { name: "CMOS battery" })).toBeInTheDocument();
  });

  it("offers a 'Spotlight' action on the answer card", async () => {
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(true))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("how do I change the CMOS battery");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    expect(await screen.findByRole("button", { name: "Spotlight CMOS battery" })).toBeInTheDocument();
  });

  // REGRESSION: the panel's tab bar was gated on `hasDisclosure && hasCanvas`, so an auto-opened Canvas
  // rendered with NO tabs. The FSE was given no affordance that Details existed, could not reach it from
  // the panel, and the panel's chrome changed shape depending on how it had been opened. Nothing covered
  // the tab bar at all, which is why the gate survived.
  it("shows both tabs when the Canvas auto-opens, before any citation has been opened", async () => {
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(true))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("how do I change the CMOS battery");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    await screen.findByRole("heading", { name: "CMOS battery" });

    const tabs = await screen.findByRole("tablist", { name: "Panel view" });
    expect(tabs).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Details" })).toBeInTheDocument();
    // The Canvas tab is the selected one, since that is what opened.
    expect(screen.getByRole("tab", { name: "Details" })).toHaveAttribute("aria-selected", "false");
  });

  it("Details explains itself when nothing has been opened, instead of a blank pane", async () => {
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(true))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("how do I change the CMOS battery");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    await screen.findByRole("heading", { name: "CMOS battery" });

    fireEvent.click(screen.getByRole("tab", { name: "Details" }));
    expect(await screen.findByText("Nothing opened yet.")).toBeInTheDocument();
    expect(screen.getByText(/Select a citation under the answer/)).toBeInTheDocument();
    // …and it is a real switch: the Canvas is no longer the shown pane.
    expect(screen.getByRole("tab", { name: "Details" })).toHaveAttribute("aria-selected", "true");
  });

  it("offers no switcher when there is no Canvas to switch to", async () => {
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(false))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("what torque for the pump bolts");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    await screen.findByText("Power the instrument down before you begin.");

    expect(screen.queryByRole("tablist", { name: "Panel view" })).toBeNull();
  });

  it("does NOT open a Canvas for an answer without a spotlight", async () => {
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(canvasAnswer(false))));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("what is in the operating manual");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));
    await screen.findByText("Power the instrument down before you begin.");
    expect(screen.queryByText("Spotlight")).toBeNull();
    expect(screen.queryByRole("button", { name: /Spotlight/ })).toBeNull();
  });

  it("auto-opens a TABLE Canvas and renders the grounded table + a 'View table' action", async () => {
    const tableAnswer =
      'event: answer\ndata: ' +
      JSON.stringify({
        type: "patronus_answer",
        confidence: "high",
        blocks: [{ type: "summary", text: "Gather the reagents listed, then begin." }],
        citations: [],
        canvas: {
          kind: "table",
          table: {
            title: "Table 3",
            source: "BIO 50056 Production of mRNA",
            headers: ["Reagent", "Vendor"],
            rows: [["RNase-free tips", "VWR"], ["T7 polymerase", "NEB"]]
          }
        }
      }) +
      '\n\nevent: done\ndata: {"status":"ready"}\n\n';
    vi.stubGlobal("fetch", vi.fn(gatewayMocks(tableAnswer)));
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    setComposerText("how do I produce mRNA");
    fireEvent.click(screen.getByRole("button", { name: "Send prompt" }));

    // The Canvas opens in table mode: the "Reference table" kind label, the caption as a heading, the REAL
    // headers and a verbatim cell, all inside a proper <table>.
    expect(await screen.findByRole("heading", { name: "Table 3" })).toBeInTheDocument();
    expect(screen.getByText("Reference table")).toBeInTheDocument();
    const table = screen.getByRole("table");
    expect(table).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Reagent" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "RNase-free tips" })).toBeInTheDocument();
    expect(screen.getByText("BIO 50056 Production of mRNA")).toBeInTheDocument();
    // The per-answer action says "View table", not "Spotlight …".
    expect(screen.getByRole("button", { name: "View table" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Spotlight/ })).toBeNull();
  });
});

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AdminSurface } from "./AdminSurface"; // AdminShell (the PTY terminal) is stubbed globally in test/setup.ts

const STATS = { docs: 293, chunks: 2936, figures: 87, cases: 0, described: 1470 };

// digitsOf builds a locale-agnostic text matcher for a rendered count: it compares only the digits of a LEAF
// node, so it matches whatever grouping separator the runtime locale used (or none).
const digitsOf = (n: number) => (content: string, element: Element | null) =>
  (element?.children.length ?? 0) === 0 && content.replace(/\D/g, "") === String(n);
const IDLE = { state: "idle", started_at: null, finished_at: null, returncode: null };

// worker builds a stateful fake gateway: corpus stats, a mutable re-ingest job, and a POST trigger that
// (by default) moves the job to "running". Override `reingest`/`onTrigger` per test.
function mockGateway(opts: {
  job?: unknown;
  logs?: { lines: string[]; cursor: number };
  onTrigger?: () => { status: number; body: unknown };
} = {}) {
  let job: unknown = opts.job ?? IDLE;
  let corporaReads = 0;
  const json = (body: unknown, status = 200) =>
    Promise.resolve(new Response(JSON.stringify(body), {
      status, headers: { "Content-Type": "application/json" }
    }));
  vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url.includes("/cleaner/corpus")) return json(STATS);
    if (url.includes("/admin/corpora")) {
      corporaReads += 1;
      return json({ ok: true, corpora: [], root: "data", embed_model: "qwen3-embedding:0.6b", ingest_store: "" });
    }
    if (url.includes("/cleaner/status")) return json({
      ok: true, status: "READY", ollama_url: "", ollama_model: "gemma4:31b",
      // allowed_roots carries MEASURED roots now, not bare strings — a string fixture would quietly make
      // the File servers panel render undefined for every field.
      allowed_roots: [{ path: "Mika/Documents", resolved: "/repo/Mika/Documents", readable: true, entries: 1, reason: "readable", detail: "readable, has entries" }],
      max_workers: 6, processing: "", salesforce_mode: "READ_ONLY", security_guard: ""
    });
    if (url.includes("/cleaner/reingest/logs")) return json(opts.logs ?? { lines: [], cursor: 0 });
    if (url.includes("/cleaner/reingest/status")) return json(job);
    if (url.includes("/cleaner/reingest") && init?.method === "POST") {
      const res = opts.onTrigger?.() ?? { status: 202, body: { started: true, reason: "started" } };
      job = { state: "running", started_at: 1, finished_at: null, returncode: null };
      return json(res.body, res.status);
    }
    return Promise.reject(new Error(`unexpected fetch ${url}`));
  }));
  return { setJob: (next: unknown) => { job = next; }, corporaReads: () => corporaReads };
}

function openCleaner() {
  render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
  // The cleaner is the second STAGE of the Content section now, not a tab of its own — Content is also the
  // default section, so this click is idempotent. See Docs/design/ux/admin-plane-information-architecture.md §3.1.
  fireEvent.click(screen.getByRole("tab", { name: "Content" }));
}

describe("AdminSurface — Cleaners stage", () => {
  beforeEach(() => mockGateway());
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });



  it("triggers a re-ingest and reflects the running state", async () => {
    mockGateway();
    openCleaner();
    const button = await screen.findByRole("button", { name: /Re-ingest described figures/ });
    fireEvent.click(button);
    expect(await screen.findByText(/Re-ingesting the cleaned corpus/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Re-ingesting/ })).toBeDisabled();
  });

  it("shows an already-running notice without an error when the worker returns 409", async () => {
    mockGateway({ onTrigger: () => ({ status: 409, body: { started: false, reason: "a re-ingest is already running" } }) });
    openCleaner();
    fireEvent.click(await screen.findByRole("button", { name: /Re-ingest described figures/ }));
    expect(await screen.findByText(/Re-ingesting the cleaned corpus/)).toBeInTheDocument();
    // A 409 is a legitimate state, not a failure — no error band.
    expect(screen.queryByText(/Couldn't start a re-ingest/)).not.toBeInTheDocument();
  });

  it("renders a completed re-ingest with its counts", async () => {
    mockGateway({
      job: { state: "done", started_at: 1, finished_at: 2, returncode: 0,
             result: { docs: 4, chunks: 51, skipped: 289 } }
    });
    openCleaner();
    expect(await screen.findByText(/Re-ingested/)).toBeInTheDocument();
    expect(screen.getByText("4")).toBeInTheDocument(); // documents ingested
    expect(screen.getByText("51")).toBeInTheDocument(); // chunks written
    expect(screen.getByText(/289 unchanged/)).toBeInTheDocument();
  });

  // A FINISHED re-ingest must re-probe the corpus. The corpus card used to live inside this dashboard, so
  // refreshing it was a local setState; it now lives in the Corpus stage at the end of the pipeline and the
  // dashboard reports upward instead. A mutation that replaced that callback with a no-op left the whole
  // suite green — meaning the surface would have kept showing pre-ingest counts after a successful ingest.
  //
  // REAL timers, with the 2s poll interval waited out. Fake timers do not work here: the transition needs the
  // mount fetch to resolve, the poll to fire, and that poll's fetch to resolve, and faking the clock advances
  // none of the promise chain — the job never left "running" and the test passed for the wrong reason.
  it("re-probes the corpus when a re-ingest finishes", async () => {
    const gateway = mockGateway({ job: { state: "running", started_at: 1, finished_at: null, returncode: null } });
    openCleaner();
    // The pipeline's Corpus stage reads the registry on mount; that read is the baseline.
    await waitFor(() => expect(gateway.corporaReads()).toBeGreaterThan(0));
    const before = gateway.corporaReads();
    // Seen as running, so the dashboard is polling.
    expect(await screen.findByText(/Re-ingesting the cleaned corpus/)).toBeInTheDocument();

    gateway.setJob({ state: "done", started_at: 1, finished_at: 2, returncode: 0,
                     result: { docs: 1, chunks: 2, skipped: 3 } });
    await waitFor(() => expect(gateway.corporaReads()).toBeGreaterThan(before), { timeout: 6000 });
  }, 10_000);

  // A re-ingest over a few hundred documents takes minutes. Before this the only sign of life was a disabled
  // button, which is indistinguishable from a hung request.
  it("shows a determinate progress bar from the worker's own counters", async () => {
    mockGateway({
      job: { state: "running", started_at: 1, finished_at: null, returncode: null },
      logs: { lines: ["[1/293] starting", "[117/293] cleaning Aspen manual.pdf"], cursor: 2 }
    });
    openCleaner();
    const bar = await screen.findByRole("progressbar", { name: "Re-ingest progress" });
    // The LATEST line wins, not the first.
    expect(bar.getAttribute("aria-valuenow")).toBe("117");
    expect(bar.getAttribute("aria-valuemax")).toBe("293");
    expect(await screen.findByText(/40%/)).toBeInTheDocument();
    expect(screen.getByText(/cleaning Aspen manual\.pdf/)).toBeInTheDocument();
    // The fill is driven by transform, not width — animating width thrashes layout.
    const fill = bar.querySelector(".admin-progress-fill") as HTMLElement;
    expect(fill.style.transform).toBe(`scaleX(${117 / 293})`);
    expect(fill.className).not.toContain("is-indeterminate");
  });

  // Before the worker has counted the documents there is no fraction to show, and inventing one would look
  // authoritative. The bar says "working" instead.
  it("falls back to an indeterminate bar before the worker reports a count", async () => {
    mockGateway({
      job: { state: "running", started_at: 1, finished_at: null, returncode: null },
      logs: { lines: ["ingest: opening the corpus"], cursor: 1 }
    });
    openCleaner();
    const bar = await screen.findByRole("progressbar", { name: "Re-ingest progress" });
    expect(bar.getAttribute("aria-valuenow")).toBeNull();
    expect(bar.getAttribute("aria-valuetext")).toBe("starting");
    expect(bar.querySelector(".admin-progress-fill")!.className).toContain("is-indeterminate");
    expect(screen.getByText(/Starting the ingest worker/)).toBeInTheDocument();
    // And no percentage anywhere, because none is known.
    expect(screen.queryByText(/%/)).toBeNull();
  });

  // A bar left on screen after the job ends reads as still working.
  it("shows no bar when no job is running", async () => {
    mockGateway({ job: { state: "done", started_at: 1, finished_at: 2, returncode: 0,
                         result: { docs: 4, chunks: 51, skipped: 289 } } });
    openCleaner();
    await screen.findByText(/Re-ingested/);
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  // Progress is not a console feature. The lines are drained for every run, and echoed to the terminal only
  // when the run was started from it — the two used to be the same condition, so a button-started run showed
  // no progress at all.
  it("reads progress even when the console is not narrating", async () => {
    const gateway = mockGateway({
      logs: { lines: ["[7/10] x"], cursor: 1 }
    });
    openCleaner();
    fireEvent.click(await screen.findByRole("button", { name: /Re-ingest described figures/ }));
    const bar = await screen.findByRole("progressbar", { name: "Re-ingest progress" });
    expect(bar.getAttribute("aria-valuenow")).toBe("7");
    void gateway;
  });

  it("surfaces a failed re-ingest with its bounded error", async () => {
    mockGateway({
      job: { state: "failed", started_at: 1, finished_at: 2, returncode: 1, error: "embedding backend refused" }
    });
    openCleaner();
    expect(await screen.findByText(/Re-ingest failed — embedding backend refused/)).toBeInTheDocument();
  });

  it("shows a trigger error when the worker rejects the POST outright", async () => {
    mockGateway({ onTrigger: () => { throw new Error("boom"); } });
    openCleaner();
    fireEvent.click(await screen.findByRole("button", { name: /Re-ingest described figures/ }));
    expect(await screen.findByText(/Couldn't start a re-ingest/)).toBeInTheDocument();
  });
});

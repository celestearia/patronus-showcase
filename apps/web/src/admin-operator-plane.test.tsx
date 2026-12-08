// The operator plane's two re-grounded panels: Corpora (what answers) and File servers (what the cleaner may
// read). Both replaced surfaces that asserted health they had not measured, so these tests are mostly about
// what the panel must NOT say.
//
// Corpora replaced a card titled "LanceDB corpus" that proxied the Python worker for table counts: it read
// "unreachable" on every Go-native deployment (the worker is what the Go path replaced) and described the
// ingest store rather than the snapshots chat answers from. File servers rendered a green pip per configured
// path, asserting six healthy sources where three of the shipped roots do not exist on a normal install.
import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AdminSurface } from "./AdminSurface";

const json = (body: unknown, status = 200) =>
  Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));

const SERVING_CORPUS = {
  id: "corpus-docs", label: "Documents and cases", role: "primary", kind: "docs",
  path: "data/patronus_corpus.db", resolved_path: "/repo/data/patronus_corpus.db",
  available: true, reason: "available", detail: "6256 chunks, dim 1024, embedded with qwen3-embedding:0.6b",
  embedding_model: "qwen3-embedding:0.6b", schema_version: 1, dim: 1024, chunks: 6256,
  size_bytes: 43_159_552,
  // Measured on the shipped corpus: chunk counts and the DOCUMENTS behind them. The gap is the defect this
  // fixture exists to pin — 315 salesforce.case chunks come from 128 cases, and the panel printed 315.
  sources: {
    "document.figure": { chunks: 3066, docs: 190 },
    document: { chunks: 2875, docs: 294 },
    "salesforce.case": { chunks: 315, docs: 128 }
  },
  problems: []
};

const BROKEN_CORPUS = {
  id: "corpus-email", label: "Email correspondence", role: "escalation", kind: "email",
  path: "data/patronus_emails_qwen.db", resolved_path: "/repo/data/patronus_emails_qwen.db",
  available: false, reason: "embed_model_mismatch",
  detail: 'embedded with "bge-m3" but the gateway queries with "qwen3-embedding:0.6b" — searching one latent space with another\'s query vectors degrades retrieval silently',
  embedding_model: "bge-m3", schema_version: 1, dim: 1024, chunks: 8898,
  size_bytes: 51_408_896, sources: { "outlook.email": { chunks: 8898, docs: 6372 } }, problems: []
};

const INGEST_STORE =
  "LanceDB (ingest side, via the Python worker) — re-ingest writes here; chat keeps serving the exported " +
  "snapshot until `make snapshot-refresh` publishes a new one";


// The registry as the gateway ships it, verified against the live endpoint: three providers with connectors
// and three ticketing systems declared but unbuilt.
const SOURCES = [
  { id: "document", label: "Documents and manuals", kind: "document", implemented: true, active: false, base_url: "", reason: "", chunk_sources: ["document", "document.figure"], host_suffixes: [], self_hosted: false },
  { id: "salesforce", label: "Salesforce", kind: "case", implemented: true, active: true, base_url: "", reason: "", chunk_sources: ["salesforce.case"], host_suffixes: ["salesforce.com", "force.com"], self_hosted: false },
  { id: "zendesk", label: "Zendesk", kind: "case", implemented: false, active: false, base_url: "", reason: "this source has no connector yet: Zendesk — needs a connector: API-token auth", chunk_sources: ["zendesk.ticket"], host_suffixes: ["zendesk.com"], self_hosted: false },
  { id: "zammad", label: "Zammad", kind: "case", implemented: false, active: false, base_url: "", reason: "this source has no connector yet: Zammad — needs a connector: token auth", chunk_sources: ["zammad.ticket"], host_suffixes: [], self_hosted: true },
  { id: "glpi", label: "GLPI", kind: "case", implemented: false, active: false, base_url: "", reason: "this source has no connector yet: GLPI — needs a connector: session-token auth", chunk_sources: ["glpi.ticket"], host_suffixes: [], self_hosted: true },
  { id: "outlook", label: "Outlook mail", kind: "email", implemented: true, active: false, base_url: "", reason: "", chunk_sources: ["outlook.email"], host_suffixes: [], self_hosted: false }
];


const STORAGE_NOTE =
  "A location may be any path this machine can reach, including a mounted network share (NFS, SMB, AFP, " +
  "sshfs). Patronus reads and writes through the filesystem — there is no object-storage client, and the " +
  "corpus could not use one anyway because it is a SQLite file and needs real file locking.";

// The corpus consequence is deliberately NOT "slows retrieval": the corpus is read once at boot.
const CORPUS_CONSEQUENCE =
  "On a network share this slows STARTUP, not answers: the corpus is read once at boot and held in memory, " +
  "so retrieval never touches the file again. Expect a slower restart after a refresh.";

const LOCATIONS = [
  { id: "s1", kind: "source", path: "Mika/Documents", label: "", configured: true, removable: true,
    resolved: "/repo/Mika/Documents", exists: true, writable: true, fs_type: "apfs", remote: false,
    remote_known: true, latency_micros: 8, reason: "ok", detail: "on this machine (apfs) · 8µs round trip", consequence: "" },
  { id: "s2", kind: "source", path: "/Volumes/nas/docs", label: "", configured: true, removable: true,
    resolved: "/Volumes/nas/docs", exists: true, writable: false, fs_type: "smbfs", remote: true,
    remote_known: true, latency_micros: 4200, reason: "ok", detail: "on a network filesystem (smbfs) · 4.2ms round trip",
    consequence: "Documents are read from here during a clean or an ingest, so a slow share makes those slower roughly in proportion to how many files are read. Answering is unaffected." },
  { id: "o1", kind: "output", path: "data/cleaned", label: "", configured: true, removable: true,
    resolved: "/repo/data/cleaned", exists: true, writable: true, fs_type: "apfs", remote: false,
    remote_known: true, latency_micros: 7, reason: "ok", detail: "on this machine (apfs) · 7µs round trip", consequence: "" },
  { id: "corpus-root", kind: "corpus", path: "/Volumes/nas/corpus", label: "where corpora live",
    configured: true, removable: false, resolved: "/Volumes/nas/corpus", exists: true, writable: true,
    fs_type: "nfs", remote: true, remote_known: true, latency_micros: 3100, reason: "ok",
    detail: "on a network filesystem (nfs) · 3.1ms round trip", consequence: CORPUS_CONSEQUENCE },
  { id: "gateway-db", kind: "gateway_db", path: "data/patronus-gateway.sqlite3", label: "the gateway's own database",
    configured: true, removable: false, resolved: "/repo/data/patronus-gateway.sqlite3", exists: true,
    writable: true, fs_type: "apfs", remote: false, remote_known: true, latency_micros: 6, reason: "ok",
    detail: "on this machine (apfs) · 6µs round trip", consequence: "" }
];

const ROOTS = [
  { path: "Mika/Documents", resolved: "/repo/Mika/Documents", readable: true, entries: 1, reason: "readable", detail: "readable, has entries" },
  { path: "mnt", resolved: "/repo/mnt", readable: false, entries: -1, reason: "missing", detail: "nothing at this path — expected when no file server is mounted here" },
  { path: "/Volumes", resolved: "/Volumes", readable: true, entries: 0, reason: "empty", detail: "readable, but no entries — a mount point with nothing mounted looks like this too" }
];

// stubGateway answers the operator plane's reads. corpora/roots are overridable per test; everything else is
// the minimum each panel needs to render.
function stubGateway(opts: {
  corpora?: unknown; corporaStatus?: number; roots?: unknown;
  cleanerStatus?: string; cleanerReason?: string; outputWritable?: boolean;
  upload?: unknown; uploadError?: { status: number; body: unknown }; allowedExtensions?: string[];
  parseError?: { status: number; body: unknown };
  sources?: unknown; sourcesStatus?: number;
  activateError?: { status: number; body: unknown };
  storage?: unknown; storageStatus?: number;
  addError?: { status: number; body: unknown };
} = {}) {
  const fetchSpy = vi.fn((input: RequestInfo | URL, _init?: RequestInit) => {
    const url = String(input);
    if (url.includes("/admin/storage/add")) {
      return opts.addError ? json(opts.addError.body, opts.addError.status) : json({ ok: true });
    }
    if (url.includes("/admin/storage/remove")) return json({ ok: true });
    if (url.includes("/admin/storage")) {
      return json(opts.storage ?? { ok: true, locations: LOCATIONS, note: STORAGE_NOTE }, opts.storageStatus ?? 200);
    }
    if (url.includes("/admin/sources/activate")) {
      return opts.activateError
        ? json(opts.activateError.body, opts.activateError.status)
        : json({ ok: true });
    }
    if (url.includes("/admin/sources")) {
      return json(opts.sources ?? { ok: true, sources: SOURCES }, opts.sourcesStatus ?? 200);
    }
    if (url.includes("/cleaner/upload")) {
      if (opts.uploadError) return json(opts.uploadError.body, opts.uploadError.status);
      return json(opts.upload ?? {
        ok: true, destination: "/repo/Mika/Documents", saved: 2, refused: 0,
        files: [
          { name: "manual.pdf", saved: true, bytes: 4, path: "/repo/Mika/Documents/manual.pdf" },
          { name: "spec.pdf", saved: true, bytes: 4, path: "/repo/Mika/Documents/spec.pdf" }
        ]
      });
    }
    if (url.includes("/cleaner/parse")) {
      return opts.parseError
        ? json(opts.parseError.body, opts.parseError.status)
        : json({ ok: true, markdown: "# doc", saved_markdown: "" });
    }
    if (url.includes("/cleaner/batch")) {
      return json({ ok: true, total_files: 5, success_count: 4, output_dir: "data/cleaned", cleaned_files: [] });
    }
    if (url.includes("/cleaner/salesforce")) {
      return json({ ok: true, markdown: "# case", access_mode: "READ_ONLY", token_state: "REDACTED" });
    }
    if (url.includes("/admin/corpora")) {
      return json(opts.corpora ?? {
        ok: true, corpora: [SERVING_CORPUS], root: "data",
        embed_model: "qwen3-embedding:0.6b", ingest_store: INGEST_STORE
      }, opts.corporaStatus ?? 200);
    }
    if (url.includes("/admin/db")) {
      return json({ ok: true, store: {
        path: "data/patronus-gateway.sqlite3", size_bytes: 106_496, sessions: 4, messages: 40,
        cold_archives: 0, archived: 0, compressed: 0, roles: 2, settings: 0
      } });
    }
    if (url.includes("/cleaner/status")) {
      return json({
        ok: true, status: opts.cleanerStatus ?? "READY", reason: opts.cleanerReason ?? "",
        ollama_url: "", ollama_model: "ornith-1.5:35b",
        output_writable: opts.outputWritable ?? true,
        allowed_extensions: opts.allowedExtensions ?? ["docx", "json", "jpeg", "jpg", "md", "pdf", "png", "pptx", "txt", "xls", "xlsx"],
        allowed_roots: opts.roots ?? ROOTS, max_workers: 6,
        // Capabilities are NESTED in the real payload. This fixture had them flat, which no test caught
        // until the connector cards moved into this panel — a fixture that does not match the API is a
        // test that proves something the gateway never does.
        capabilities: { processing: "LOCAL_FILE_SERVER_AND_MICROSOFT_365", salesforce_mode: "STRICTLY_READ_ONLY_NO_WRITES", security_guard: "ANTI_JS_INJECTION_AND_CSP_ENFORCED" }
      });
    }
    if (url.includes("/cleaner/corpus")) return json({ docs: 293, chunks: 2936, figures: 87, cases: 0, described: 1470 });
    if (url.includes("/cleaner/reingest/status")) return json({ state: "idle", started_at: null, finished_at: null, returncode: null });
    if (url.includes("/admin/settings")) return json({ ok: true, settings: [], locked: [], posture: { source_fetch_hosts: [] } });
    return json({ ok: true });
  });
  vi.stubGlobal("fetch", fetchSpy);
  return fetchSpy;
}

// Sources, Cleaners, Storage and Corpus are no longer four tabs — they are four STAGES of the one Content
// section, rendered on one page in pipeline order (sources → cleaners → storage → corpus). So every panel
// below opens the same way, and the fact that they now coexist on one page is exactly what the
// "appears once" assertions in this file check.
// See Docs/design/ux/admin-plane-information-architecture.md §3.1.
function openContent() {
  render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
  fireEvent.click(screen.getByRole("tab", { name: "Content" }));
}

function openRuntime() {
  render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
  fireEvent.click(screen.getByRole("tab", { name: "Runtime" }));
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// THE CORPUS CARD — one card now, where there were two. "Corpus (SQLite)" sat on Document cleaner and
// "Corpora" on DB health; both called fetchCorpora and both printed the primary's chunks, dimension,
// embedding model, size and path. These tests are the union of both suites with the overlap removed: the
// registry's facts are asserted once, and the per-source breakdown (the only thing the cleaner's copy added)
// is asserted as its own thing. See Docs/design/ux/admin-plane-information-architecture.md §1.1 and §1.5.
describe("Corpus card (the end of the pipeline)", () => {
  it("reports the serving corpus with values MEASURED from the snapshot", async () => {
    stubGateway();
    openContent();
    expect(await screen.findByRole("heading", { name: "Registered corpora" })).toBeInTheDocument();
    expect(await screen.findByText(/corpus-docs/)).toBeInTheDocument();
    // The measured facts, not the registry row: chunk count, dim and the model it was BUILT with.
    const hint = await screen.findByText(/dim 1024/);
    expect(hint.textContent).toMatch(/qwen3-embedding:0\.6b/);
    expect(hint.textContent?.replace(/\D/g, "")).toContain("6256");
    // The resolved path, because when a corpus is missing that is usually the answer.
    expect(await screen.findByText("/repo/data/patronus_corpus.db")).toBeInTheDocument();
  });

  // The breakdown is what the cleaner's copy of this card contributed, and it is read from the corpus's OWN
  // source labels rather than a fixed list of domain categories.
  it("breaks the primary down by its own source labels", async () => {
    stubGateway();
    openContent();
    expect(await screen.findByRole("heading", { name: /What the primary holds, by source/ })).toBeInTheDocument();
    expect(await screen.findByText("document.figure")).toBeInTheDocument();
    expect(await screen.findByText("salesforce.case")).toBeInTheDocument();
  });

  // REPORTED: "there aren't 315 cases in the corpus". There are 128 — 315 was the CHUNK count, printed as a
  // bare number under the label "salesforce.case", which reads as a case count. Measured on the shipped
  // corpus: document 2,875 chunks from 294 docs, document.figure 3,066 from 190, salesforce.case 315 from 128.
  // Every one was roughly 2–3x what the operator understood it to mean.
  it("labels chunks as chunks and documents as documents", async () => {
    stubGateway();
    openContent();
    await screen.findByRole("heading", { name: /What the primary holds, by source/ });

    const rowFor = (label: string) => screen.getByText(label).closest("div")!;
    for (const [label, docs, chunks] of [
      ["salesforce.case", "128", "315"],
      ["document", "294", "2,875"],
      ["document.figure", "190", "3,066"]
    ] as const) {
      const row = rowFor(label);
      // Locale-agnostic on the digits, but the WORDS must be there: a number with no unit is what caused this.
      expect(row.textContent!.replace(/[^\d]/g, "")).toContain(docs.replace(/,/g, ""));
      expect(row.textContent!.replace(/[^\d]/g, "")).toContain(chunks.replace(/,/g, ""));
      expect(row.textContent).toMatch(/documents/);
      expect(row.textContent).toMatch(/chunks/);
    }
    // And the page explains why the two differ, so the gap does not read as an inconsistency.
    expect(screen.getByText(/retrieval searches\s+chunks/)).toBeInTheDocument();
  });

  // An older gateway sends a bare number. Reading .chunks off it is undefined, and .toLocaleString() on that
  // THREW — taking the whole Content page down, the way a flat `capabilities` once broke the Sources panel.
  it("renders an older gateway's bare chunk counts instead of crashing", async () => {
    stubGateway({ corpora: {
      ok: true, root: "data", embed_model: "qwen3-embedding:0.6b", ingest_store: INGEST_STORE,
      corpora: [{ ...SERVING_CORPUS, sources: { document: 2875, "salesforce.case": 315 } }]
    } });
    openContent();
    await screen.findByRole("heading", { name: /What the primary holds, by source/ });
    const row = screen.getByText("salesforce.case").closest("div")!;
    expect(row.textContent).toMatch(/chunks/);
    // No document count is claimed, because the old payload cannot supply one.
    expect(row.textContent).not.toMatch(/documents/);
  });

  // docs: 0 means NOT MEASURED (the snapshot has no doc_id column), which is a different fact from "zero
  // documents" — so it is omitted rather than printed as 0.
  it("omits the document count when the snapshot could not supply one", async () => {
    stubGateway({ corpora: {
      ok: true, root: "data", embed_model: "qwen3-embedding:0.6b", ingest_store: INGEST_STORE,
      corpora: [{ ...SERVING_CORPUS, sources: { document: { chunks: 2875, docs: 0 } } }]
    } });
    openContent();
    await screen.findByRole("heading", { name: /What the primary holds, by source/ });
    const row = screen.getByText("document").closest("div")!;
    expect(row.textContent).toMatch(/2.?875 chunks/);
    expect(row.textContent).not.toMatch(/0 documents/);
  });

  // The chunk total belongs to the registry row. Printing it AGAIN as a metric beside the per-source
  // breakdown is the duplication that merging these two cards was supposed to end, so it is asserted gone.
  it("does not restate the chunk total beside the breakdown", async () => {
    stubGateway();
    openContent();
    await screen.findByRole("heading", { name: /What the primary holds, by source/ });
    expect(screen.queryByText("Chunks")).toBeNull();
    // 6,256 is stated exactly once on the page — in the registry row's measured hint.
    const totals = screen.queryAllByText(/6.?256/);
    expect(totals).toHaveLength(1);
  });

  it("never says 'unreachable' — the old panel's permanent state on a Go-native deployment", async () => {
    stubGateway();
    openContent();
    await screen.findByRole("heading", { name: "Registered corpora" });
    expect(screen.queryByText(/unreachable/i)).toBeNull();
    expect(screen.queryByText(/RAG worker may be offline/i)).toBeNull();
    // And it must not be titled after the ingest store it does not read.
    expect(screen.queryByRole("heading", { name: "LanceDB corpus" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Vision pass" })).toBeNull();
  });

  it("names the ingest store without claiming counts for it", async () => {
    stubGateway();
    openContent();
    const note = await screen.findByText(/LanceDB \(ingest side/);
    expect(note.textContent).toMatch(/snapshot-refresh/);
  });

  it("shows an unavailable serving corpus with its reason and the actionable detail", async () => {
    stubGateway({ corpora: {
      ok: true, corpora: [SERVING_CORPUS, BROKEN_CORPUS], root: "data",
      embed_model: "qwen3-embedding:0.6b", ingest_store: INGEST_STORE
    } });
    openContent();
    expect(await screen.findByText(/embed model mismatch|embed_model_mismatch/)).toBeInTheDocument();
    // The detail must explain it, or the operator cannot act.
    expect(await screen.findByText(/searching one latent space with another/)).toBeInTheDocument();
    // The card's own status must reflect that a SERVING corpus is down, not report "serving".
    expect(await screen.findByText(/a serving corpus is unavailable/)).toBeInTheDocument();

    // And the ROW's pip must not be green. Found by mutation: asserting only the text let a version that
    // painted every corpus green pass — the same defect the File servers panel had, one card over.
    const brokenRow = (await screen.findByText(/corpus-email/)).closest("li");
    expect(brokenRow).not.toBeNull();
    expect(brokenRow!.querySelector(".admin-status-pip")?.className).not.toContain("is-ok");
    const healthyRow = (await screen.findByText(/corpus-docs/)).closest("li");
    expect(healthyRow!.querySelector(".admin-status-pip")?.className).toContain("is-ok");
  });

  // An unavailable PRIMARY must not be rendered as though it were measured — it has no counts to show.
  it("suppresses the breakdown for a primary it could not open", async () => {
    stubGateway({ corpora: {
      ok: true, root: "data", embed_model: "qwen3-embedding:0.6b", ingest_store: INGEST_STORE,
      corpora: [{ ...SERVING_CORPUS, available: false, reason: "missing", detail: "no file at /repo/data/patronus_corpus.db" }]
    } });
    openContent();
    expect(await screen.findByText(/missing/)).toBeInTheDocument();
    expect(await screen.findByText(/no file at/)).toBeInTheDocument();
    expect(screen.queryByText("document.figure")).toBeNull();
    expect(screen.queryByRole("heading", { name: /What the primary holds, by source/ })).toBeNull();
  });

  // An empty registry and an unreadable one need different operator actions, so they must not share a message.
  // Separate tests rather than one with two renders: two mounted AdminSurfaces make every tab query ambiguous.
  it("reports an EMPTY registry as empty, and says why that is possible", async () => {
    stubGateway({ corpora: { ok: true, corpora: [], root: "data", embed_model: "m", ingest_store: INGEST_STORE } });
    openContent();
    const note = await screen.findByText(/No corpora registered/);
    expect(note.textContent).toMatch(/seeds itself from the configured snapshot paths/);
  });

  // The defect that put this card on screen: no error state means a spinner forever, so an operator reads
  // "still loading" where the truth is "this failed". The failure must terminate, and must not read as empty.
  it("reports an UNREADABLE registry as a read failure, not as empty or as loading", async () => {
    stubGateway({ corpora: { ok: false, error: "nope" }, corporaStatus: 502 });
    openContent();
    expect(await screen.findByText(/Couldn't read the corpus registry/)).toBeInTheDocument();
    expect(screen.queryByText(/No corpora registered/)).toBeNull();
    expect(screen.queryByText(/Probing corpora…/)).toBeNull();
  });
});

// Selects a cleaner tool by name. Tests used to rely on Document being the default tab, which broke the
// moment Upload was added in front of it — a test that depends on tab ORDER is testing the wrong thing.
function pickCleaner(name: string) {
  fireEvent.click(screen.getByRole("tab", { name }));
}

describe("Cleaners stage", () => {
  it("offers every cleaner the gateway actually has", async () => {
    stubGateway();
    openContent();
    expect(await screen.findByRole("heading", { name: "Cleaners" })).toBeInTheDocument();
    for (const name of ["Document", "Batch", "Salesforce case"]) {
      expect(screen.getByRole("tab", { name })).toBeInTheDocument();
    }
  });

  it("cleans one document through the parse endpoint", async () => {
    const fetchSpy = stubGateway();
    openContent();
    pickCleaner("Document");
    fireEvent.change(await screen.findByLabelText("Location"), { target: { value: "Mika/Documents/a.pdf" } });
    fireEvent.click(screen.getByRole("button", { name: /Run document cleaner/ }));
    expect(await screen.findByText(/Cleaned Mika\/Documents\/a\.pdf/)).toBeInTheDocument();
    const call = fetchSpy.mock.calls.find((c) => String(c[0]).includes("/cleaner/parse"));
    expect(call).toBeDefined();
    expect(JSON.parse(String((call![1] as RequestInit).body))).toEqual({ location: "Mika/Documents/a.pdf" });
  });

  it("cleans a directory through the batch endpoint", async () => {
    const fetchSpy = stubGateway();
    openContent();
    fireEvent.click(await screen.findByRole("tab", { name: "Batch" }));
    fireEvent.change(screen.getByLabelText("Directory"), { target: { value: "Mika/Documents" } });
    fireEvent.click(screen.getByRole("button", { name: /Run batch cleaner/ }));
    expect(await screen.findByText(/4 of 5 cleaned/)).toBeInTheDocument();
    expect(fetchSpy.mock.calls.some((c) => String(c[0]).includes("/cleaner/batch"))).toBe(true);
  });

  // The token is a credential. It must be masked, must be sent per request, and must not survive the request
  // that used it — the gateway does not store it either, and the panel must not become the place that does.
  it("sends a Salesforce token per request and does not keep it", async () => {
    const fetchSpy = stubGateway();
    openContent();
    fireEvent.click(await screen.findByRole("tab", { name: "Salesforce case" }));
    const token = screen.getByLabelText("Access token");
    expect(token).toHaveAttribute("type", "password");
    fireEvent.change(screen.getByLabelText("Instance URL"), { target: { value: "https://x.my.salesforce.com" } });
    fireEvent.change(token, { target: { value: "s3cret" } });
    fireEvent.click(screen.getByRole("button", { name: /Run salesforce case cleaner/ }));
    expect(await screen.findByText(/access read only/i)).toBeInTheDocument();
    const call = fetchSpy.mock.calls.find((c) => String(c[0]).includes("/cleaner/salesforce"));
    expect(JSON.parse(String((call![1] as RequestInit).body)).access_token).toBe("s3cret");
    expect((screen.getByLabelText("Access token") as HTMLInputElement).value).toBe("");
  });

  it("will not run until the required fields are there", async () => {
    stubGateway();
    openContent();
    // Upload is the default tab now, and it is disabled until a file is chosen.
    expect(await screen.findByRole("button", { name: /Upload to the source directory/ })).toBeDisabled();
    pickCleaner("Document");
    expect(screen.getByRole("button", { name: /Run document cleaner/ })).toBeDisabled();
    pickCleaner("Salesforce case");
    expect(screen.getByRole("button", { name: /Run salesforce case cleaner/ })).toBeDisabled();
    // A URL alone is not enough — the token is required too.
    fireEvent.change(screen.getByLabelText("Instance URL"), { target: { value: "https://x" } });
    expect(screen.getByRole("button", { name: /Run salesforce case cleaner/ })).toBeDisabled();
  });

  // The gateway explains its own refusals (a path outside the allowed roots, a bad directory). Replacing that
  // with a generic message would throw away the only actionable part.
  it("surfaces the gateway's own refusal text", async () => {
    stubGateway({ parseError: { status: 403, body: { ok: false, error: "Path is outside the allowed roots" } } });
    openContent();
    pickCleaner("Document");
    fireEvent.change(await screen.findByLabelText("Location"), { target: { value: "/etc/passwd" } });
    fireEvent.click(screen.getByRole("button", { name: /Run document cleaner/ }));
    expect(await screen.findByText("Path is outside the allowed roots")).toBeInTheDocument();
  });
});

// Uploading from the operator's own machine. Every other cleaner tool names a path the gateway already has,
// which left a document on a laptop with no way in short of scp or the PTY shell.
describe("Cleaner upload", () => {
  const choose = async (files: File[]) => {
    const input = (await screen.findByLabelText("Files from this machine")) as HTMLInputElement;
    Object.defineProperty(input, "files", { value: files, configurable: true });
    fireEvent.change(input);
    return input;
  };

  // lastModified is FIXED per name, mirroring a real picker: the browser reports the file's mtime from disk,
  // so picking the same file twice yields the same identity. Leaving it at Date.now() made two "identical"
  // files differ by a millisecond and the de-duplication untestable.
  const pdf = (name: string, size = 4) =>
    new File([new Uint8Array(size)], name, { type: "application/pdf", lastModified: 1_700_000_000_000 });

  it("is the default tool, and will not post until a file is chosen", async () => {
    stubGateway();
    openContent();
    const button = await screen.findByRole("button", { name: /Upload to the source directory/ });
    expect(button).toBeDisabled();
    expect(screen.getByText(/Choose at least one file/)).toBeInTheDocument();
    await choose([pdf("manual.pdf")]);
    expect(screen.getByRole("button", { name: /Upload to the source directory/ })).not.toBeDisabled();
  });

  // The picker filters on what the GATEWAY accepts. It used to restate AllowedExtensions in an accept
  // attribute, which is a second copy of "what may enter the corpus" and drifts the moment either side gains
  // a type — and a filter narrower than the gateway means the operator cannot even pick a legal file.
  it("filters the picker with the gateway's own extension list", async () => {
    stubGateway({ allowedExtensions: ["pdf", "rtf"] });
    openContent();
    const input = await screen.findByLabelText("Files from this machine");
    expect(input.getAttribute("accept")).toBe(".pdf,.rtf");
  });

  // An older gateway reports none. An unfiltered picker is the right degradation: the gateway still enforces,
  // whereas accept="" would offer the operator nothing at all.
  it("leaves the picker unfiltered when the gateway reports no list", async () => {
    stubGateway({ allowedExtensions: [] });
    openContent();
    const input = await screen.findByLabelText("Files from this machine");
    expect(input.hasAttribute("accept")).toBe(false);
  });

  it("posts the files as multipart and reports where they landed", async () => {
    const fetchSpy = stubGateway();
    openContent();
    await choose([pdf("manual.pdf"), pdf("spec.pdf")]);
    fireEvent.click(screen.getByRole("button", { name: /Upload to the source directory/ }));
    expect(await screen.findByText(/2 of 2 uploaded to \/repo\/Mika\/Documents/)).toBeInTheDocument();

    const call = fetchSpy.mock.calls.find((c) => String(c[0]).includes("/cleaner/upload"));
    expect(call).toBeDefined();
    const init = call![1] as RequestInit;
    expect(init.method).toBe("POST");
    // FormData, NOT a JSON body: the browser has to set its own multipart boundary.
    expect(init.body).toBeInstanceOf(FormData);
    expect((init.body as FormData).getAll("file")).toHaveLength(2);
    // And no Content-Type of our own, which would override the boundary and make the request unparseable.
    expect(init.headers).toBeUndefined();
  });

  // A 200 can carry refusals. One unsupported extension must not read as a failed upload, and two successes
  // must not read as a clean one.
  it("reports a partial batch per file, with the gateway's own reason", async () => {
    stubGateway({
      upload: {
        ok: true, destination: "/repo/Mika/Documents", saved: 1, refused: 1,
        files: [
          { name: "manual.pdf", saved: true, bytes: 4, path: "/repo/Mika/Documents/manual.pdf" },
          { name: "archive.zip", saved: false, bytes: 0, reason: "unsupported_type",
            detail: "\".zip\" is not a document type the cleaner reads" }
        ]
      }
    });
    openContent();
    await choose([pdf("manual.pdf"), pdf("archive.zip")]);
    fireEvent.click(screen.getByRole("button", { name: /Upload to the source directory/ }));

    expect(await screen.findByText(/1 of 2 uploaded/)).toBeInTheDocument();
    // The saved one names where it went — the operator's next step is to clean that path.
    expect(screen.getByText("/repo/Mika/Documents/manual.pdf")).toBeInTheDocument();
    // The refused one names why, and is not painted green.
    expect(screen.getByText(/is not a document type the cleaner reads/)).toBeInTheDocument();
    const refused = screen.getByText("archive.zip").closest("li");
    expect(refused!.querySelector(".admin-status-pip")?.className).not.toContain("is-ok");
    const saved = screen.getByText("manual.pdf").closest("li");
    expect(saved!.querySelector(".admin-status-pip")?.className).toContain("is-ok");
  });

  // The picker reports only a count, and a native file input REPLACES its whole selection on every pick — so
  // dropping one wrong file out of twenty meant choosing all twenty again, and gathering documents from two
  // directories was impossible.
  it("lists the selected files so each can be removed", async () => {
    stubGateway();
    openContent();
    await choose([pdf("manual.pdf"), pdf("spec.pdf"), pdf("notes.pdf")]);
    expect(screen.getByText(/3 files selected/)).toBeInTheDocument();
    for (const name of ["manual.pdf", "spec.pdf", "notes.pdf"]) {
      expect(screen.getByText(name)).toBeInTheDocument();
    }

    fireEvent.click(screen.getByRole("button", { name: "Remove spec.pdf from the upload" }));
    expect(screen.queryByText("spec.pdf")).toBeNull();
    expect(screen.getByText(/2 files selected/)).toBeInTheDocument();
    expect(screen.getByText("manual.pdf")).toBeInTheDocument();
  });

  // Two DISJOINT picks. The earlier version of this test picked [one] then [two, one], which a replacing
  // implementation also satisfies with two files — so it could not tell adding from replacing at all.
  it("picks additively, so documents can be gathered from two directories", async () => {
    stubGateway();
    openContent();
    await choose([pdf("one.pdf")]);
    await choose([pdf("two.pdf")]);
    expect(screen.getByText(/2 files selected/)).toBeInTheDocument();
    expect(screen.getByText("one.pdf")).toBeInTheDocument(); // would be gone if the pick replaced
    expect(screen.getByText("two.pdf")).toBeInTheDocument();
  });

  it("de-duplicates a file picked twice", async () => {
    stubGateway();
    openContent();
    await choose([pdf("one.pdf")]);
    await choose([pdf("one.pdf")]);
    expect(screen.getByText(/1 file selected/)).toBeInTheDocument();
    expect(screen.getAllByText("one.pdf")).toHaveLength(1);
  });

  it("clears the whole selection on request", async () => {
    stubGateway();
    openContent();
    await choose([pdf("a.pdf"), pdf("b.pdf")]);
    fireEvent.click(screen.getByRole("button", { name: "Clear all" }));
    expect(screen.queryByText(/files selected/)).toBeNull();
    expect(screen.getByRole("button", { name: /Upload to the source directory/ })).toBeDisabled();
  });

  // A removed file must not be sent. The native input still holds its own FileList, so the component clears it
  // and treats its own state as the only source of truth — otherwise "removed" files upload anyway.
  it("does not send a file that was removed", async () => {
    const fetchSpy = stubGateway();
    openContent();
    await choose([pdf("keep.pdf"), pdf("drop.pdf")]);
    fireEvent.click(screen.getByRole("button", { name: "Remove drop.pdf from the upload" }));
    fireEvent.click(screen.getByRole("button", { name: /Upload to the source directory/ }));
    await screen.findByText(/uploaded to/);
    const call = fetchSpy.mock.calls.find((c) => String(c[0]).includes("/cleaner/upload"));
    const sent = ((call![1] as RequestInit).body as FormData).getAll("file") as File[];
    expect(sent.map((file) => file.name)).toEqual(["keep.pdf"]);
  });

  // A refused file stays selected AND carries its reason on its own row. It used to appear twice — once as
  // still-selected and once in a second outcomes list — which is one fact printed twice.
  it("annotates a refused file in place rather than listing it twice", async () => {
    stubGateway({
      upload: {
        ok: true, destination: "/repo/Mika/Documents", saved: 1, refused: 1,
        files: [
          { name: "manual.pdf", saved: true, bytes: 4, path: "/repo/Mika/Documents/manual.pdf" },
          { name: "archive.zip", saved: false, bytes: 0, reason: "unsupported_type",
            detail: "not a document type the cleaner reads" }
        ]
      }
    });
    openContent();
    await choose([pdf("manual.pdf"), pdf("archive.zip")]);
    fireEvent.click(screen.getByRole("button", { name: /Upload to the source directory/ }));
    await screen.findByText(/1 of 2 uploaded/);

    // Exactly one mention of the refused file, on a row that still offers Remove and now carries the reason.
    expect(screen.getAllByText("archive.zip")).toHaveLength(1);
    const row = screen.getByText("archive.zip").closest("li")!;
    expect(row.textContent).toMatch(/unsupported_type/);
    expect(row.textContent).toMatch(/not a document type/);
    expect(within(row).getByRole("button", { name: /Remove archive\.zip/ })).toBeInTheDocument();
    // The saved one is gone from the selection and reported under where it landed.
    expect(screen.getAllByText("manual.pdf")).toHaveLength(1);
    expect(screen.getByText("/repo/Mika/Documents/manual.pdf")).toBeInTheDocument();
  });

  it("surfaces a whole-request refusal instead of a generic failure", async () => {
    stubGateway({
      uploadError: { status: 403, body: { ok: false, error: "\"/tmp\" is not a registered source location." } }
    });
    openContent();
    await choose([pdf("manual.pdf")]);
    fireEvent.click(screen.getByRole("button", { name: /Upload to the source directory/ }));
    expect(await screen.findByText(/is not a registered source location/)).toBeInTheDocument();
  });
});

// The Cleaners stage's Service status card is the ONLY place any cleaner fact appears. Deployment used to
// carry a second "Runtimes" card repeating the status, the reason, the vision model and the worker count, and
// holding the output probe that was nowhere else. That card is gone; these assertions are what stop its facts
// from going with it, and what stop a second copy from being added back.
describe("Cleaner service status (the only copy)", () => {
  it("reports the output directory probe, which only the deleted Runtimes card used to show", async () => {
    stubGateway({ outputWritable: false });
    openContent();
    const card = (await screen.findByRole("heading", { name: "Service status" })).closest("section")!;
    expect(within(card).getByText("NOT writable")).toBeInTheDocument();
    expect(within(card).queryByText("writable")).toBeNull();
  });

  it("prefers the gateway's MEASURED status over the elevation handoff, and shows its reason", async () => {
    stubGateway({ cleanerStatus: "DEGRADED", cleanerReason: "ollama did not answer within 2s" });
    openContent();
    const card = (await screen.findByRole("heading", { name: "Service status" })).closest("section")!;
    // "READY" is what openContent() hands in; the measurement says otherwise and must win.
    expect(within(card).getByText("degraded")).toBeInTheDocument();
    expect(within(card).getByText(/ollama did not answer within 2s/)).toBeInTheDocument();
    expect(card.querySelector(".admin-status-pip")?.className).not.toContain("is-ok");
  });

  // Ollama reachability belongs to Runtime, where Model roles reports it. Two tabs claiming it is how the
  // posture card and the locked-floor list ended up disagreeing in shape; one owner each.
  it("leaves Ollama reachability to Runtime rather than repeating it", async () => {
    stubGateway();
    openContent();
    await screen.findByRole("heading", { name: "Service status" });
    expect(screen.queryByText("reachable")).toBeNull();
    expect(screen.queryByText("unreachable")).toBeNull();
  });
});

// THE GUI IS READ-ONLY AND ACTIVE-ONLY. Standing a connector up is a dev-install job — base URL, host
// policy, credentials in the environment, usually a restart — so it belongs in the operator terminal, and the
// web plane reports rather than offers it. These tests pin both halves: what is hidden, and that nothing here
// can switch a source.
describe("Sources stage", () => {
  const providersCard = async () =>
    (await screen.findByRole("heading", { name: "Providers" })).closest("section")!;

  it("shows only the providers that are switched on", async () => {
    stubGateway();
    openContent();
    const providers = await providersCard();
    // salesforce is the one active row in the fixture.
    expect(await within(providers).findByText("salesforce")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "Tickets and cases" })).toBeInTheDocument();
    // Everything switched off is GONE — including the three with no connector, which used to render a
    // disabled Activate button, i.e. an affordance that led only to a refusal.
    for (const hidden of ["zendesk", "zammad", "glpi", "document", "outlook"]) {
      expect(within(providers).queryByText(hidden)).toBeNull();
    }
    // And a kind with nothing active does not leave an empty heading behind.
    expect(screen.queryByRole("heading", { name: "Correspondence" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Documents" })).toBeNull();
  });

  it("offers no way to switch a source from the web plane", async () => {
    const fetchSpy = stubGateway();
    openContent();
    const providers = await providersCard();
    expect(providers.querySelectorAll("button")).toHaveLength(0);
    expect(within(providers).queryByText(/Activate|Deactivate/)).toBeNull();
    // It says where the capability lives, so the absence reads as a decision rather than a missing feature.
    expect(within(providers).getByText(/operator terminal/)).toBeInTheDocument();
    expect(within(providers).getByText("make tui")).toBeInTheDocument();
    // Nothing on this page posts an activation.
    expect(fetchSpy.mock.calls.some((c) => String(c[0]).includes("/admin/sources/activate"))).toBe(false);
  });

  // MEASURED on the live gateway: source_activations held one row — salesforce, active=0 — while the corpus
  // held 6,256 chunks from three sources. "Active" is a declaration about the NEXT ingest, not a measurement
  // of the corpus, so an empty list must not claim the corpus is unfed.
  it("does not claim an empty corpus when no provider is switched on", async () => {
    stubGateway({ sources: { ok: true, sources: SOURCES.map((s) => ({ ...s, active: false })) } });
    openContent();
    const providers = await providersCard();
    expect(within(providers).getByText(/No provider is switched on/)).toBeInTheDocument();
    expect(within(providers).getByText(/does NOT mean the corpus is empty/)).toBeInTheDocument();
    expect(within(providers).getByText(/Corpus stage measures/)).toBeInTheDocument();
  });

  // The allow-list is compiled into the cleaner's host policy and does not shrink when a provider is switched
  // off, so narrowing this to the active rows would understate what the gateway can reach — the same defect
  // that had the posture card reporting the compiled default after remote locations widened it.
  it("keeps the reachable-host list covering every provider, not just the active ones", async () => {
    stubGateway();
    openContent();
    const hosts = (await screen.findByRole("heading", { name: /How these connectors hold credentials/ }))
      .closest("section")!;
    // zendesk is switched off and hidden above, but its host suffix is still reachable.
    expect(within(hosts).getByText(/zendesk\.com/)).toBeInTheDocument();
    expect(within(hosts).getByText(/salesforce\.com/)).toBeInTheDocument();
  });

  it("reports a registry it could not read rather than an empty one", async () => {
    stubGateway({ sources: { ok: false }, sourcesStatus: 502 });
    openContent();
    expect(await screen.findByText(/Couldn't read the source registry/)).toBeInTheDocument();
  });
});

describe("Storage stage", () => {
  it("lists every location the gateway reads or writes, grouped by what it is for", async () => {
    stubGateway();
    openContent();
    expect(await screen.findByRole("heading", { name: "Locations" })).toBeInTheDocument();
    // "Corpus files", not "Corpus": the pipeline's fourth stage is headed Corpus, and two headings reading
    // the same word on one page is the confusion this reorganisation exists to remove.
    for (const title of ["Read documents from", "Write cleaned files to", "Corpus files", "Gateway database"]) {
      expect(await screen.findByRole("heading", { name: title })).toBeInTheDocument();
    }
    expect(await screen.findByText("Mika/Documents")).toBeInTheDocument();
    expect(await screen.findByText("/Volumes/nas/docs")).toBeInTheDocument();
  });

  // THE POINT OF THE WHOLE FEATURE: the warning must be true for the location it is on. "Slows retrieval"
  // is the obvious sentence and it is false for the corpus here.
  it("warns per location, and does NOT claim the corpus slows retrieval", async () => {
    stubGateway();
    openContent();
    const corpus = (await screen.findByText("/Volumes/nas/corpus")).closest("li");
    expect(corpus!.textContent).toMatch(/slows STARTUP, not answers/);
    expect(corpus!.textContent).toMatch(/held in memory/);
    expect(corpus!.textContent).not.toMatch(/slows retrieval/i);

    // A source on a share warns about CLEANING, and says answering is unaffected.
    const share = (await screen.findByText("/Volumes/nas/docs")).closest("li");
    expect(share!.textContent).toMatch(/during a clean or an ingest/);
    expect(share!.textContent).toMatch(/Answering is unaffected/);
  });

  it("says which locations are on a network share, and does not warn about local ones", async () => {
    stubGateway();
    openContent();
    const share = (await screen.findByText("/Volumes/nas/docs")).closest("li");
    expect(share!.textContent).toMatch(/network share/);
    const local = (await screen.findByText("Mika/Documents")).closest("li");
    expect(local!.textContent).not.toMatch(/network share/);
    // A local location carries no consequence box — a caution on local disk is noise.
    expect(local!.textContent).not.toMatch(/slows/i);
  });

  // CARRIED OVER from the File servers panel, which Storage superseded. These properties were real and the
  // tab that held them was deleted as a duplicate — dropping its coverage with it would have quietly lost
  // the guarantee that an unreachable location is visibly unreachable.
  it("does not paint an unreachable location green, and says an unmounted share looks identical", async () => {
    stubGateway({ storage: { ok: true, note: STORAGE_NOTE, locations: [
      { ...LOCATIONS[0], id: "gone", path: "/Volumes/unplugged", resolved: "/Volumes/unplugged",
        exists: false, writable: false, reason: "missing",
        detail: "nothing at this path — a mount that is not mounted looks like this too", consequence: "" },
      { ...LOCATIONS[0], id: "ro", path: "/Volumes/readonly", resolved: "/Volumes/readonly",
        exists: true, writable: false, reason: "not_writable", detail: "cannot write here", consequence: "" }
    ] } });
    openContent();
    const missing = (await screen.findByText("/Volumes/unplugged")).closest("li");
    expect(missing!.querySelector(".admin-status-pip")?.className).not.toContain("is-ok");
    expect(missing!.textContent).toMatch(/not mounted looks like this too/);

    // Not-writable is a DIFFERENT failure from absent and must not look the same: one is a permissions
    // problem, the other is a disconnected share.
    const readOnly = (await screen.findByText("/Volumes/readonly")).closest("li");
    expect(readOnly!.querySelector(".admin-status-pip")?.className).not.toContain("is-ok");
    expect(readOnly!.querySelector(".admin-status-pip")?.className).not.toBe(
      missing!.querySelector(".admin-status-pip")?.className
    );
  });

  it("shows the resolved path, because a relative location depends on the working directory", async () => {
    stubGateway();
    openContent();
    expect(await screen.findByText("/repo/Mika/Documents")).toBeInTheDocument();
  });

  it("offers removal only for locations that are rows", async () => {
    stubGateway();
    openContent();
    const source = (await screen.findByText("Mika/Documents")).closest("li");
    expect(source!.querySelector("button")).not.toBeNull();
    // The corpus and the gateway database come from the deployment: offering a remove would do nothing.
    const corpus = (await screen.findByText("/Volumes/nas/corpus")).closest("li");
    expect(corpus!.querySelector("button")).toBeNull();
    const db = (await screen.findByText("data/patronus-gateway.sqlite3")).closest("li");
    expect(db!.querySelector("button")).toBeNull();
  });

  it("adds a location and posts what was asked", async () => {
    const fetchSpy = stubGateway();
    openContent();
    fireEvent.change(await screen.findByLabelText("Path"), { target: { value: "/Volumes/other/docs" } });
    fireEvent.click(screen.getByRole("button", { name: "Add location" }));
    await screen.findByRole("heading", { name: "Locations" });
    const call = fetchSpy.mock.calls.find((c) => String(c[0]).includes("/admin/storage/add"));
    expect(call).toBeDefined();
    expect(JSON.parse(String((call![1] as RequestInit).body))).toMatchObject({ kind: "source", path: "/Volumes/other/docs" });
  });

  it("surfaces the gateway's refusal rather than a generic failure", async () => {
    stubGateway({ addError: { status: 400, body: { ok: false, error: "That path is a file, not a directory." } } });
    openContent();
    fireEvent.change(await screen.findByLabelText("Path"), { target: { value: "/etc/hosts" } });
    fireEvent.click(screen.getByRole("button", { name: "Add location" }));
    expect(await screen.findByText("That path is a file, not a directory.")).toBeInTheDocument();
  });

  // The field is free text and an operator could reasonably type an S3 URL into it.
  it("says what 'somewhere else' can and cannot mean", async () => {
    stubGateway();
    openContent();
    const note = await screen.findByText(/mounted network share/);
    expect(note.textContent).toMatch(/no object-storage client/);
    expect(note.textContent).toMatch(/SQLite/);
  });

  it("will not add an empty path", async () => {
    stubGateway();
    openContent();
    expect(await screen.findByRole("button", { name: "Add location" })).toBeDisabled();
  });
});

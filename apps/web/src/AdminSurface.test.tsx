import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import { AdminSurface } from "./AdminSurface"; // AdminShell (the PTY terminal) is stubbed globally in test/setup.ts

describe("AdminSurface", () => {
  // Sections fetch on mount; stub fetch so these structural tests don't depend on a live worker.
  beforeEach(() => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("no worker"))));
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("opens on Content, drawn as the ingestion pipeline", () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    expect(screen.getByText("Operator")).toBeInTheDocument();
    // Four stages of ONE flow, in pipeline order, on one page — where there used to be five tabs. The stage
    // headings are what let the cards inside them stop repeating their own section's name.
    for (const stage of ["Sources", "Cleaners", "Storage", "Corpus"]) {
      expect(screen.getByRole("heading", { name: stage, level: 3 })).toBeInTheDocument();
    }
    // The section's tab says a noun; the page says the question it answers.
    expect(screen.getByText("What goes in, and where does it live?")).toBeInTheDocument();
    // And the cleaners the gateway has always had are on the Cleaners stage.
    expect(screen.getByRole("heading", { name: "Run a cleaner" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Re-ingest described figures/ })).toBeInTheDocument();
  });

  // The rail is DATA (CONTENT_STAGES) and the bands are JSX, so the two can drift: dropping a stage from the
  // rail left every test green while the band it points at was still on the page, and vice versa. This pins
  // the join — the rail must name exactly the bands that exist, in order.
  it("keeps the pipeline rail and the stage bands in step", () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    const rail = screen.getByRole("navigation", { name: "Content pipeline stages" });
    const steps = within(rail)
      .getAllByRole("button")
      .map((button) => button.querySelector(".admin-pipeline-name")?.textContent);
    const bands = Array.from(document.querySelectorAll(".admin-stage-title")).map((h) => h.textContent);
    expect(steps).toEqual(bands);
    expect(bands).toEqual(["Sources", "Cleaners", "Storage", "Corpus"]);
  });

  // The group row (System / Service) is gone: four sections do not need grouping, and the `Operator > Service >`
  // prefix was the specific thing that read as bureaucracy. Pinned so it cannot creep back.
  it("navigates with one flat level of tabs and no group switch", () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    // Scoped to the nav's tablist: the Cleaners card's tool picker is a tablist too, and an unscoped query
    // would be asserting over both.
    const nav = screen.getByRole("tablist", { name: "Admin sections" });
    const tabs = within(nav).getAllByRole("tab").map((tab) => tab.textContent);
    expect(tabs).toEqual(["Content", "Runtime", "Deployment", "Access"]);
    for (const group of ["System", "Service"]) {
      expect(screen.queryByRole("button", { name: group })).toBeNull();
    }
  });

  it("keeps a persistent console across navigation", async () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);

    // The operator console panel is always present — it persists across navigation.
    expect(screen.getByText("Operator console")).toBeInTheDocument();

    // Deployment carries the security posture AND the settings — they were two tabs reading one payload
    // until they were merged (Docs/design/ux/admin-plane-information-architecture.md §1.1), and it is now
    // one click away rather than two.
    fireEvent.click(screen.getByRole("tab", { name: "Deployment" }));
    // With the gateway unreachable it must claim NOTHING. The original assertion looked for the literal
    // "Zero — local only" and passed precisely because that string was hardcoded, so it kept passing while
    // the posture shown had no connection to the running configuration.
    //
    // Since Monitoring merged into Deployment the unreachable case reports a FAILURE rather than sitting on
    // "Reading posture…" forever — a spinner that never resolves is indistinguishable from a slow load, and
    // tells an operator to wait for something that is not coming.
    expect(await screen.findByText(/Could not read the settings/i)).toBeInTheDocument();
    for (const claim of [/loopback/i, /strict/i, /Zero/i]) {
      expect(screen.queryByText(claim)).toBeNull();
    }
    expect(screen.getByText("Operator console")).toBeInTheDocument(); // still there

    // Access is its own tab. The card heading is h3; a visually-hidden h2 also names the section (for the AT
    // outline), so disambiguate by level.
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    expect(screen.getByRole("heading", { name: "Roles & permissions", level: 3 })).toBeInTheDocument();
    // With the gateway unreachable the section says it could not read the catalog. It used to claim the
    // backend did not EXIST — which had been false for as long as the roles routes had been shipping.
    expect(await screen.findByText(/Could not read the role catalog/i)).toBeInTheDocument();
  });

  // Stubs fetch per URL so a section can be rendered against a known payload.
  // The directory card reads /api/v1/auth/session to learn who is acting, so every stub answers it.
  // Routed by exact prefix like the rest, and deliberately returning a DIFFERENT user than any row:
  // the reset hint must read as a handover unless the operator is resetting their own account.
  const sessionRoute = {
    "/api/v1/auth/session": {
      ok: true,
      authenticated: true,
      claimed: true,
      user: { id: "usr_operatoroperatoroperatoroper", email: "op@example.test", display_name: "Op", role: "Admin" }
    }
  };

  const stubFetch = (routes: Record<string, unknown>) => {
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = String(input);
        const match = Object.keys(routes).find((route) => url.startsWith(route));
        if (!match) {
          return Promise.reject(new Error("unrouted: " + url));
        }
        return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(routes[match]) });
      })
    );
  };

  // Verbatim from pkg/config/instance.go. They are CATEGORIES shared by many rows, which is the whole reason
  // the surface may print them once per group.
  const FLOOR_REASON = "security floor — changing it at runtime could widen the trust boundary";
  const BOOT_REASON = "set at boot — restart to change";

  const settingsPage = (overrides: Record<string, unknown> = {}) => ({
    ok: true,
    settings: [
      {
        key: "retrieval.hier_text_k",
        label: "reranked text chunks fed to generation",
        state: "available",
        value: "6",
        running_value: "8",
        source: "admin",
        restart_required: true
      }
    ],
    // A realistic locked list, because the two defects this card had were both ABOUT the list's size: four
    // rows restating facts the posture card above already showed, and the same lock reason printed on every
    // row. A one-row fixture cannot see either. Mirrors pkg/config.LockedSettings.
    locked: [
      { key: "audience", label: "Answer audience", env_var: "PATRONUS_AUDIENCE", value: "internal",
        secret: false, reason: FLOOR_REASON, note: "it gates contact-PII redaction and fails closed" },
      { key: "network_zone", label: "Network zone", env_var: "PATRONUS_NETWORK_ZONE", value: "trusted",
        secret: false, reason: FLOOR_REASON },
      { key: "bind_address", label: "Bind address", env_var: "PATRONUS_BIND_ADDRESS", value: "0.0.0.0:8000",
        secret: false, reason: FLOOR_REASON },
      { key: "admin_trusted_cidrs", label: "Admin trusted CIDRs", env_var: "PATRONUS_ADMIN_TRUSTED_CIDRS",
        value: "192.168.1.0/24", secret: false, reason: FLOOR_REASON },
      { key: "admin_passcode", label: "Admin passcode", env_var: "PATRONUS_ADMIN_PASSCODE",
        value: "configured", secret: true, reason: FLOOR_REASON },
      { key: "worker_auth_token", label: "Worker auth token", env_var: "PATRONUS_WORKER_AUTH_TOKEN",
        value: "not configured", secret: true, reason: FLOOR_REASON },
      { key: "sqlite_path", label: "Gateway database", env_var: "PATRONUS_SQLITE_PATH",
        value: "data/patronus-gateway.sqlite3", secret: false, reason: FLOOR_REASON,
        note: "it holds these very settings" },
      { key: "answer_model", label: "Answer model", env_var: "PATRONUS_OLLAMA_CHAT_MODEL",
        value: "ornith:latest", secret: false, reason: BOOT_REASON },
      { key: "embed_model", label: "Embedding model", env_var: "PATRONUS_GO_RAG_EMBED_MODEL",
        value: "qwen3-embedding:0.6b", secret: false, reason: BOOT_REASON,
        note: "it must match the corpus's own stamp" }
    ],
    posture: {
      network_zone: "trusted",
      bind_address: "0.0.0.0:8000",
      admin_reach: "loopback + 192.168.1.0/24",
      audience: "internal",
      contact_pii_redacted: false,
      answer_path_egress: "none — inference is local",
      source_fetch_hosts: ["salesforce.com", "sharepoint.com"],
      ...overrides
    }
  });

  // The posture must come FROM the gateway. A widened deployment has to read as widened — the hardcoded
  // strings this replaced said "Strict (loopback)" and "Zero — local only" no matter what.
  it("renders the security posture reported by the gateway, not a fixed claim", async () => {
    stubFetch({ "/api/v1/admin/settings": settingsPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Deployment" }));

    expect(await screen.findByText("trusted")).toBeInTheDocument();
    expect(screen.getByText("0.0.0.0:8000")).toBeInTheDocument();
    expect(screen.getByText("loopback + 192.168.1.0/24")).toBeInTheDocument();
    // An internal audience SHOWS contact PII; the surface must not claim redaction.
    expect(screen.getByText(/SHOWN \(audience: internal\)/)).toBeInTheDocument();
    expect(screen.queryByText(/Strict \(loopback\)/)).not.toBeInTheDocument();
  });

  // Open Deployment and wait for the posture card, so every locked-floor assertion below runs against a
  // fully-loaded page rather than racing the fetch.
  const openDeployment = async () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Deployment" }));
    return screen.findByRole("heading", { name: "Security posture", level: 3 });
  };

  // The report: "Locked deployment has no structure whatsoever, information inside it is already present in
  // other parts of the page." Four of the fourteen rows restated facts the Security posture card on the SAME
  // page already showed. The card is the better home — it shows the value and what it means — so it names the
  // env var and the list drops the key.
  it("prints a deployment floor once on the page, not once per card", async () => {
    stubFetch({ "/api/v1/admin/settings": settingsPage() });
    await openDeployment();

    for (const envVar of [
      "PATRONUS_NETWORK_ZONE",
      "PATRONUS_BIND_ADDRESS",
      "PATRONUS_AUDIENCE",
      "PATRONUS_ADMIN_TRUSTED_CIDRS"
    ]) {
      expect(screen.getAllByText(envVar)).toHaveLength(1);
    }
    // The posture card is where that single copy lives, and it still reports the measured value.
    expect(screen.getAllByText("trusted")).toHaveLength(1);
    // Floors the posture card does NOT cover are untouched — de-duplication must not become omission.
    expect(screen.getByText("PATRONUS_SQLITE_PATH")).toBeInTheDocument();
    expect(screen.getByText("PATRONUS_OLLAMA_CHAT_MODEL")).toBeInTheDocument();
  });

  // The other half of the report. Every row carried the same sentence, so the card read as one wall of
  // near-identical paragraphs and the part that actually differed per row was the part that got truncated.
  it("states each lock reason once per group and shows only what differs per row", async () => {
    stubFetch({ "/api/v1/admin/settings": settingsPage() });
    await openDeployment();

    // Five security-floor rows survive de-duplication and two boot-time rows — one sentence each, not seven.
    expect(screen.getAllByText(FLOOR_REASON)).toHaveLength(1);
    expect(screen.getAllByText(BOOT_REASON)).toHaveLength(1);
    // What varies is the note, and it is what the row shows.
    expect(screen.getByText("it holds these very settings")).toBeInTheDocument();
    expect(screen.getByText("it must match the corpus's own stamp")).toBeInTheDocument();
    // A row with nothing specific to say says nothing, rather than repeating its group's sentence.
    expect(screen.getByText("Worker auth token")).toBeInTheDocument();
    expect(screen.getByText("not configured")).toBeInTheDocument();
  });

  // De-duplication is conditional on the card that absorbed the fact having rendered. Dropping four security
  // floors because another card "has them" while that card shows a loading line reads as "these floors do not
  // exist" — the precise opposite of what a locked-floor list is for.
  it("keeps the network floors listed when the posture could not be read", async () => {
    stubFetch({ "/api/v1/admin/settings": { ...settingsPage(), posture: undefined } });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Deployment" }));

    expect(await screen.findByText("PATRONUS_NETWORK_ZONE")).toBeInTheDocument();
    expect(screen.getByText("PATRONUS_AUDIENCE")).toBeInTheDocument();
    expect(screen.getByText("PATRONUS_BIND_ADDRESS")).toBeInTheDocument();
    expect(screen.getByText("PATRONUS_ADMIN_TRUSTED_CIDRS")).toBeInTheDocument();
  });

  it("shows what is saved, what is running, and that a restart is needed", async () => {
    stubFetch({ "/api/v1/admin/settings": settingsPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Deployment" }));

    expect(await screen.findByRole("heading", { name: "Operator settings", level: 3 })).toBeInTheDocument();
    // Saved and running are reported separately, because saving does not reconfigure a live gateway.
    expect(screen.getByText(/restart the gateway to apply it/i)).toBeInTheDocument();
    // A secret is shown as presence only, never echoed.
    expect(screen.getByText("configured")).toBeInTheDocument();
    expect(screen.getByText("PATRONUS_ADMIN_PASSCODE")).toBeInTheDocument();
  });

  const modelsPage = (overrides: Record<string, unknown> = {}) => ({
    ok: true,
    ollama_reachable: true,
    ollama_endpoint: "http://127.0.0.1:11434",
    roles: [
      {
        role: "embedder",
        model: "qwen3-embedding:0.6b",
        configured: true,
        installed: true,
        loaded: true,
        on_disk_bytes: 640_000_000,
        reported_bytes: 5_780_000_000,
        context_length: 32768,
        expires_in_seconds: 59
      },
      {
        role: "jailbreak_classifier",
        model: "",
        configured: false,
        installed: false,
        loaded: false,
        on_disk_bytes: 0,
        reported_bytes: 0,
        note: "opt-in and off — the reflex screens threats instead"
      }
    ],
    resident: [
      { model: "someone-elses:70b", reported_bytes: 40_000_000_000, vram_bytes: 0, used_by_patronus: false },
      { model: "qwen3-embedding:0.6b", reported_bytes: 5_780_000_000, vram_bytes: 5_780_000_000, used_by_patronus: true }
    ],
    memory: {
      models_reported_bytes: 45_780_000_000,
      gateway_heap_bytes: 240_000_000,
      gateway_sys_bytes: 400_000_000,
      host_total_bytes: 68_720_000_000,
      host_total_known: true,
      share_percent: 66.6,
      note: "model figures are OLLAMA'S OWN ACCOUNTING, not process RSS",
      ...overrides
    }
  });

  const openModels = async () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Runtime" }));
    return screen.findByRole("heading", { name: "Model roles", level: 3 });
  };

  // The number that makes this page worth having: a 0.64 GB model holding 5.78 GB. Showing one without
  // the other would hide the KV-cache cost entirely.
  it("shows on-disk size next to what the model actually holds", async () => {
    stubFetch({ "/api/v1/admin/models": modelsPage() });
    await openModels();
    expect(screen.getByText(/0\.64 GB on disk · 5\.78 GB held/)).toBeInTheDocument();
    // Locale-agnostic: toLocaleString's thousands separator differs by environment, and this repo has
    // already been bitten by that once (see the corpus-count assertions).
    expect(screen.getByText(/ctx\s*32\D?768/)).toBeInTheDocument();
  });

  // The provenance must be ON THE PAGE, not just in the API. These figures are Ollama's accounting, which
  // measured ~27% above real process RSS — presented bare they would be read as RAM usage.
  it("states that the model figures are Ollama's accounting, not measured RSS", async () => {
    stubFetch({ "/api/v1/admin/models": modelsPage() });
    await openModels();
    expect(screen.getByText(/OLLAMA'S OWN ACCOUNTING, not process RSS/)).toBeInTheDocument();
    // The gateway's own memory IS measured, and is labelled differently on purpose.
    expect(screen.getByText("Gateway — measured")).toBeInTheDocument();
    expect(screen.getByText("Models — as Ollama accounts for it")).toBeInTheDocument();
  });

  // A model another process loaded competes for the same RAM; attributing it to Patronus — or hiding it —
  // would misread the pressure.
  it("marks resident models that Patronus did not load", async () => {
    stubFetch({ "/api/v1/admin/models": modelsPage() });
    await openModels();
    expect(screen.getByText("someone-elses:70b")).toBeInTheDocument();
    expect(screen.getByText("another process")).toBeInTheDocument();
  });

  // Switched off must not read as broken.
  it("distinguishes a deliberately unconfigured role from a missing model", async () => {
    stubFetch({ "/api/v1/admin/models": modelsPage() });
    await openModels();
    expect(screen.getByText("not configured")).toBeInTheDocument();
    expect(screen.getByText(/opt-in and off/)).toBeInTheDocument();
  });

  // An unknown host total must not produce a share percentage, and must say so rather than show a zero.
  it("admits an unknown host total instead of implying one", async () => {
    stubFetch({
      "/api/v1/admin/models": modelsPage({
        host_total_bytes: 0,
        host_total_known: false,
        share_percent: 0
      })
    });
    await openModels();
    expect(screen.getByText("unknown on this platform")).toBeInTheDocument();
    expect(screen.queryByText(/% of this machine/)).not.toBeInTheDocument();
  });

  // The button used to claim it rebuilt retrieval, implying the gateway would answer from the new data.
  // It does not: chat is served by an exported SQLite snapshot that this never touches. Asserting the
  // NEGATIVE keeps the claim from creeping back in a reworded form.
  it("does not claim the re-ingest refreshes what the gateway answers from", () => {
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    // Matched on a contiguous text node: the sentence is split by <strong>not</strong>, and a regex
    // spanning the break finds no single element.
    expect(screen.getByText(/change what the gateway answers from/i)).toBeInTheDocument();
    expect(screen.getByText(/make snapshot-refresh/)).toBeInTheDocument();
    expect(screen.queryByText(/Rebuilds retrieval/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/become searchable/i)).not.toBeInTheDocument();
  });

  const rolesPage = () => ({
    ok: true,
    roles: [
      { name: "Admin", permissions: ["admin.access", "roles.manage", "corpus.manage"], builtin: true },
      { name: "Field Tech", permissions: ["chat.use"], builtin: false }
    ],
    permissions: ["admin.access", "roles.manage", "corpus.manage", "chat.use", "settings.manage", "settings.instance"]
  });

  // The backend and all four routes had worked the whole time behind a stub claiming otherwise.
  it("renders the real role catalog with built-ins read-only", async () => {
    stubFetch({ "/api/v1/admin/roles": rolesPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    expect(await screen.findByText("Field Tech")).toBeInTheDocument();
    expect(screen.getByText("built-in")).toBeInTheDocument();

    // A built-in's permissions are shown but not editable — the gateway re-asserts them on every boot,
    // so offering an edit would be offering something the API refuses.
    const adminAccess = screen.getAllByRole("checkbox", { name: /Reach the Admin surface/ });
    expect(adminAccess[0]).toBeDisabled();
    // The custom role's are editable.
    const chatUse = screen.getAllByRole("checkbox", { name: /Use the chat surface/ });
    expect(chatUse[chatUse.length - 1]).not.toBeDisabled();

    // Deleting the role that grants your own access must not be offered for built-ins.
    expect(screen.getAllByRole("button", { name: "Delete role" })).toHaveLength(1);
  });

  // settings.manage and settings.instance are nearly identically named and scoped very differently; the
  // matrix has to say which is which or it cannot be used safely.
  it("labels the two settings permissions distinguishably", async () => {
    stubFetch({ "/api/v1/admin/roles": rolesPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    expect(await screen.findAllByText(/Change their OWN profile and preferences/)).not.toHaveLength(0);
    expect(screen.getAllByText(/Change instance-wide gateway settings/)).not.toHaveLength(0);
  });

  // The one honest deferral: roles are real and enforced, but nothing maps a person to one yet.
  const usersPage = () => ({
    ok: true,
    users: [
      {
        id: "usr_0123456789abcdef0123456789abcdef",
        email: "ada@example.test",
        display_name: "Ada",
        // The gateway sends `username` ALWAYS — `json:"username"` with no omitempty — so an account
        // without one arrives as "". The fixture left the key out, which made it the one shape the real
        // API cannot produce, and an input whose value went undefined would have passed here.
        username: "",
        role: "Admin",
        status: "active",
        created_at: "2026-10-01T09:00:00Z",
        last_login_at: "2026-10-04T18:30:00Z",
        signed_in_sessions: 2
      },
      {
        id: "usr_fedcba9876543210fedcba9876543210",
        email: "grace@example.test",
        display_name: "Grace",
        username: "grace",
        role: "Field Tech",
        status: "suspended",
        created_at: "2026-10-02T09:00:00Z",
        signed_in_sessions: 0
      }
    ]
  });

  // THE REPORTED DEFECT: an administrator looking for where to add a username read this field as
  // read-only and concluded the product could not set one. The field was always editable; its
  // placeholder said "email only", which describes the ACCOUNT but parses as a rule about the FIELD.
  //
  // Asserted as behaviour, not as copy: the box is enabled, typing into it makes the row dirty, and
  // saving PATCHes the username. A placeholder assertion alone would re-pin the wording and prove
  // nothing about whether the field works.
  it("lets an account with no username be given one from the directory row", async () => {
    const bodies: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.startsWith("/api/v1/auth/session")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(sessionRoute["/api/v1/auth/session"]) });
        }
        if (url.startsWith("/api/v1/admin/roles")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(rolesPage()) });
        }
        if (url.includes("/update")) {
          bodies.push(JSON.parse(String(init?.body)));
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true }) });
        }
        if (url.startsWith("/api/v1/admin/users")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(usersPage()) });
        }
        return Promise.reject(new Error("unrouted: " + url));
      })
    );
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    const table = await screen.findByRole("region", { name: "User directory" });

    const field = within(table).getByLabelText("Username for ada@example.test") as HTMLInputElement;
    expect(field).toBeEnabled();        // the whole misunderstanding: it never was disabled
    expect(field).not.toHaveAttribute("readonly");
    expect(field.value).toBe("");       // no username yet — the empty cell IS "signs in by email"
    // And the placeholder must not read as a restriction on what the box accepts.
    expect(field.placeholder).not.toMatch(/email only/i);

    // Save is dead until something changes, then the typed username is what goes out.
    expect(within(table).getByRole("button", { name: "Save changes to ada@example.test" })).toBeDisabled();
    fireEvent.change(field, { target: { value: "aceleste" } });
    const save = within(table).getByRole("button", { name: "Save changes to ada@example.test" });
    expect(save).toBeEnabled();
    fireEvent.click(save);

    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toMatchObject({ username: "aceleste", display_name: "Ada", role: "Admin", status: "active" });
  });

  // An account that HAS one shows it, rather than showing the same empty invitation to everybody.
  it("shows an existing username in the directory row", async () => {
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": usersPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    const table = await screen.findByRole("region", { name: "User directory" });
    expect((within(table).getByLabelText("Username for grace@example.test") as HTMLInputElement).value).toBe("grace");
  });

  // THIS TEST REPLACES ONE THAT PINNED THE OPPOSITE. The Access section used to carry a card saying
  // "there is no user directory yet", and a test asserting that sentence was on screen — which was
  // correct and honest while it was true. The directory exists now, so the card and its test are both
  // gone rather than reworded: leaving a statement that the thing below it does not exist would be an
  // overclaim in reverse, and the no-overclaiming rule cuts both ways.
  it("renders the user directory, with the role and status of each person as controls", async () => {
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": usersPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    // AWAIT THE TABLE, NOT THE HEADING. The card renders <h3>People</h3> in its loading state as well
    // as its loaded one, so awaiting the heading resolves while `users` is still null and every
    // assertion below it fails — intermittently, depending on how fast the stub settled. Measured: it
    // passed in isolation and failed in the full suite.
    const table = await screen.findByRole("region", { name: "User directory" });
    expect(screen.getByRole("heading", { name: "People", level: 3 })).toBeInTheDocument();
    // The old placeholder's sentence must be gone, not merely unasserted.
    expect(screen.queryByText(/there is no user directory yet/i)).not.toBeInTheDocument();
    expect(within(table).getByRole("rowheader", { name: /ada@example.test/ })).toBeInTheDocument();

    // Role and status are controls rather than values, which is the point of a directory: the operator
    // changes them here. The CURRENT role must be selected even though it is a custom one.
    expect((within(table).getByLabelText("Role for grace@example.test") as HTMLSelectElement).value).toBe("Field Tech");
    expect((within(table).getByLabelText("Status for grace@example.test") as HTMLSelectElement).value).toBe("suspended");

    // The role options come from the live catalog, so a renamed role cannot leave a stale list behind.
    const options = Array.from(
      (within(table).getByLabelText("Role for ada@example.test") as HTMLSelectElement).options
    ).map((option) => option.value);
    expect(options).toEqual(["Admin", "Field Tech"]);
  });

  // Replacing words with glyphs is only acceptable if the names survive. This asserts the contract
  // directly, because a missing aria-label on an icon button is invisible in a screenshot and silent
  // in every other test here — the control simply becomes unreachable to anyone not using a mouse.
  it("gives every icon-only row action an accessible name that identifies the person", async () => {
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": usersPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    const table = await screen.findByRole("region", { name: "User directory" });

    for (const email of ["ada@example.test", "grace@example.test"]) {
      expect(within(table).getByRole("button", { name: `Save changes to ${email}` })).toBeInTheDocument();
      expect(within(table).getByRole("button", { name: `Set a new password for ${email}` })).toBeInTheDocument();
      expect(within(table).getByRole("button", { name: `Delete ${email}` })).toBeInTheDocument();
    }
    // And no action is left as a bare glyph with no name at all.
    for (const button of within(table).getAllByRole("button")) {
      expect(button).toHaveAccessibleName();
    }
  });

  // A handover that has not landed yet. It is the only way an operator can tell "I gave them a
  // password" from "they have made it their own", which is what decides whether to chase somebody.
  it("marks an account still holding a password an administrator chose", async () => {
    const withTemporary = () => ({
      ok: true,
      users: [
        { ...usersPage().users[0], temporary_password: false },
        { ...usersPage().users[1], temporary_password: true }
      ]
    });
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": withTemporary() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    const rows = within(await screen.findByRole("region", { name: "User directory" })).getAllByRole("row");
    expect(within(rows[2]).getByText("temporary password")).toBeInTheDocument();
    expect(within(rows[1]).queryByText("temporary password")).not.toBeInTheDocument();
  });

  // Resetting somebody else's password is a handover; the hint has to say so, because the consequence
  // (they are signed out everywhere and will be asked to choose a new one) is not guessable.
  it("warns that a reset for somebody else is a handover, and can be shown as text", async () => {
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": usersPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    const table = await screen.findByRole("region", { name: "User directory" });

    fireEvent.click(within(table).getByRole("button", { name: "Set a new password for grace@example.test" }));
    const field = await within(table).findByLabelText("New password for grace@example.test");
    expect(field).toHaveAccessibleDescription(/asked to replace it the first time they sign in/);
    // And it can be read back, which is the point of typing a password you then have to tell someone.
    expect(within(table).getByRole("button", { name: "Show password" })).toBeInTheDocument();
  });

  // Save is disabled until something actually changed. Without this the button invites a write that
  // would do nothing, and every click would cost a round-trip and a reload of the table.
  it("only enables Save once a row has been edited", async () => {
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": usersPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    const table = await screen.findByRole("region", { name: "User directory" });
    const rows = within(table).getAllByRole("row");
    // rows[0] is the header; rows[1] is Ada.
    const adaSave = within(rows[1]).getByRole("button", { name: "Save changes to ada@example.test" });
    expect(adaSave).toBeDisabled();

    fireEvent.change(within(table).getByLabelText("Role for ada@example.test"), {
      target: { value: "Field Tech" }
    });
    expect(adaSave).toBeEnabled();
  });

  // Deleting takes two clicks. A native confirm() cannot be styled, cannot be asserted, and is blocked
  // outright in some embedding contexts — so the arming state is the control, and it is testable.
  it("arms a delete before committing it", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = String(input);
        calls.push(url);
        if (url.startsWith("/api/v1/auth/session")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(sessionRoute["/api/v1/auth/session"]) });
        }
        if (url.startsWith("/api/v1/admin/roles")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(rolesPage()) });
        }
        if (url.startsWith("/api/v1/admin/users/")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true }) });
        }
        if (url.startsWith("/api/v1/admin/users")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(usersPage()) });
        }
        return Promise.reject(new Error("unrouted: " + url));
      })
    );
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    const rows = within(await screen.findByRole("region", { name: "User directory" })).getAllByRole("row");
    const grace = rows[2];
    fireEvent.click(within(grace).getByRole("button", { name: "Delete grace@example.test" }));

    // Armed, and nothing sent. The ACCESSIBLE NAME changes, not just a colour — an icon-only control
    // whose only armed signal was a tint would be invisible to anyone who cannot see it.
    expect(
      within(grace).getByRole("button", { name: "Confirm deleting grace@example.test" })
    ).toBeInTheDocument();
    expect(calls.some((url) => url.includes("/delete"))).toBe(false);

    fireEvent.click(within(grace).getByRole("button", { name: "Confirm deleting grace@example.test" }));
    expect(calls.some((url) => url.includes("/delete"))).toBe(true);
  });

  // REGRESSION — the autofill path, in the sibling forms. Same cause as the one reported on the setup
  // screen: a password manager writes to a "new password" field without firing React's onChange, so a
  // button gated on that state goes dead while the field visibly holds a password.
  it("creates an account from a password only autofill ever touched", async () => {
    const bodies: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.startsWith("/api/v1/auth/session")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(sessionRoute["/api/v1/auth/session"]) });
        }
        if (url.startsWith("/api/v1/admin/roles")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(rolesPage()) });
        }
        if (url.startsWith("/api/v1/admin/users/create")) {
          bodies.push(JSON.parse(String(init?.body)));
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true }) });
        }
        if (url.startsWith("/api/v1/admin/users")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(usersPage()) });
        }
        return Promise.reject(new Error("unrouted: " + url));
      })
    );
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    await screen.findByRole("region", { name: "User directory" });

    const create = screen.getByRole("button", { name: "Create account" });
    expect(create).toBeEnabled(); // never dead for "incompleteness"

    const PW = "CorrectHorseBatte"; // 17 characters
    (screen.getByLabelText("Name") as HTMLInputElement).value = "Grace Hopper";
    (screen.getByLabelText("Email") as HTMLInputElement).value = "grace@example.test";
    (screen.getByLabelText("Password") as HTMLInputElement).value = PW;
    fireEvent.click(create);

    expect(bodies).toEqual([
      {
        email: "grace@example.test",
        username: "",
        display_name: "Grace Hopper",
        role: "Admin",
        password: PW
      }
    ]);
  });

  it("names the number of characters it measured when a new account's password is short", async () => {
    stubFetch({ ...sessionRoute, "/api/v1/admin/roles": rolesPage(), "/api/v1/admin/users": usersPage() });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));
    await screen.findByRole("region", { name: "User directory" });

    (screen.getByLabelText("Name") as HTMLInputElement).value = "Grace";
    (screen.getByLabelText("Email") as HTMLInputElement).value = "grace@example.test";
    (screen.getByLabelText("Password") as HTMLInputElement).value = "ninechars";
    fireEvent.click(screen.getByRole("button", { name: "Create account" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("That password is 9 characters. Use at least 12.");
  });

  // The refusals that matter here are ones only the gateway can establish — "the last remaining
  // administrator cannot be removed" is a cross-row fact. The surface must show the gateway's sentence
  // rather than a generic failure, or the operator is told no with nothing to do about it.
  it("shows the gateway's own refusal when a write is rejected", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/auth/session")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(sessionRoute["/api/v1/auth/session"]) });
        }
        if (url.startsWith("/api/v1/admin/roles")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(rolesPage()) });
        }
        if (url.includes("/delete")) {
          return Promise.resolve({
            ok: false,
            status: 409,
            json: () =>
              Promise.resolve({
                error: {
                  code: "last_admin",
                  message: "The last remaining administrator cannot be removed or demoted."
                }
              })
          });
        }
        if (url.startsWith("/api/v1/admin/users")) {
          return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(usersPage()) });
        }
        return Promise.reject(new Error("unrouted: " + url));
      })
    );
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Access" }));

    const rows = within(await screen.findByRole("region", { name: "User directory" })).getAllByRole("row");
    fireEvent.click(within(rows[1]).getByRole("button", { name: "Delete ada@example.test" }));
    fireEvent.click(within(rows[1]).getByRole("button", { name: "Confirm deleting ada@example.test" }));

    expect(await screen.findByText(/last remaining administrator/i)).toBeInTheDocument();
  });

  const dbPage = () => ({
    ok: true,
    store: {
      path: "data/patronus-gateway.sqlite3",
      size_bytes: 2_400_000_000,
      sessions: 42,
      archived: 7,
      compressed: 3,
      messages: 318,
      cold_archives: 3,
      roles: 3,
      settings: 1
    }
  });

  // This card used to read "SQLite · local" with a promise that gauges would land later.
  it("reports measured counts for the gateway's own store", async () => {
    stubFetch({ "/api/v1/admin/db": dbPage(), "/api/v1/admin/cleaner/corpus": { docs: 1, chunks: 1, figures: 0, cases: 0, described: 0 } });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Runtime" }));

    expect(await screen.findByText("318")).toBeInTheDocument(); // messages
    expect(screen.getByText("data/patronus-gateway.sqlite3")).toBeInTheDocument();
    expect(screen.getByText("2.40 GB")).toBeInTheDocument();
    expect(screen.queryByText(/land in a later build/i)).not.toBeInTheDocument();
  });

  // An unreadable store must not render as an empty one — opposite diagnoses, identical zeroes.
  it("admits it could not read the store rather than showing zeroes", async () => {
    stubFetch({ "/api/v1/admin/cleaner/corpus": { docs: 1, chunks: 1, figures: 0, cases: 0, described: 0 } });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Runtime" }));
    expect(await screen.findByText(/Could not read the session store/i)).toBeInTheDocument();
  });

  // The connectors card asserted "Per-request Graph token" as static copy. The claim is TRUE (verified in
  // pkg/cleaner: the token is supplied per request and the host is checked before it is attached), but
  // the reachable hosts must come from the gateway so the claim stays checkable.
  //
  // The card moved into Sources when "O365 / Salesforce" was folded in — those connectors ARE sources — and
  // the hosts now come from the PROVIDERS' own suffixes rather than a second read of the settings endpoint.
  // That is strictly better: the list is derived from the same payload that decides which sources exist,
  // so the two cannot disagree.
  it("names the reachable connector hosts from the gateway", async () => {
    stubFetch({
      "/api/v1/admin/sources": {
        ok: true,
        sources: [
          { id: "salesforce", label: "Salesforce", kind: "case", implemented: true, active: true,
            base_url: "", reason: "", chunk_sources: ["salesforce.case"],
            host_suffixes: ["salesforce.com", "force.com"], self_hosted: false },
          { id: "document", label: "Documents", kind: "document", implemented: true, active: false,
            base_url: "", reason: "", chunk_sources: ["document"],
            host_suffixes: ["sharepoint.com"], self_hosted: false }
        ]
      },
      "/api/v1/admin/cleaner/status": { ok: true, status: "READY", allowed_roots: [], max_workers: 1,
        capabilities: { processing: "LOCAL", salesforce_mode: "STRICTLY_READ_ONLY_NO_WRITES", security_guard: "" } }
    });
    render(<AdminSurface cleanerStatus="READY" onExit={() => {}} />);
    fireEvent.click(screen.getByRole("tab", { name: "Content" }));

    expect(await screen.findByText(/force\.com, salesforce\.com, sharepoint\.com/)).toBeInTheDocument();
    expect(screen.getByText(/They do not\./)).toBeInTheDocument();
    expect(screen.queryByText(/reserved here for a later build/i)).not.toBeInTheDocument();
  });

  it("calls onExit from Return to chat", () => {
    const onExit = vi.fn();
    render(<AdminSurface cleanerStatus="" onExit={onExit} />);
    fireEvent.click(screen.getByRole("button", { name: /Return to chat/ }));
    expect(onExit).toHaveBeenCalled();
  });
});

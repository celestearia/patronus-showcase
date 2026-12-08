// AdminSurface — the operator workspace shell.
//
// BUSINESS PURPOSE: The Admin surface that replaces Chat once a session is elevated. A persistent operator
// console (interactive shell) occupies the left ~30%; the right holds FOUR sections, each answering one
// operator question, rendered as bento dashboards. The console stays mounted across navigation so its
// session persists — and dashboard actions can "run in console", typing the command into the live shell so
// the operator watches + interacts instead of the app building bespoke UI for every multi-step action.
//
// THE NAVIGATION IS FLAT ON PURPOSE. It was 10 sections under two groups (System / Service) that answered no
// question an operator asks — "Models" was System, "Configuration" was Service, for historical reasons only,
// and `Operator > Service > Configuration` opened a card also titled Configuration. Four sections do not need
// grouping, so the group row is gone. The rule that replaces per-endpoint tabs: a section answers a question,
// a card answers a sub-question, and an endpoint earns neither by existing.
// See Docs/design/ux/admin-plane-information-architecture.md.
// CRITICALITY: HIGH - operator-only surface; only reachable behind a live admin elevation.
// DEPENDENCIES: rendered by App when surface === "admin"; corpus/cleaner data from the admin-gated gateway
// endpoints; AdminShell drives the admin-gated PTY endpoints.
import { useCallback, useEffect, useRef, useState } from "react";
import type { KeyboardEvent } from "react";

import { AdminShell, type ShellHandle, type ShellStatus } from "./AdminShell";
import { UserDirectoryCard } from "./AdminUsers";
import {
  createAdminRole,
  deleteAdminRole,
  fetchAdminDB,
  fetchAdminModels,
  fetchAdminRoles,
  fetchAdminSettings,
  fetchCleanerStatus,
  fetchCorpora,
  fetchSources,
  fetchStorage,
  addStorageLocation,
  removeStorageLocation,
  parseDocument,
  cleanBatch,
  cleanSalesforceCase,
  fetchReingestLogs,
  fetchReingestStatus,
  resetAdminSetting,
  saveAdminSetting,
  updateAdminRole,
  triggerReingest,
  uploadCleanerFiles
} from "./api";
import { Archive, CheckCircle, ChevronRight, CommandLine, LockClosed, RotateCcw, ShieldCheck, Warning } from "./icons";
import type {
  AdminModelsPage,
  AdminStoreStats,
  AdminRole,
  AdminRolesPage,
  AdminLockedSetting,
  AdminPosture,
  AdminSettingsPage,
  CleanerStatus,
  CorporaPage,
  SourceCount,
  SourcesPage,
  StoragePage,
  LocationView,
  SourceView,
  RootStatus,
  ReingestState,
  ReingestStatus,
  UploadResponse
} from "./types";

type Section = "content" | "runtime" | "deployment" | "access";

// Each section is one question an operator actually has, and the question is on the tab — not inferable from
// a noun. Content absorbed five tabs (Document cleaner, Sources, Storage, File servers, O365 / Salesforce)
// because they are consecutive stages of one flow; Runtime absorbed Models and DB health because both answer
// "is it working now"; Deployment absorbed Configuration and Monitoring because both read one payload.
const NAV: { id: Section; label: string; question: string }[] = [
  { id: "content", label: "Content", question: "What goes in, and where does it live?" },
  { id: "runtime", label: "Runtime", question: "Is it working right now?" },
  { id: "deployment", label: "Deployment", question: "How is this configured?" },
  { id: "access", label: "Access", question: "Who can do what?" }
];

const sectionLabel = (id: Section): string => NAV.find((s) => s.id === id)?.label ?? "";

export function AdminSurface(props: { cleanerStatus: string; onExit: () => void }) {
  const [section, setSection] = useState<Section>("content");
  const [consoleCollapsed, setConsoleCollapsed] = useState(false);
  const [consoleLive, setConsoleLive] = useState(false);
  const [notice, setNotice] = useState("");
  const cleaner = props.cleanerStatus || "unknown";
  const shellRef = useRef<ShellHandle>(null);
  const tabRefs = useRef<(HTMLButtonElement | null)[]>([]);

  // notify = a milestone (terminal + aria-live, for screen readers). writeLog = a raw streamed progress
  // line into the terminal only (NOT mirrored to aria-live, which would spam assistive tech line-by-line).
  const notify = useCallback((text: string) => {
    shellRef.current?.writeNotice(text);
    setNotice(text);
  }, []);
  const writeLog = useCallback((line: string) => {
    shellRef.current?.writeLog(line);
  }, []);

  const expandConsole = useCallback(() => setConsoleCollapsed(false), []);

  // Roving-tabindex arrow-key navigation across the section tabs (WAI-ARIA tablist pattern).
  const onTabsKeyDown = (event: KeyboardEvent) => {
    if (event.key !== "ArrowRight" && event.key !== "ArrowLeft") return;
    event.preventDefault();
    const ids = NAV.map((s) => s.id);
    const idx = ids.indexOf(section);
    const delta = event.key === "ArrowRight" ? 1 : -1;
    const nextIdx = (idx + delta + ids.length) % ids.length;
    setSection(ids[nextIdx]);
    tabRefs.current[nextIdx]?.focus();
  };

  const panelLabel = sectionLabel(section);

  return (
    <section className="admin-surface" aria-label="Operator admin workspace">
      <h1 className="sr-only">Operator administration — {panelLabel}</h1>
      <div className="admin-bar" aria-hidden="true" />
      <div className="admin-topbar">
        <span className="admin-chip"><ShieldCheck size={15} /> Operator</span>
        <nav className="admin-nav" aria-label="Admin sections">
          <div className="admin-subtabs" role="tablist" aria-label="Admin sections" onKeyDown={onTabsKeyDown}>
            {NAV.map((s, i) => (
              <button
                key={s.id}
                type="button"
                role="tab"
                id={`admin-tab-${s.id}`}
                ref={(el) => {
                  tabRefs.current[i] = el;
                }}
                className={`admin-tab ${section === s.id ? "is-active" : ""}`}
                aria-selected={section === s.id}
                aria-controls="admin-panel"
                tabIndex={section === s.id ? 0 : -1}
                title={s.question}
                onClick={() => setSection(s.id)}
              >
                {s.label}
              </button>
            ))}
          </div>
        </nav>
        <div className="admin-topbar-end">
          <span className="admin-title">Operator admin &amp; corpus control</span>
          <button type="button" className="settings-bulk-btn" onClick={props.onExit}>
            <LockClosed size={15} /> Return to chat
          </button>
        </div>
      </div>

      <div className={`admin-body ${consoleCollapsed ? "is-console-collapsed" : ""}`}>
        <aside className="admin-console-panel" aria-label="Operator console">
          <div className="admin-console-head">
            <button
              type="button"
              className="admin-console-toggle"
              aria-expanded={!consoleCollapsed}
              aria-label={consoleCollapsed ? "Expand operator console" : "Collapse operator console"}
              onClick={() => setConsoleCollapsed((c) => !c)}
            >
              <ChevronRight size={16} />
            </button>
            <span className="admin-console-title"><CommandLine size={15} /> Operator console</span>
            <span className="admin-card-hint">live shell · gateway host</span>
          </div>
          <div className="admin-console-body">
            <AdminShell ref={shellRef} onStatusChange={(s: ShellStatus) => setConsoleLive(s === "live")} />
          </div>
        </aside>

        <div className="admin-content" id="admin-panel" role="tabpanel" aria-label={panelLabel} tabIndex={0}>
          <h2 className="sr-only">{panelLabel}</h2>
          <p className="admin-section-question">{NAV.find((s) => s.id === section)?.question}</p>
          {section === "content" && (
            <ContentSection
              cleaner={cleaner}
              notify={notify}
              writeLog={writeLog}
              consoleLive={consoleLive}
              onConsoleRun={expandConsole}
            />
          )}
          {section === "runtime" && <RuntimeSection />}
          {section === "deployment" && <DeploymentSection />}
          {section === "access" && <AccountsSection />}
        </div>
      </div>

      <div className="sr-only" role="status" aria-live="polite">{notice}</div>
    </section>
  );
}

// --- shared data hooks ------------------------------------------------------

function useCleanerStatus(): CleanerStatus | null {
  const [info, setInfo] = useState<CleanerStatus | null>(null);
  useEffect(() => {
    fetchCleanerStatus()
      .then(setInfo)
      .catch(() => setInfo(null));
  }, []);
  return info;
}

// reingestProgress reads the ingest CLI's own progress prefix out of a streamed stderr line.
//
// The pipeline prints "[i/total] message" per document (services/ingest/.../pipeline.py:191), which is the
// ONLY determinate signal available: the status endpoint reports state plus a final summary and carries no
// live counters. Deriving the bar from the line the worker already emits beats adding a second progress
// channel that could disagree with it.
//
// It returns null for anything it does not recognise, and the bar falls back to indeterminate — because the
// alternative is inventing a percentage from a log format that changed, which is worse than no percentage.
export function reingestProgress(line: string): { done: number; total: number; message: string } | null {
  const match = /^\[(\d+)\/(\d+)\]\s*(.*)$/.exec(line.trim());
  if (!match) {
    return null;
  }
  const done = Number(match[1]);
  const total = Number(match[2]);
  // A zero or inverted total would render as NaN% or a bar past full. Both are "we do not know".
  if (!Number.isFinite(done) || !Number.isFinite(total) || total <= 0 || done > total) {
    return null;
  }
  return { done, total, message: match[3] };
}

// --- Content: the ingestion pipeline ---------------------------------------
//
// Five tabs became four STAGES of one flow, because that is what they were:
//
//     sources   →   cleaners   →   storage   →   corpus
//     providers     actions        locations     what answers
//
// A provider feeds a cleaner, which writes to a location, which is ingested into a corpus. An operator used
// to hold that sequence in their head while moving between Document cleaner, Sources, Storage, File servers
// and O365 / Salesforce; here it is drawn. See Docs/design/ux/admin-plane-information-architecture.md §3.1.
//
// ONE PAGE WITH ANCHORS, not a sub-rail — that was the doc's open question 2, and a sub-rail would re-create
// the tab sprawl one level down, which is the whole defect being fixed.
const CONTENT_STAGES = [
  { id: "sources", label: "Sources", caption: "providers" },
  { id: "cleaners", label: "Cleaners", caption: "actions" },
  { id: "storage", label: "Storage", caption: "locations" },
  { id: "corpus", label: "Corpus", caption: "what answers" }
] as const;

function ContentSection(props: {
  cleaner: string;
  notify: (text: string) => void;
  writeLog: (line: string) => void;
  consoleLive: boolean;
  onConsoleRun: () => void;
}) {
  // ONE fetchCorpora for the whole page. It used to be called by two sections rendering overlapping cards
  // (§1.1); now the pipeline owns the read and the last stage renders it, and a finished re-ingest in the
  // Cleaners stage refreshes the Corpus stage below it rather than a copy of it on another tab.
  const [corpora, setCorpora] = useState<CorporaPage | null>(null);
  const [corporaError, setCorporaError] = useState<string | null>(null);
  const loadCorpora = useCallback(() => {
    fetchCorpora()
      .then((page) => { setCorpora(page); setCorporaError(null); })
      .catch(() => setCorporaError("Couldn't read the corpus registry — see the gateway log."));
  }, []);
  useEffect(loadCorpora, [loadCorpora]);

  // Smooth scrolling IS motion, so it is opt-out: a reduced-motion preference gets an instant jump rather
  // than an animated one. matchMedia is read per click because the preference can change while the page is open.
  const jump = (id: string) => {
    const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
    document.getElementById(`content-stage-${id}`)?.scrollIntoView({
      block: "start",
      behavior: reduced ? "auto" : "smooth"
    });
  };

  return (
    <div className="admin-pipeline">
      <nav className="admin-pipeline-rail" aria-label="Content pipeline stages">
        {CONTENT_STAGES.map((stage, index) => (
          <div className="admin-pipeline-step" key={stage.id}>
            {index > 0 ? <span className="admin-pipeline-arrow" aria-hidden="true">→</span> : null}
            <button type="button" className="admin-pipeline-btn" onClick={() => jump(stage.id)}>
              <span className="admin-pipeline-name">{stage.label}</span>
              <span className="admin-pipeline-caption">{stage.caption}</span>
            </button>
          </div>
        ))}
      </nav>

      <ContentStage id="sources" title="Sources" blurb="Where content comes from, and which providers are switched on.">
        <SourcesSection />
      </ContentStage>

      <ContentStage id="cleaners" title="Cleaners" blurb="Turning a source into the clean Markdown the corpus is built from.">
        <CleanerDashboard
          cleaner={props.cleaner}
          notify={props.notify}
          writeLog={props.writeLog}
          consoleLive={props.consoleLive}
          onConsoleRun={props.onConsoleRun}
          onCorpusChanged={loadCorpora}
        />
      </ContentStage>

      <ContentStage id="storage" title="Storage" blurb="Every location the gateway reads or writes, measured now.">
        <StorageSection />
      </ContentStage>

      <ContentStage id="corpus" title="Corpus" blurb="The end of the pipeline: what answers are actually grounded in.">
        <div className="admin-bento">
          <CorpusCard page={corpora} error={corporaError} onRefresh={loadCorpora} />
        </div>
      </ContentStage>
    </div>
  );
}

// ContentStage is the band a stage's cards sit in. The heading is the stage name, which is why no card inside
// it repeats that name — the rule the old `Configuration > Configuration` nesting broke.
function ContentStage(props: { id: string; title: string; blurb: string; children: React.ReactNode }) {
  return (
    <section className="admin-stage" id={`content-stage-${props.id}`} aria-labelledby={`content-stage-h-${props.id}`}>
      <div className="admin-stage-head">
        <h3 className="admin-stage-title" id={`content-stage-h-${props.id}`}>{props.title}</h3>
        <p className="admin-stage-blurb">{props.blurb}</p>
      </div>
      {props.children}
    </section>
  );
}

// --- Runtime: is it working right now? -------------------------------------
//
// Models and DB health were two tabs asking one question. Nothing here is configuration — every number is
// measured at the moment of the read — which is exactly what separates it from Deployment.
function RuntimeSection() {
  return (
    <div className="admin-stack">
      <ModelsSection />
      <SessionsStoreSection />
      <p className="admin-card-hint">
        Event telemetry runs as its own process on its own port, deliberately outside this surface. Watch it
        from a terminal: <code className="settings-mono">make obs-tail</code>
      </p>
    </div>
  );
}

// --- Document cleaner dashboard --------------------------------------------

// CleanerDashboard owns the corpus stats + the re-ingest job. Content-free: counts + job state only.
// "Run in console" and the primary button trigger the SAME audited job; the console variant also narrates
// the job's lifecycle into the terminal (and the aria-live region) so the terminal is a live view of the
// one audited operation — never a second, unaudited command path.
function CleanerDashboard(props: {
  cleaner: string;
  notify: (text: string) => void;
  writeLog: (line: string) => void;
  consoleLive: boolean;
  onConsoleRun: () => void;
  // Called when a re-ingest finishes, so the Corpus stage below re-probes. The corpus card used to live in
  // this dashboard AND on DB health, both reading fetchCorpora; now the pipeline owns the read and this
  // dashboard reports that it changed rather than holding a second copy of the answer.
  onCorpusChanged: () => void;
}) {
  const { notify, writeLog, onConsoleRun } = props;
  const [job, setJob] = useState<ReingestStatus | null>(null);
  const [triggerError, setTriggerError] = useState<string | null>(null);
  // The latest parsed [i/total] from the streamed lines. Null until one arrives, which is also the state
  // during the worker's startup — so the bar reads "working" before it can read "40%".
  const [progress, setProgress] = useState<{ done: number; total: number; message: string } | null>(null);
  const lastJobState = useRef<ReingestState | undefined>(undefined);
  const narrateRef = useRef(false); // true while a console-initiated run should narrate its lifecycle
  const runStartRef = useRef(0); // ms when the narrated run began — for elapsed time
  const logCursorRef = useRef(0); // absolute index up to which streamed progress lines have been rendered

  // Drain the streamed ingest progress lines into the terminal (from the last rendered cursor).
  // Drains the streamed lines ALWAYS, and echoes them to the terminal only when this run is narrating.
  //
  // The two used to be one thing, so the lines were fetched only for console-initiated runs — and the
  // progress bar, which is derived from those same lines, would have sat at "working" for every run started
  // from the button. Progress is not a console feature.
  const drainLogs = useCallback(async () => {
    try {
      const logs = await fetchReingestLogs(logCursorRef.current);
      logCursorRef.current = logs.cursor;
      for (const line of logs.lines) {
        if (narrateRef.current) {
          writeLog(line);
        }
        const parsed = reingestProgress(line);
        if (parsed) {
          setProgress(parsed);
        }
      }
    } catch {
      // A transient logs-fetch failure is non-fatal; the next poll resumes from the same cursor.
    }
  }, [writeLog]);

  const load = props.onCorpusChanged;

  const refreshJob = useCallback(async () => {
    try {
      const next = await fetchReingestStatus();
      const previous = lastJobState.current;
      lastJobState.current = next.state;
      setJob(next);
      // Drain while running whatever started the job: the bar needs the lines even when the terminal is not
      // echoing them.
      if (next.state === "running") {
        await drainLogs();
      }
      if (previous === "running" && next.state !== "running") {
        await drainLogs(); // flush the final lines before the completion milestone
        // The run is over. Hiding the bar is already handled by `running`, so this matters only for a job that
        // STARTS somewhere else (another operator, the shell) while this page is open: without the reset, the
        // previous run's percentage would show for one poll before the first drain corrects it. NOT COVERED —
        // it needs a running → done → running sequence driven from outside this component.
        setProgress(null);
        if (next.state === "done") {
          load();
          if (narrateRef.current) {
            const secs = Math.round((Date.now() - runStartRef.current) / 1000);
            const r = next.result;
            notify(
              r
                ? `✓ re-ingested — ${r.docs} docs, ${r.chunks} chunks written, ${r.skipped} unchanged (in ${secs}s). Corpus refreshed.`
                : "✓ re-ingest complete"
            );
          }
        } else if (next.state === "failed" && narrateRef.current) {
          notify(`✗ re-ingest failed${next.error ? ` — ${next.error}` : ""}`);
        }
        narrateRef.current = false;
      }
    } catch {
      // Keep the last-known job; the corpus card already signals worker trouble.
    }
  }, [load, notify, drainLogs]);

  useEffect(() => {
    load();
    void refreshJob();
  }, [load, refreshJob]);

  useEffect(() => {
    if (job?.state !== "running") return undefined;
    const timer = window.setInterval(() => void refreshJob(), 2000);
    return () => window.clearInterval(timer);
  }, [job?.state, refreshJob]);

  // One audited operation; `narrate` only controls whether the terminal + aria-live echo the lifecycle.
  const doReingest = useCallback(
    async (narrate: boolean) => {
      setTriggerError(null);
      narrateRef.current = narrate;
      setProgress(null); // a previous run's bar must not appear to belong to this one
      runStartRef.current = Date.now();
      logCursorRef.current = 0; // read this run's progress from the top, narrated or not
      if (narrate) {
        onConsoleRun();
        notify("▶ re-ingest started — rebuilding retrieval from the cleaned Markdown (incremental; unchanged docs are skipped). Watch progress below:");
      }
      try {
        const res = await triggerReingest();
        if (narrate && res.started) notify("• audited job accepted — polling for progress…");
        if (narrate && !res.started) notify(`• already running (${res.reason}) — attaching to it`);
        await refreshJob();
      } catch {
        setTriggerError("Couldn't start a re-ingest — the RAG worker may be offline.");
        if (narrate) notify("✗ couldn't start — the RAG worker may be offline");
        narrateRef.current = false;
      }
    },
    [refreshJob, notify, onConsoleRun]
  );

  // One button. When the shell is live, narrate the audited job into the console (terminal as the window);
  // otherwise just run it via the API. Either way the same audited job runs and the readout tracks it.
  const runReingest = useCallback(() => void doReingest(props.consoleLive), [doReingest, props.consoleLive]);
  const running = job?.state === "running";

  return (
    <div className="admin-bento">
      <CleanersCard notify={notify} writeLog={writeLog} />
      <CleanerStatusCard cleaner={props.cleaner} />
      <ReingestCard
        job={job}
        triggerError={triggerError}
        progress={progress}
        running={running}
        consoleLive={props.consoleLive}
        onRun={runReingest}
      />
    </div>
  );
}

// CleanersCard exposes the three cleaner operations the gateway has always had and the surface never did:
// Salesforce case extraction, single-document parse, and batch directory parse. Before this the panel could
// only trigger a re-ingest, so every other cleaner was reachable only from the PTY shell.
//
// ONE FORM AT A TIME, by design. Each is an audited mutation behind cleaner.run, and a panel that fires
// three concurrent long-running cleans gives an operator no way to tell which result belongs to which run.
//
// The Salesforce token is a password field, is sent per request, and is never held in anything but this
// component's state — the gateway does not store it either, and its response states the access mode used.
function CleanersCard(props: { notify: (text: string) => void; writeLog: (line: string) => void }) {
  const { notify, writeLog } = props;
  // The picker's filter comes FROM the gateway, not from a list repeated here: the accept attribute used to
  // restate AllowedExtensions, and a second copy of "what may enter the corpus" drifts. An older gateway that
  // does not report them leaves the picker unfiltered, which is the right failure — the gateway still enforces.
  const cleanerInfo = useCleanerStatus();
  const acceptTypes = (cleanerInfo?.allowed_extensions ?? []).map((ext) => `.${ext}`).join(",");
  const [tool, setTool] = useState<"upload" | "document" | "batch" | "salesforce">("upload");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<string | null>(null);
  // Upload: the files chosen in the picker, and the per-file outcomes the gateway reported. Outcomes are kept
  // separately from `result` because a 200 can carry refusals — one unsupported extension must not read as a
  // failed upload, and nineteen successes must not read as a clean one.
  const [uploads, setUploads] = useState<File[]>([]);
  const [uploaded, setUploaded] = useState<UploadResponse | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // The native input is write-only from here: once the operator deselects a file, its FileList no longer
  // matches `uploads`, so the input's value is cleared and `uploads` becomes the single source of truth for
  // what will be sent.
  //
  // What clearing actually buys, since the upload sends `uploads` and not the FileList: a browser fires no
  // change event when the picked value is unchanged, so removing a.pdf and then choosing a.pdf again would be
  // silently ignored. NOT COVERED BY A TEST — jsdom's change event fires regardless of value, so the browser
  // behaviour this guards against cannot be reproduced here.
  const detachPicker = () => {
    if (fileInputRef.current) {
      fileInputRef.current.value = "";
    }
  };
  const removeUpload = (target: File) => {
    setUploads((current) => current.filter((file) => file !== target));
    setUploaded(null);
    detachPicker();
  };
  const clearUploads = () => {
    setUploads([]);
    setUploaded(null);
    detachPicker();
  };

  // Per-tool fields. Kept separate rather than one shared "input" so switching tools does not carry a path
  // into a field that means something else.
  const [location, setLocation] = useState("");
  const [directory, setDirectory] = useState("");
  const [instanceUrl, setInstanceUrl] = useState("");
  const [accessToken, setAccessToken] = useState("");
  const [caseId, setCaseId] = useState("");

  const TOOLS = [
    { id: "upload" as const, label: "Upload", hint: "Send files from THIS machine into a registered source directory on the gateway host. Every other tool below names a path the gateway already has; this is how a document on your own disk gets there." },
    { id: "document" as const, label: "Document", hint: "One file from local disk, a mounted file server, or an M365/SharePoint URL." },
    { id: "batch" as const, label: "Batch", hint: "Every supported document in one directory, cleaned in a single audited run." },
    { id: "salesforce" as const, label: "Salesforce case", hint: "Pull one case read-only and clean it to Markdown. GET/SELECT only — never a write." }
  ];

  const ready =
    tool === "upload" ? uploads.length > 0
      : tool === "document" ? location.trim() !== ""
        : tool === "batch" ? directory.trim() !== ""
          : instanceUrl.trim() !== "" && accessToken.trim() !== "";

  async function run() {
    if (!ready || busy) return;
    setBusy(true);
    setError(null);
    setResult(null);
    try {
      if (tool === "upload") {
        const res = await uploadCleanerFiles(uploads);
        setUploaded(res);
        setResult(`${res.saved} of ${res.files.length} uploaded to ${res.destination}`);
        writeLog(`cleaner: uploaded ${res.saved}/${res.files.length} to ${res.destination}`);
        if (res.saved > 0) {
          // Only clear what landed. Leaving the refused files selected lets the operator rename one and retry
          // without re-picking the whole batch. The native input was detached when they were chosen, so
          // `uploads` is the only thing to prune.
          const refused = new Set(res.files.filter((file) => !file.saved).map((file) => file.name));
          setUploads((current) => current.filter((file) => refused.has(file.name)));
        }
      } else if (tool === "document") {
        const res = await parseDocument({ location: location.trim() });
        const saved = res.saved_markdown ? ` → ${res.saved_markdown}` : "";
        setResult(`Cleaned ${location.trim()}${saved}`);
        writeLog(`cleaner: parsed ${location.trim()}${saved}`);
      } else if (tool === "batch") {
        const res = await cleanBatch({ directory: directory.trim() });
        setResult(`${res.success_count} of ${res.total_files} cleaned → ${res.output_dir}`);
        writeLog(`cleaner: batch ${directory.trim()} — ${res.success_count}/${res.total_files} → ${res.output_dir}`);
      } else {
        const res = await cleanSalesforceCase({
          instance_url: instanceUrl.trim(),
          access_token: accessToken,
          case_id: caseId.trim() || undefined
        });
        setResult(`Case cleaned · access ${res.access_mode.toLowerCase().replace(/_/g, " ")} · token ${res.token_state.toLowerCase()}`);
        writeLog(`cleaner: salesforce case ${caseId.trim() || "(all)"} — access ${res.access_mode}`);
        setAccessToken(""); // never keep a token in memory past the request that used it
      }
      notify("Cleaner finished");
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "The cleaner refused the request.");
    } finally {
      setBusy(false);
    }
  }

  const active = TOOLS.find((entry) => entry.id === tool)!;
  return (
    <section className="admin-card admin-card--wide">
      <h3 className="admin-card-title">Run a cleaner</h3>
      <p className="admin-card-sub">
        Turn a source into cleaned Markdown. Cleaning does not change what chat answers from — the cleaned
        files are ingested into the SQLite corpus separately, below.
      </p>
      <div className="admin-tabrow" role="tablist" aria-label="Cleaner">
        {TOOLS.map((entry) => (
          <button
            key={entry.id}
            type="button"
            role="tab"
            aria-selected={tool === entry.id}
            className={`admin-tab ${tool === entry.id ? "is-active" : ""}`}
            onClick={() => { setTool(entry.id); setError(null); setResult(null); setUploaded(null); }}
          >
            {entry.label}
          </button>
        ))}
      </div>
      <p className="admin-card-hint">{active.hint}</p>

      {tool === "upload" ? (
        <>
          <label className="settings-label" htmlFor="cleaner-upload">Files from this machine</label>
          <input
            id="cleaner-upload"
            ref={fileInputRef}
            type="file"
            multiple
            className="settings-input"
            accept={acceptTypes || undefined}
            onChange={(event) => {
              // ADDITIVE, de-duplicated. A native file input replaces its whole selection on every pick, which
              // makes gathering documents from two directories impossible — the second pick silently discards
              // the first. Identity is name+size+lastModified, so picking the same file twice adds it once.
              const picked = Array.from(event.target.files ?? []);
              setUploads((current) => {
                const key = (file: File) => `${file.name}:${file.size}:${file.lastModified}`;
                const seen = new Set(current.map(key));
                return [...current, ...picked.filter((file) => !seen.has(key(file)))];
              });
              setError(null);
              setResult(null);
              setUploaded(null);
              detachPicker(); // uploads is the source of truth from here; see removeUpload
            }}
          />
          <p className="admin-card-hint">
            They are written into the first registered source location (set them up under Storage), so the
            cleaner and the next ingest will read them. An existing file of the same name is never replaced,
            and anything the cleaner cannot read is refused by name.
          </p>
          {uploads.length > 0 ? (
            <>
              <div className="admin-card-head">
                <h4 className="admin-card-title">
                  {uploads.length === 1 ? "1 file" : `${uploads.length} files`} selected ·{" "}
                  {gigabytes(uploads.reduce((total, file) => total + file.size, 0))}
                </h4>
                <button type="button" className="admin-ghost-btn" onClick={clearUploads}>
                  Clear all
                </button>
              </div>
              {/*
                ONE list. The picker only reports a count, and re-picking replaced the whole selection, so
                dropping one wrong file out of twenty meant choosing all twenty again — hence a Remove per row.
                A refusal from the last run annotates its own row rather than appearing in a second list below:
                a file that is both "still selected" and "was refused" is one fact, and printing it twice is
                what made the locked-floor card unreadable.
              */}
              <ul className="admin-root-list">
                {uploads.map((file) => {
                  const refusal = uploaded?.files.find((entry) => entry.name === file.name && !entry.saved);
                  return (
                    <li key={`${file.name}:${file.size}:${file.lastModified}`}>
                      <span
                        className={`admin-status-pip ${refusal ? "is-warn" : "is-muted"}`}
                        aria-hidden="true"
                      />
                      <div>
                        <div>
                          <span className="settings-mono">{file.name}</span>
                          {refusal ? ` · ${refusal.reason}` : null}
                        </div>
                        <div className="admin-card-hint">
                          {refusal ? refusal.detail : gigabytes(file.size)}
                        </div>
                      </div>
                      <button
                        type="button"
                        className="admin-ghost-btn"
                        onClick={() => removeUpload(file)}
                        aria-label={`Remove ${file.name} from the upload`}
                      >
                        Remove
                      </button>
                    </li>
                  );
                })}
              </ul>
            </>
          ) : null}
          {/*
            SAVED files only. A refused file is still selected, so it is reported on its own row above with the
            gateway's reason — listing it here as well would print one fact twice, and the operator would have
            to work out that the two entries are the same file.
          */}
          {uploaded && uploaded.files.some((file) => file.saved) ? (
            <>
              <h4 className="admin-card-title">
                Written to <span className="settings-mono">{uploaded.destination}</span>
              </h4>
              <ul className="admin-root-list">
                {uploaded.files.filter((file) => file.saved).map((file) => (
                  <li key={file.name}>
                    <span className="admin-status-pip is-ok" aria-hidden="true" />
                    <div>
                      <div className="settings-mono">{file.name}</div>
                      <div className="admin-card-hint">{file.path}</div>
                    </div>
                  </li>
                ))}
              </ul>
            </>
          ) : null}
        </>
      ) : tool === "document" ? (
        <>
          <label className="settings-label" htmlFor="cleaner-location">Location</label>
          <input
            id="cleaner-location"
            className="settings-input settings-mono"
            value={location}
            onChange={(event) => setLocation(event.target.value)}
            placeholder="Mika/Documents/manual.pdf"
          />
        </>
      ) : tool === "batch" ? (
        <>
          <label className="settings-label" htmlFor="cleaner-directory">Directory</label>
          <input
            id="cleaner-directory"
            className="settings-input settings-mono"
            value={directory}
            onChange={(event) => setDirectory(event.target.value)}
            placeholder="Mika/Documents"
          />
        </>
      ) : (
        <>
          <label className="settings-label" htmlFor="cleaner-instance">Instance URL</label>
          <input
            id="cleaner-instance"
            className="settings-input settings-mono"
            value={instanceUrl}
            onChange={(event) => setInstanceUrl(event.target.value)}
            placeholder="https://example.my.salesforce.com"
          />
          <label className="settings-label" htmlFor="cleaner-token">Access token</label>
          <input
            id="cleaner-token"
            type="password"
            className="settings-input settings-mono"
            value={accessToken}
            onChange={(event) => setAccessToken(event.target.value)}
            autoComplete="off"
          />
          <label className="settings-label" htmlFor="cleaner-case">Case ID (optional)</label>
          <input
            id="cleaner-case"
            className="settings-input settings-mono"
            value={caseId}
            onChange={(event) => setCaseId(event.target.value)}
            placeholder="leave empty for the configured scope"
          />
          <p className="admin-card-hint">
            The token is sent with this one request and kept nowhere — not by this page, not by the gateway.
          </p>
        </>
      )}

      <button type="button" className="admin-action-btn" onClick={run} disabled={!ready || busy}>
        {busy
          ? tool === "upload" ? "Uploading…" : "Cleaning…"
          : tool === "upload" ? "Upload to the source directory"
            : `Run ${active.label.toLowerCase()} cleaner`}
      </button>
      {!ready && !busy ? (
        <p className="admin-card-hint">
          {tool === "upload" ? "Choose at least one file."
            : tool === "salesforce" ? "An instance URL and an access token are required."
              : "A path is required."}
        </p>
      ) : null}
      {error ? <p className="admin-note-box">{error}</p> : null}
      {result ? <p className="admin-note-box">{result}</p> : null}
    </section>
  );
}



// CleanerStatusCard holds EVERY cleaner fact, and is the only place any of them appears.
//
// Deployment used to carry a second card ("Runtimes") repeating the cleaner's status, its reason, the vision
// model and the worker count — four facts on two tabs, which is the duplication this reorganisation exists to
// remove. The cleaner's writable output probe was only there, so it moved here rather than being dropped, and
// Ollama reachability stayed in Runtime where Model roles already reports it.
function CleanerStatusCard(props: { cleaner: string }) {
  const info = useCleanerStatus();
  // info.status is MEASURED by the gateway (a live Ollama probe plus a real write probe); props.cleaner is
  // what the elevation response carried. Prefer the measurement and fall back to the handoff.
  const status = info ? info.status : props.cleaner;
  return (
    <section className="admin-card">
      <div className="admin-card-head">
        <h3 className="admin-card-title">Service status</h3>
      </div>
      <div className="admin-status-line">
        <span className={`admin-status-pip ${status === "READY" ? "is-ok" : "is-muted"}`} aria-hidden="true" />
        <span className="settings-mono">{status.toLowerCase()}</span>
      </div>
      {info?.reason ? <p className="admin-note-box">{info.reason}</p> : null}
      <dl className="admin-kv">
        <div>
          <dt>Vision model</dt>
          <dd className="settings-mono">{info ? info.ollama_model : "—"}</dd>
        </div>
        <div>
          <dt>Workers</dt>
          <dd className="settings-mono">{info ? info.max_workers : "—"}</dd>
        </div>
        <div>
          <dt>Output directory</dt>
          <dd className={info?.output_writable ? "admin-val-ok" : "admin-val-muted"}>
            {info ? (info.output_writable ? "writable" : "NOT writable") : "—"}
          </dd>
        </div>
        <div>
          <dt>Salesforce</dt>
          <dd className="admin-val-ok">read-only</dd>
        </div>
      </dl>
    </section>
  );
}

function ReingestCard(props: {
  job: ReingestStatus | null;
  triggerError: string | null;
  progress: { done: number; total: number; message: string } | null;
  running: boolean;
  consoleLive: boolean;
  onRun: () => void;
}) {
  const { job, triggerError, progress, running, consoleLive, onRun } = props;
  // NOTE on a number that used to live here: "N figures waiting to surface" was described-minus-surfaced, and
  // both came from LanceDB. The SQLite corpus cannot prove it — every exported figure chunk already carries
  // its description text (measured: with_text equals chunks for all three sources) — so the figure is gone
  // rather than recomputed from something that does not mean the same thing.
  return (
    <section className="admin-card admin-card--wide">
      <div className="admin-card-head">
        <h3 className="admin-card-title">Re-ingest</h3>
      </div>
      <p className="admin-card-sub">
        Re-reads the cleaned Markdown into the ingest index. Incremental — unchanged documents are skipped.
      </p>
      <p className="admin-note-box">
        This does <strong>not</strong> change what the gateway answers from. Chat is served by the SQLite
        corpus above, and publishing a new one is a separate, atomic step that also rebuilds the table
        container and the taxonomy mirror: <code className="settings-mono">make snapshot-refresh</code>
      </p>
      <div className="admin-reingest-row">
        <button type="button" className="admin-action-btn" onClick={onRun} disabled={running}>
          <Archive size={15} /> {running ? "Re-ingesting…" : "Re-ingest described figures"}
        </button>
        {consoleLive && !running ? (
          <span className="admin-run-hint"><CommandLine size={13} /> streams live to the console</span>
        ) : null}
      </div>
      {/*
        THE BAR ONLY EXISTS WHILE THE JOB DOES. A re-ingest over a few hundred documents takes minutes, and
        before this the only sign of life was a disabled button — indistinguishable from a hung request.
        Determinate when the worker has told us where it is, indeterminate before that, and never a guessed
        percentage: the fraction comes from the ingest CLI's own "[i/total]" lines.
      */}
      {running ? (
        <div className="admin-progress">
          <div
            className="admin-progress-track"
            role="progressbar"
            aria-label="Re-ingest progress"
            aria-valuemin={0}
            aria-valuemax={progress ? progress.total : undefined}
            aria-valuenow={progress ? progress.done : undefined}
            aria-valuetext={progress ? `${progress.done} of ${progress.total} documents` : "starting"}
          >
            <div
              className={`admin-progress-fill ${progress ? "" : "is-indeterminate"}`}
              style={progress ? { transform: `scaleX(${progress.done / progress.total})` } : undefined}
            />
          </div>
          <p className="admin-progress-label">
            {progress ? (
              <>
                <strong>{progress.done.toLocaleString()}</strong> of{" "}
                <strong>{progress.total.toLocaleString()}</strong> documents ·{" "}
                {Math.round((progress.done / progress.total) * 100)}%
                {progress.message ? <> · {progress.message}</> : null}
              </>
            ) : (
              <>Starting the ingest worker — it reports progress once it has counted the documents.</>
            )}
          </p>
        </div>
      ) : null}
      <ReingestReadout job={job} triggerError={triggerError} />
    </section>
  );
}

function ReingestReadout(props: { job: ReingestStatus | null; triggerError: string | null }) {
  const { job, triggerError } = props;
  if (triggerError) {
    return (
      <div className="admin-run is-failed" role="status">
        <Warning size={15} /> <span>{triggerError}</span>
      </div>
    );
  }
  if (!job || job.state === "idle") {
    return null;
  }
  if (job.state === "running") {
    return (
      <div className="admin-run" role="status" aria-live="polite">
        <span className="admin-describe-dot" aria-hidden="true" />
        <span>Re-ingesting the cleaned corpus… this can take a few minutes.</span>
      </div>
    );
  }
  if (job.state === "failed") {
    return (
      <div className="admin-run is-failed" role="status" aria-live="polite">
        <Warning size={15} />
        <span>Re-ingest failed{job.error ? ` — ${job.error}` : "."}</span>
      </div>
    );
  }
  const result = job.result;
  return (
    <div className="admin-run is-done" role="status" aria-live="polite">
      <CheckCircle size={15} />
      <span>
        {result ? (
          <>
            Re-ingested — <strong>{result.docs.toLocaleString()}</strong> documents,{" "}
            <strong>{result.chunks.toLocaleString()}</strong> chunks written,{" "}
            {result.skipped.toLocaleString()} unchanged.
          </>
        ) : (
          "Re-ingest complete."
        )}
      </span>
    </div>
  );
}

// --- Content stages: storage, sources, corpus ------------------------------

// StorageSection — every location the gateway reads or writes, measured.
//
// BUSINESS PURPOSE: the source roots were a compiled-in list of six and the output directory came from the
// environment. This makes both administered, allows several sources, and says what each location actually is
// — because any of them may be a mounted network share.
//
// THE WARNING IS PER-LOCATION AND MEASURED, and that is the point rather than a detail. "Remote storage
// slows retrieval" is the obvious sentence and it is FALSE for the corpus here: the corpus is read once at
// boot and held in memory, so a share slows startup, not answers. Where latency really lands is the
// gateway's own database, which is read and written continuously. Each location carries its own consequence.
function StorageSection() {
  const [page, setPage] = useState<StoragePage | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [kind, setKind] = useState<"source" | "output">("source");
  const [path, setPath] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    fetchStorage()
      .then((next) => { setPage(next); setError(null); })
      .catch(() => setError("Couldn't read the storage locations — see the gateway log."));
  }, []);
  useEffect(load, [load]);

  async function add() {
    if (path.trim() === "" || busy) return;
    setBusy(true);
    setError(null);
    try {
      await addStorageLocation(kind, path.trim());
      setPath("");
      load();
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "The gateway refused that location.");
    } finally {
      setBusy(false);
    }
  }

  async function remove(id: string) {
    setBusy(true);
    try {
      await removeStorageLocation(id);
      load();
    } catch {
      setError("Couldn't remove that location.");
    } finally {
      setBusy(false);
    }
  }

  const groups: { kind: LocationView["kind"]; title: string; blurb: string }[] = [
    { kind: "source", title: "Read documents from", blurb: "Directories the cleaner may read. Add as many as you need; read-only is fine." },
    { kind: "output", title: "Write cleaned files to", blurb: "Where cleaned Markdown is written. Exactly one." },
    { kind: "corpus", title: "Corpus files", blurb: "Where corpora live on disk. Set by the deployment." },
    { kind: "gateway_db", title: "Gateway database", blurb: "Chats, settings and the registries. Set by the deployment." }
  ];

  return (
    <div className="admin-bento">
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Locations</h3>
        <p className="admin-card-sub">{page?.note ?? "Reading the storage locations…"}</p>
        {error ? <p className="admin-note-box">{error}</p> : null}

        {page
          ? groups.map((group) => {
              const rows = page.locations.filter((location) => location.kind === group.kind);
              return (
                <div key={group.kind}>
                  <h4 className="admin-card-title">{group.title}</h4>
                  <p className="admin-card-hint">{group.blurb}</p>
                  {rows.length === 0 ? (
                    <p className="admin-note-box">None configured.</p>
                  ) : (
                    <ul className="admin-root-list">
                      {rows.map((location) => (
                        <li key={location.id}>
                          <span
                            className={`admin-status-pip ${location.reason === "ok" ? "is-ok" : location.reason === "missing" ? "is-muted" : "is-warn"}`}
                            aria-hidden="true"
                          />
                          <div>
                            <div>
                              <span className="settings-mono">{location.path}</span>
                              {location.configured ? null : <> · shipped default</>}
                              {location.remote_known && location.remote ? <> · network share</> : null}
                              {!location.remote_known ? <> · filesystem not identified</> : null}
                            </div>
                            <div className="admin-card-hint">{location.detail}</div>
                            {location.resolved && location.resolved !== location.path ? (
                              <div className="admin-card-hint settings-mono">{location.resolved}</div>
                            ) : null}
                            {location.consequence ? (
                              <p className="admin-note-box">{location.consequence}</p>
                            ) : null}
                          </div>
                          {location.removable ? (
                            <button
                              type="button"
                              className="admin-ghost-btn"
                              onClick={() => remove(location.id)}
                              disabled={busy}
                              aria-label={`Remove ${location.path}`}
                            >
                              Remove
                            </button>
                          ) : null}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              );
            })
          : null}

        <h4 className="admin-card-title">Add a location</h4>
        <p className="admin-card-hint">
          A path that is not mounted right now is still accepted — a share you reconnect later should not have
          to be re-typed.
        </p>
        <label className="settings-label" htmlFor="storage-kind">Use for</label>
        <select
          id="storage-kind"
          className="settings-input"
          value={kind}
          onChange={(event) => setKind(event.target.value as "source" | "output")}
        >
          <option value="source">Reading documents</option>
          <option value="output">Writing cleaned files</option>
        </select>
        <label className="settings-label" htmlFor="storage-path">Path</label>
        <input
          id="storage-path"
          className="settings-input settings-mono"
          value={path}
          onChange={(event) => setPath(event.target.value)}
          placeholder="/Volumes/share/documents"
        />
        <button type="button" className="admin-action-btn" onClick={add} disabled={busy || path.trim() === ""}>
          {busy ? "Checking…" : "Add location"}
        </button>
      </section>
    </div>
  );
}

// SourcesSection — where the corpus content comes from, and which of those are switched on.
//
// BUSINESS PURPOSE: the gateway knew one ticketing system, as string literals in retrieval. This is that
// knowledge made administrable: the ticketing systems the build is designed to take, which have connectors,
// and which an operator has enabled.
//
// IT IS THE SAME ENDPOINT THE TUI USES. Activating here and activating in the terminal are the same change,
// because neither surface holds its own rules about what is legal — the gateway validates both.
//
// A PROVIDER WITH NO CONNECTOR IS SHOWN, NOT HIDDEN, with the gateway's own sentence saying what it would
// take. Hiding it would leave an operator unable to tell "not supported" from "not built yet".
function SourcesSection() {
  // MERGED FROM "O365 / Salesforce". Those cards described how two of the providers listed below are
  // reached — the same question as "where does content come from", split across two tabs. Folding them in
  // also removes the last duplicate read of fetchAdminSettings: the reachable-host list now comes from the
  // sources payload's own host suffixes rather than a second call to the settings endpoint.
  // See Docs/design/ux/admin-plane-information-architecture.md §1.1.
  const info = useCleanerStatus();
  const [page, setPage] = useState<SourcesPage | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(() => {
    fetchSources()
      .then((next) => { setPage(next); setError(null); })
      .catch(() => setError("Couldn't read the source registry — see the gateway log."));
  }, []);
  useEffect(load, [load]);

  // ONLY ACTIVE SOURCES ARE SHOWN HERE, and there is no switch.
  //
  // Standing up a connector that is not already running is a dev-install job — it needs a base URL, a host
  // policy, credentials in the environment and usually a gateway restart — and it belongs in the operator
  // terminal, with the rest of the install surface. Listing the unbuilt providers here offered a button that
  // led to a refusal, and listing the merely-available ones invited a change this surface cannot finish.
  //
  // This is an AFFORDANCE decision, not a boundary: /api/v1/admin/sources still accepts the write from either
  // client, because the TUI is a second client of one validator and one store, never a second implementation.
  const activeByKind = (kind: string) =>
    page?.sources.filter((source) => source.kind === kind && source.active) ?? [];
  const activeCount = page?.sources.filter((source) => source.active).length ?? 0;
  // Derived from the providers themselves rather than fetched again: each carries the host suffixes its
  // connector may contact, so this list is right by construction instead of by a second endpoint agreeing.
  //
  // DELIBERATELY NOT narrowed to the active ones, even though the card above now is. The allow-list is
  // compiled into the cleaner's host policy and does not shrink when a source is switched off, so filtering
  // this to active sources would understate what the gateway can reach — the same defect that had the posture
  // card reporting the compiled default after remote locations widened it.
  const reachableHosts = Array.from(
    new Set((page?.sources ?? []).flatMap((source) => source.host_suffixes))
  ).sort();
  const groups = [
    { kind: "document", title: "Documents", blurb: "Manuals and procedures. The only kind that owns figures." },
    { kind: "case", title: "Tickets and cases", blurb: "Every ticketing system is the same kind, so they share every retrieval rule — only the fetch differs." },
    { kind: "email", title: "Correspondence", blurb: "Reached only when the primary corpus refuses, and cited with its own provenance note." }
  ];

  return (
    <div className="admin-bento">
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Providers</h3>
        <p className="admin-card-sub">
          Which providers are switched ON for ingest. This is a declaration about the next ingest, not a
          measurement of the corpus — what the corpus actually holds is measured at the Corpus stage below,
          and the two can legitimately differ. Switching a provider on or off is a dev-install step (base
          URL, host policy, credentials in the environment, usually a gateway restart), so it lives in the
          operator terminal (<code className="settings-mono">make tui</code>, Sources pane), not here.
        </p>
        {error ? <p className="admin-note-box">{error}</p> : null}
        {!page ? (
          <p className="admin-card-loading">Reading the source registry…</p>
        ) : activeCount === 0 ? (
          <p className="admin-note-box">
            No provider is switched on, so no source is declared for the next ingest. This does NOT mean the
            corpus is empty — it keeps serving whatever it already holds, which the Corpus stage measures.
            Switch one on in the operator terminal: <code className="settings-mono">make tui</code>, then the
            Sources pane.
          </p>
        ) : (
          groups
            .filter((group) => activeByKind(group.kind).length > 0)
            .map((group) => (
              <div key={group.kind}>
                <h4 className="admin-card-title">{group.title}</h4>
                <p className="admin-card-hint">{group.blurb}</p>
                <ul className="admin-root-list">
                  {activeByKind(group.kind).map((source) => (
                    <li key={source.id}>
                      <span className="admin-status-pip is-ok" aria-hidden="true" />
                      <div>
                        <div>
                          <span className="settings-mono">{source.id}</span>
                          {" · active"}
                          {source.self_hosted ? " · self-hosted" : null}
                        </div>
                        <div className="admin-card-hint">writes {source.chunk_sources.join(", ")}</div>
                        {source.base_url ? (
                          <div className="admin-card-hint settings-mono">{source.base_url}</div>
                        ) : null}
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
            ))
        )}
      </section>
      <section className="admin-card">
        <h3 className="admin-card-title">Salesforce</h3>
        <div className="admin-status-line">
          <span className="admin-status-pip is-ok" aria-hidden="true" />
          <span className="settings-mono">
            {info?.capabilities?.salesforce_mode?.toLowerCase().replace(/_/g, " ") ?? "read only"}
          </span>
        </div>
        <p className="admin-card-sub">Service Cloud case extraction is GET/SELECT only — zero write operations.</p>
      </section>
      <section className="admin-card">
        <h3 className="admin-card-title">Microsoft 365</h3>
        <div className="admin-status-line">
          <span className="admin-status-pip is-ok" aria-hidden="true" />
          <span className="settings-mono">
            {info?.capabilities?.processing?.toLowerCase().replace(/_/g, " ") ?? "—"}
          </span>
        </div>
        <p className="admin-card-sub">
          SharePoint / OneDrive documents are pulled read-only via the cleaner&rsquo;s Graph reader.
        </p>
      </section>
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">How these connectors hold credentials</h3>
        <p className="admin-card-sub">
          They do not. Neither connector stores a credential: an access token is supplied with each
          request and never persisted, and the host is checked against an allow-list <em>before</em> the
          token is attached — so a caller-supplied URL cannot send it somewhere else.
        </p>
        <dl className="admin-kv admin-kv--rows">
          <div>
            <dt>Reachable hosts</dt>
            <dd className="settings-mono">{reachableHosts.length > 0 ? reachableHosts.join(", ") : "—"}</dd>
          </div>
        </dl>
        <p className="admin-card-hint">
          Anything outside that list is refused, including an IP literal or a loopback address.
        </p>
      </section>
    </div>
  );
}

// sourceCountOf accepts either payload shape. A gateway older than the chunks/docs split sends a bare chunk
// count, and reading `.chunks` off a number is undefined — which crashed the Corpus card and, with it, the
// whole Content page. An older gateway therefore reports chunks only, with docs 0 meaning "not measured",
// which is exactly how a current gateway reports a snapshot that has no doc_id column.
function sourceCountOf(count: SourceCount | number): SourceCount {
  return typeof count === "number" ? { chunks: count, docs: 0 } : count;
}

// CorpusCard — the last stage of the Content pipeline: what answers are actually grounded in.
//
// WHY THIS IS ONE CARD AND NOT TWO. There were two, on two tabs: "Corpus (SQLite)" on Document cleaner and
// "Corpora" on DB health. Both called fetchCorpora, and both printed the primary's chunk count, dimension,
// embedding model, size and resolved path — the same facts twice, framed differently. Merged, the registry
// states each corpus once and the per-source breakdown, which is the only thing the cleaner's copy added,
// sits beneath it. See Docs/design/ux/admin-plane-information-architecture.md §1.1 and §1.5.
//
// The breakdown is deliberately NOT a "Chunks" total beside the per-source counts: the list above already
// gives each corpus its total, and the same number in two places on one card is the defect this merge fixes.
function CorpusCard(props: { page: CorporaPage | null; error: string | null; onRefresh: () => void }) {
  const { page, error, onRefresh } = props;
  const serving = page?.corpora.filter((corpus) => corpus.role !== "inactive") ?? [];
  const allServingAvailable = serving.length > 0 && serving.every((corpus) => corpus.available);
  const primary = page?.corpora.find((corpus) => corpus.role === "primary");
  const composition = primary?.available
    ? Object.entries(primary.sources)
        .map(([label, count]) => [label, sourceCountOf(count)] as const)
        .sort((a, b) => b[1].chunks - a[1].chunks)
    : [];
  return (
    <section className="admin-card admin-card--wide">
      <div className="admin-card-head">
        <h3 className="admin-card-title">Registered corpora</h3>
        {page ? (
          <span className="admin-status-line">
            <span
              className={`admin-status-pip ${allServingAvailable ? "is-ok" : "is-warn"}`}
              aria-hidden="true"
            />
            {allServingAvailable
              ? "serving"
              : serving.length === 0
                ? "none registered"
                : "a serving corpus is unavailable"}
          </span>
        ) : null}
        <button type="button" className="admin-refresh" onClick={onRefresh} aria-label="Re-probe corpora">
          <RotateCcw size={14} /> Refresh
        </button>
      </div>
      <p className="admin-card-sub">
        The snapshots this gateway loads at boot, probed now. SQLite is the one format end to end — the Go
        ingest writes it and the gateway reads it, with no export step and no second database. Queries are
        embedded with <span className="settings-mono">{page?.embed_model || "—"}</span>; a corpus built with a
        different model cannot serve, because one latent space cannot be searched with another's vectors.
      </p>
      {error ? (
        <p className="admin-note-box">{error}</p>
      ) : !page ? (
        <p className="admin-card-loading">Probing corpora…</p>
      ) : page.corpora.length === 0 ? (
        <p className="admin-note-box">
          No corpora registered. The registry seeds itself from the configured snapshot paths on first boot,
          so an empty registry means neither was set.
        </p>
      ) : (
        <ul className="admin-root-list">
          {page.corpora.map((corpus) => (
            <li key={corpus.id}>
              <span
                className={`admin-status-pip ${corpus.available ? "is-ok" : "is-warn"}`}
                aria-hidden="true"
              />
              <div>
                <div>
                  <span className="settings-mono">{corpus.id}</span> · {corpus.role} · {corpus.kind}
                  {corpus.available ? null : <> · {corpus.reason}</>}
                </div>
                <div className="admin-card-hint">
                  {corpus.available
                    ? `${corpus.chunks.toLocaleString()} chunks · dim ${corpus.dim} · ${corpus.embedding_model} · ${gigabytes(corpus.size_bytes)}`
                    : corpus.detail}
                </div>
                <div className="admin-card-hint settings-mono">{corpus.resolved_path || corpus.path}</div>
              </div>
            </li>
          ))}
        </ul>
      )}
      {page && !primary ? (
        <p className="admin-note-box">
          No primary corpus is registered, so chat has nothing to ground an answer in.
        </p>
      ) : null}
      {composition.length > 0 ? (
        <>
          <h4 className="admin-card-title">What the primary holds, by source</h4>
          <p className="admin-card-hint">
            Read from the corpus's own source labels, so it reports whatever this corpus contains rather than
            a fixed list of categories.
          </p>
          {/*
            TWO NUMBERS PER ROW, both labelled. This was a metric row of bare totals under the source name, and
            the totals were CHUNK counts: "315" under "salesforce.case" for a corpus holding 128 cases, "2,875"
            under "document" for 294 documents. A single number cannot be labelled well enough to say which it
            is, so the row states both and names each.
          */}
          <dl className="admin-kv admin-kv--rows">
            {composition.map(([label, count]) => (
              <div key={label}>
                <dt className="settings-mono">{label}</dt>
                <dd>
                  {count.docs > 0 ? (
                    <>
                      {count.docs.toLocaleString()} {count.docs === 1 ? "document" : "documents"}
                      {" · "}
                    </>
                  ) : null}
                  {count.chunks.toLocaleString()} {count.chunks === 1 ? "chunk" : "chunks"}
                </dd>
              </div>
            ))}
          </dl>
          <p className="admin-card-hint">
            A document is split into several chunks for retrieval, so the two differ — retrieval searches
            chunks, while &ldquo;how much is in here&rdquo; is usually the document count.
          </p>
        </>
      ) : null}
      {page ? (
        <p className="admin-card-hint">
          Corpus root <span className="settings-mono">{page.root}</span>. Ingest store: {page.ingest_store}
        </p>
      ) : null}
    </section>
  );
}

// SessionsStoreSection — the gateway's own database, measured. Formerly half of DB health; the other half was
// a second copy of the corpus card, which now lives once at the end of the Content pipeline.
function SessionsStoreSection() {
  const [store, setStore] = useState<AdminStoreStats | null>(null);
  useEffect(() => {
    fetchAdminDB()
      .then((page) => setStore(page.store))
      .catch(() => setStore(null));
  }, []);
  return (
    <div className="admin-bento">
      <section className="admin-card">
        <h3 className="admin-card-title">Sessions store</h3>
        <p className="admin-card-sub">
          The one database the gateway owns: chats, roles and instance settings. Size includes the WAL,
          where a WAL-mode database keeps recent writes.
        </p>
        {store ? (
          <>
            <div className="admin-metric-row">
              <Metric value={store.sessions} label="Chats" />
              <Metric value={store.messages} label="Messages" />
              <Metric value={store.cold_archives} label="Cold archives" />
            </div>
            <dl className="admin-kv admin-kv--rows">
              <div>
                <dt>On disk</dt>
                <dd className="settings-mono">{gigabytes(store.size_bytes)}</dd>
              </div>
              <div>
                <dt>Archived / compressed</dt>
                <dd className="settings-mono">
                  {store.archived} / {store.compressed}
                </dd>
              </div>
              <div>
                <dt>Roles / saved settings</dt>
                <dd className="settings-mono">
                  {store.roles} / {store.settings}
                </dd>
              </div>
              <div>
                <dt>Path</dt>
                <dd className="settings-mono">{store.path}</dd>
              </div>
            </dl>
          </>
        ) : (
          <p className="admin-note-box">
            Could not read the session store. Chat answers do not need it, but history is not being saved
            and every admin route will refuse.
          </p>
        )}
      </section>
    </div>
  );
}

function gigabytes(bytes: number): string {
  if (!bytes || bytes <= 0) {
    return "—";
  }
  return `${(bytes / 1e9).toFixed(2)} GB`;
}

function ModelsSection() {
  const [page, setPage] = useState<AdminModelsPage | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    fetchAdminModels()
      .then(setPage)
      .catch(() => setFailed(true));
  }, []);

  if (failed) {
    return (
      <div className="admin-bento">
        <section className="admin-card admin-card--wide">
          <h3 className="admin-card-title">Models</h3>
          <p className="admin-note-box">Could not read model health from the gateway.</p>
        </section>
      </div>
    );
  }
  if (!page) {
    return (
      <div className="admin-bento">
        <section className="admin-card admin-card--wide">
          <p className="admin-card-loading">Reading model health…</p>
        </section>
      </div>
    );
  }

  return (
    <div className="admin-bento">
      <section className="admin-card admin-card--wide">
        <div className="admin-card-head">
          <h3 className="admin-card-title">Model roles</h3>
          <span className="admin-status-line">
            <span className={`admin-status-pip ${page.ollama_reachable ? "is-ok" : "is-muted"}`} aria-hidden="true" />
            {page.ollama_reachable ? "ollama reachable" : "ollama unreachable"}
          </span>
        </div>
        {page.error ? <p className="admin-note-box">{page.error}</p> : null}
        <ul className="admin-root-list">
          {page.roles.map((role) => (
            <li key={role.role}>
              <span
                className={`admin-status-pip ${role.loaded ? "is-ok" : "is-muted"}`}
                aria-hidden="true"
              />
              <span>
                <span className="settings-mono">{role.role}</span>{" "}
                <span className="admin-val-muted settings-mono">{role.model || "—"}</span>
                <br />
                <span className="admin-card-hint">
                  {role.configured
                    ? `${gigabytes(role.on_disk_bytes)} on disk · ${
                        role.loaded ? `${gigabytes(role.reported_bytes)} held` : "not loaded"
                      }${role.context_length ? ` · ctx ${role.context_length.toLocaleString()}` : ""}${
                        role.expires_in_seconds ? ` · evicts in ${role.expires_in_seconds}s` : ""
                      }`
                    : "not configured"}
                </span>
                {role.note ? (
                  <>
                    <br />
                    <span className="admin-card-hint">{role.note}</span>
                  </>
                ) : null}
              </span>
            </li>
          ))}
        </ul>
      </section>

      <section className="admin-card">
        <h3 className="admin-card-title">Resident now</h3>
        <p className="admin-card-sub">
          Everything Ollama currently holds, heaviest first — including models another process on this
          host loaded, because they compete for the same memory.
        </p>
        {page.resident.length === 0 ? (
          <p className="admin-note-box">No model is loaded. The first question will pay the load cost.</p>
        ) : (
          <ul className="admin-root-list">
            {page.resident.map((model) => (
              <li key={model.model}>
                <span className="admin-status-pip is-ok" aria-hidden="true" />
                <span>
                  <span className="settings-mono">{model.model}</span>{" "}
                  {model.used_by_patronus ? null : <span className="admin-chip">another process</span>}
                  <br />
                  <span className="admin-card-hint">
                    {gigabytes(model.reported_bytes)} held
                    {model.context_length ? ` · ctx ${model.context_length.toLocaleString()}` : ""}
                    {model.expires_in_seconds ? ` · evicts in ${model.expires_in_seconds}s` : ""}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Memory</h3>
        <dl className="admin-kv admin-kv--rows">
          <div>
            <dt>Models — as Ollama accounts for it</dt>
            <dd className="settings-mono">
              {gigabytes(page.memory.models_reported_bytes)}
              {page.memory.share_percent ? (
                <span className="admin-val-muted"> · {page.memory.share_percent.toFixed(1)}% of this machine</span>
              ) : null}
            </dd>
          </div>
          <div>
            <dt>Gateway — measured</dt>
            <dd className="settings-mono">
              {gigabytes(page.memory.gateway_heap_bytes)} heap · {gigabytes(page.memory.gateway_sys_bytes)} reserved
            </dd>
          </div>
          <div>
            <dt>This machine — measured</dt>
            <dd className="settings-mono">
              {page.memory.host_total_known ? gigabytes(page.memory.host_total_bytes) : "unknown on this platform"}
            </dd>
          </div>
        </dl>
        <p className="admin-card-hint">{page.memory.note}</p>
        <p className="admin-card-hint">
          For the operating system&rsquo;s own figure rather than Ollama&rsquo;s, the observability daemon
          samples real RSS and reports it as <span className="settings-mono">process.memory</span> events:{" "}
          <code className="settings-mono">make obs-tail</code>
        </p>
      </section>
    </div>
  );
}

// --- Access and Deployment --------------------------------------------------

// PERMISSION_LABELS turns the stored permission string into something an operator can act on.
// `settings.manage` and `settings.instance` are the reason this map exists: their names are nearly
// identical and their scopes are not — one is the engineer's OWN preferences, the other is the whole
// deployment's configuration. The raw string is the fallback, so a permission added to the gateway still
// renders here instead of vanishing from the matrix.
const PERMISSION_LABELS: Record<string, string> = {
  "admin.access": "Reach the Admin surface (includes the operator shell)",
  "cleaner.run": "Run the document cleaner and re-ingest",
  "roles.manage": "Create and edit roles",
  "settings.manage": "Change their OWN profile and preferences",
  "settings.instance": "Change instance-wide gateway settings",
  "chat.use": "Use the chat surface",
  "entity.disclose": "Open entity disclosure panels",
  "corpus.manage": "Register and activate corpora"
};

function AccountsSection() {
  const [page, setPage] = useState<AdminRolesPage | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const [draft, setDraft] = useState<Record<string, string[]>>({});
  const [newName, setNewName] = useState("");

  const load = useCallback(() => {
    fetchAdminRoles()
      .then((next) => {
        setPage(next);
        setDraft({});
      })
      .catch(() => setError("Could not read the role catalog from the gateway."));
  }, []);
  useEffect(load, [load]);

  const run = (key: string, action: () => Promise<void>) => {
    setBusy(key);
    setError("");
    action()
      .then(load)
      .catch((cause: Error) => setError(cause.message))
      .finally(() => setBusy(""));
  };

  const permissionsFor = (role: AdminRole) => draft[role.name] ?? role.permissions;
  const toggle = (role: AdminRole, permission: string) => {
    const current = permissionsFor(role);
    const next = current.includes(permission)
      ? current.filter((held) => held !== permission)
      : [...current, permission];
    setDraft((all) => ({ ...all, [role.name]: next }));
  };

  if (!page) {
    return (
      <div className="admin-bento">
        <section className="admin-card admin-card--wide">
          <h3 className="admin-card-title">Roles &amp; permissions</h3>
          {error ? <p className="admin-note-box">{error}</p> : <p className="admin-card-loading">Reading roles…</p>}
        </section>
      </div>
    );
  }

  return (
    <div className="admin-bento">
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Roles &amp; permissions</h3>
        <p className="admin-card-sub">
          A role is a named permission set. Built-in roles are owned by the gateway and re-asserted on
          every boot, so they are shown read-only here rather than offering edits the API would refuse.
        </p>
        {error ? <p className="admin-note-box">{error}</p> : null}

        {page.roles.map((role) => {
          const held = permissionsFor(role);
          const changed = draft[role.name] !== undefined;
          return (
            <fieldset className="settings-fieldset" key={role.name}>
              <legend className="settings-legend">
                {role.name}
                {role.builtin ? <span className="admin-chip">built-in</span> : null}
              </legend>
              <div className="settings-fields">
                {page.permissions.map((permission) => (
                  <label className="settings-switch" key={permission}>
                    <input
                      type="checkbox"
                      checked={held.includes(permission)}
                      disabled={role.builtin || busy === role.name}
                      onChange={() => toggle(role, permission)}
                    />
                    <span className="settings-switch-label">
                      {PERMISSION_LABELS[permission] ?? permission}{" "}
                      <span className="settings-mono admin-val-muted">{permission}</span>
                    </span>
                  </label>
                ))}
              </div>
              {role.builtin ? (
                <p className="admin-card-hint">
                  Owned by the gateway — editing or deleting it is refused, so an operator cannot remove
                  the role that grants their own access.
                </p>
              ) : (
                <div className="admin-reingest-row">
                  <button
                    type="button"
                    className="admin-action-btn"
                    disabled={!changed || busy === role.name}
                    onClick={() => run(role.name, () => updateAdminRole(role.name, held))}
                  >
                    Save permissions
                  </button>
                  <button
                    type="button"
                    className="admin-ghost-btn"
                    disabled={busy === role.name}
                    onClick={() => run(role.name, () => deleteAdminRole(role.name))}
                  >
                    Delete role
                  </button>
                </div>
              )}
            </fieldset>
          );
        })}
      </section>

      <section className="admin-card">
        <h3 className="admin-card-title">New role</h3>
        <div className="settings-field">
          <label className="settings-label" htmlFor="new-role-name">
            Role name
          </label>
          <div className="admin-reingest-row">
            <input
              id="new-role-name"
              className="settings-input"
              type="text"
              value={newName}
              disabled={busy === "__new"}
              onChange={(event) => setNewName(event.target.value)}
            />
            <button
              type="button"
              className="admin-action-btn"
              disabled={newName.trim() === "" || busy === "__new"}
              onClick={() =>
                run("__new", () =>
                  createAdminRole(newName.trim(), []).then(() => {
                    setNewName("");
                  })
                )
              }
            >
              Create
            </button>
          </div>
          <p className="admin-card-hint">
            Created with no permissions; tick what it may do, then save. Reserved names (Admin, User) are
            refused.
          </p>
        </div>
      </section>

      {/* The "Assigning people" placeholder that stood here said the directory was "genuinely not
          built" and explained that the gateway mapped an elevated session to Admin and everything else
          to User. Both halves are now false, so the card is replaced rather than reworded — leaving a
          statement that the thing below it does not exist would be an overclaim in reverse. */}
      <UserDirectoryCard roles={page.roles.map((role) => role.name)} />
    </div>
  );
}

// The deployment floors the Security posture card on this page already states, each with its value AND what
// it means. They are dropped from the locked-floor list below so a fact appears once; the card cites their env
// var in their place. pkg/config's TestLockedSettings_CoversEveryFloorThePostureCardCites pins the join, so
// renaming a key there fails a Go test rather than quietly emptying a card row.
const POSTURE_OWNED_FLOORS = ["network_zone", "bind_address", "admin_trusted_cidrs", "audience"];

// groupLockedByReason turns the flat floor list into sections keyed by the SHARED lock reason, in the order
// the gateway sent them, so the surface prints that sentence once per group instead of once per row. Fourteen
// rows each repeating the same clause is what made this card unreadable.
function groupLockedByReason(locked: AdminLockedSetting[]): { reason: string; rows: AdminLockedSetting[] }[] {
  const groups: { reason: string; rows: AdminLockedSetting[] }[] = [];
  for (const row of locked) {
    const existing = groups.find((group) => group.reason === row.reason);
    if (existing) existing.rows.push(row);
    else groups.push({ reason: row.reason, rows: [row] });
  }
  return groups;
}

// DeploymentSection answers "how is this configured?", and holds nothing that is merely measured — the
// cleaner/Ollama runtime card it used to carry moved to Runtime and the Cleaners stage, which is what keeps
// the Runtime/Deployment split meaningful rather than two tabs of mixed facts.
function DeploymentSection() {
  // MERGED FROM Monitoring. Both sections fetched fetchAdminSettings and rendered different halves of one
  // payload in two tabs — posture here, settings there — so an operator asking "how is this deployed?" had
  // to visit both and join them up. One section, one fetch, one answer. See
  // Docs/design/ux/admin-plane-information-architecture.md §1.1.
  const [page, setPage] = useState<AdminSettingsPage | null>(null);
  const [error, setError] = useState<string>("");
  const [busy, setBusy] = useState<string>("");
  const [drafts, setDrafts] = useState<Record<string, string>>({});

  useEffect(() => {
    fetchAdminSettings()
      .then(setPage)
      .catch(() => setError("Could not read the settings — the gateway may be unreachable."));
  }, []);

  // A write returns the WHOLE page, so the surface never has to infer what the change did.
  const write = (key: string, run: () => Promise<AdminSettingsPage>) => {
    setBusy(key);
    setError("");
    run()
      .then((next) => {
        setPage(next);
        setDrafts((current) => {
          const { [key]: _removed, ...rest } = current;
          return rest;
        });
      })
      .catch((cause: Error) => setError(cause.message))
      .finally(() => setBusy(""));
  };

  if (error && !page) {
    return (
      <div className="admin-bento">
        <section className="admin-card admin-card--wide">
          <p className="admin-note-box">{error}</p>
        </section>
      </div>
    );
  }
  if (!page) {
    return (
      <div className="admin-bento">
        <section className="admin-card admin-card--wide">
          <p className="admin-card-loading">Reading configuration…</p>
        </section>
      </div>
    );
  }

  // Bound locally so the posture cards read exactly as they did in the section they came from. Rewriting
  // every reference during the merge is how a lift silently changes behaviour.
  const posture = page.posture;
  const loopbackOnly = posture?.admin_reach === "loopback only";
  // Four of the locked floors were printed twice on this page: once here as measured posture, once below as
  // a locked row naming the env var. The card is the better home — it shows the value AND what it means — so
  // it now cites the env var too, taken from the locked list rather than spelled out here, and the list drops
  // these keys. Mirrored by TestLockedSettings_CoversEveryFloorThePostureCardCites in pkg/config.
  const envOf = (key: string) => page.locked.find((locked) => locked.key === key)?.env_var;
  const rows: { label: string; value: string; env?: string; tone?: "ok" | "muted" }[] = posture
    ? [
        { label: "Network zone", value: posture.network_zone, env: envOf("network_zone"), tone: posture.network_zone === "strict" ? "ok" : "muted" },
        { label: "Bound to", value: posture.bind_address, env: envOf("bind_address"), tone: posture.bind_address.startsWith("127.") ? "ok" : "muted" },
        { label: "Admin reachable from", value: posture.admin_reach, env: envOf("admin_trusted_cidrs"), tone: loopbackOnly ? "ok" : "muted" },
        {
          label: "Contact PII in answers",
          value: posture.contact_pii_redacted ? `redacted (audience: ${posture.audience})` : `SHOWN (audience: ${posture.audience})`,
          env: envOf("audience"),
          tone: posture.contact_pii_redacted ? "ok" : "muted"
        },
        // Derived from the fetch-host allowlist rather than set by one variable, so it names none.
        { label: "Answer-path egress", value: posture.answer_path_egress, tone: "ok" }
      ]
    : [];

  // Hide a duplicate only while the card that carries it actually rendered. With no posture payload that card
  // is a "Reading posture…" line, and silently dropping four security floors reads as "they do not exist" —
  // worse than printing them twice.
  const postureOwned = new Set(posture ? POSTURE_OWNED_FLOORS : []);
  const lockedGroups = groupLockedByReason(page.locked.filter((locked) => !postureOwned.has(locked.key)));


  return (
    <div className="admin-bento">
      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Security posture</h3>
        <p className="admin-card-sub">
          Read from the running configuration on every load, not asserted here.
        </p>
        {posture ? (
          <>
            <dl className="admin-kv admin-kv--rows">
              {rows.map((r) => (
                <div key={r.label}>
                  <dt>
                    {r.label}
                    {r.env ? <span className="admin-env-var settings-mono">{r.env}</span> : null}
                  </dt>
                  <dd className={r.tone === "ok" ? "admin-val-ok" : "admin-val-muted"}>{r.value}</dd>
                </div>
              ))}
            </dl>
            <p className="admin-card-hint">
              Answering makes no cloud call. The document cleaner can reach these hosts when an operator
              runs it, which is why the claim above is scoped to the answer path:{" "}
              <span className="settings-mono">{posture.source_fetch_hosts.join(", ")}</span>
            </p>
          </>
        ) : (
          <p className="admin-card-loading">Reading posture…</p>
        )}
      </section>

      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Operator settings</h3>
        <p className="admin-card-sub">
          Saved here and applied at the next gateway restart — nothing on this page reconfigures a running
          retrieval path, so each control shows what is saved and what is currently running.
        </p>
        {error ? <p className="admin-note-box">{error}</p> : null}
        {page.settings.map((setting) => {
          const draft = drafts[setting.key] ?? setting.value;
          const inputId = `setting-${setting.key}`;
          return (
            <div className="settings-field" key={setting.key}>
              <label className="settings-label" htmlFor={inputId}>
                {setting.label}
              </label>
              <div className="admin-reingest-row">
                <input
                  id={inputId}
                  className="settings-input"
                  type="text"
                  inputMode="numeric"
                  value={draft}
                  disabled={busy === setting.key}
                  onChange={(event) =>
                    setDrafts((current) => ({ ...current, [setting.key]: event.target.value }))
                  }
                />
                <button
                  type="button"
                  className="admin-action-btn"
                  disabled={busy === setting.key || draft === setting.value}
                  onClick={() => write(setting.key, () => saveAdminSetting(setting.key, draft))}
                >
                  Save
                </button>
                <button
                  type="button"
                  className="admin-ghost-btn"
                  disabled={busy === setting.key || setting.source !== "admin"}
                  onClick={() => write(setting.key, () => resetAdminSetting(setting.key))}
                >
                  Reset
                </button>
              </div>
              {setting.source !== "admin" ? (
                <p className="admin-card-hint">
                  Nothing to reset — this value comes from the {setting.source === "env" ? "environment" : "built-in default"}.
                </p>
              ) : null}
              <dl className="admin-kv admin-kv--rows">
                <div>
                  <dt>Running now</dt>
                  <dd className="settings-mono">{setting.running_value}</dd>
                </div>
                <div>
                  <dt>Source</dt>
                  <dd className="settings-mono">{setting.source}</dd>
                </div>
              </dl>
              {setting.restart_required ? (
                <p className="admin-card-hint">
                  Saved as <span className="settings-mono">{setting.value}</span>, still running{" "}
                  <span className="settings-mono">{setting.running_value}</span> — restart the gateway to
                  apply it.
                </p>
              ) : null}
              {setting.state === "failed" && setting.detail ? (
                <p className="admin-note-box">{setting.detail}</p>
              ) : null}
            </div>
          );
        })}
      </section>

      <section className="admin-card admin-card--wide">
        <h3 className="admin-card-title">Locked by deployment</h3>
        <p className="admin-card-sub">
          Set in the environment and deliberately unreachable from here — the Admin surface hosts a real
          shell, so it must not also hold the switches for its own protections. The security posture above
          covers the network and audience floors; these are the rest.
        </p>
        {lockedGroups.map((group) => (
          <div className="admin-locked-group" key={group.reason}>
            <p className="admin-locked-why">{group.reason}</p>
            <dl className="admin-locked-list">
              {group.rows.map((locked) => (
                <div className="admin-locked-row" key={locked.key}>
                  <dt>
                    {locked.label}
                    <span className="admin-env-var settings-mono">{locked.env_var}</span>
                  </dt>
                  <dd>
                    <span
                      className={`admin-locked-value ${locked.secret ? "admin-val-muted" : "settings-mono"}`}
                    >
                      {locked.value || "—"}
                    </span>
                    {locked.note ? <span className="admin-locked-note">{locked.note}</span> : null}
                  </dd>
                </div>
              ))}
            </dl>
          </div>
        ))}
      </section>
    </div>
  );
}

// --- small viz primitives ---------------------------------------------------

function Metric(props: { value: number; label: string }) {
  return (
    <div className="admin-metric">
      <div className="admin-metric-value">{props.value.toLocaleString()}</div>
      <div className="admin-metric-label">{props.label}</div>
    </div>
  );
}




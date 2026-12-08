// UserSettingsSheet — the FSE User Settings surface, a header-anchored reveal dropdown rendered from
// the profile avatar (shares the `.header-reveal` card chrome + motion with the command search).
//
// BUSINESS PURPOSE: Let the field engineer manage their profile, session cache, memory preferences,
// and bulk-manage chat threads, wired to the gateway's hardened /api/v1/user/* routes.
// CRITICALITY: MEDIUM - user-facing settings surface; no privileged/admin controls live here.
// DEPENDENCIES: api.ts (fetch/update/purge/bulk), types.ts (wire shapes), icons.tsx. Escape-to-close
// is owned by App's global handler (documented close order); this card closes on outside-click, moves
// focus to its heading on open, and the invoker (the avatar) restores focus on close.
import { useEffect, useMemo, useRef, useState } from "react";
import type React from "react";

import {
  bulkThreadAction,
  fetchUserSettings,
  logout,
  purgeUserCache,
  updateUserSettings
} from "./api";
import { Archive, Cog, Download, LockClosed, Trash2, X } from "./icons";
import type {
  BulkThreadActionKind,
  CacheRetention,
  ChatThreadMetadata,
  EntityDisclosureLevel,
  ExportedThread,
  UserSettings
} from "./types";

type Tab = "profile" | "cache" | "memory" | "threads";
type SaveState = "idle" | "saving" | "saved" | "error";

const TABS: { id: Tab; label: string }[] = [
  { id: "profile", label: "Profile" },
  { id: "cache", label: "Session cache" },
  { id: "memory", label: "Memory" },
  { id: "threads", label: "Threads" }
];

const RETENTIONS: { value: CacheRetention; label: string }[] = [
  { value: "24h", label: "24 hours" },
  { value: "7d", label: "7 days" },
  { value: "never", label: "Never" }
];

// formatStamp renders an ISO instant as a compact local date-time for machine-value display.
function formatStamp(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

// downloadThreadsJSON hands the exported threads to the browser as a downloadable JSON file (the user's own
// chat data — a local save, nothing leaves the machine).
function downloadThreadsJSON(threads: ExportedThread[]) {
  const blob = new Blob([JSON.stringify(threads, null, 2)], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = "patronus-threads.json";
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export function UserSettingsSheet(props: {
  open: boolean;
  onClose: () => void;
  // The avatar button that opens this card. Outside-click ignores it so clicking the invoker while
  // open doesn't close-then-reopen in the same gesture.
  invokerRef?: React.RefObject<HTMLElement | null>;
}) {
  const { open, onClose, invokerRef } = props;
  const [tab, setTab] = useState<Tab>("profile");
  const [status, setStatus] = useState<"loading" | "ready" | "error">("loading");
  const [settings, setSettings] = useState<UserSettings | null>(null);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const cardRef = useRef<HTMLDivElement | null>(null);

  // Load fresh settings each time the sheet opens.
  useEffect(() => {
    if (!open) {
      return;
    }
    let cancelled = false;
    setStatus("loading");
    fetchUserSettings()
      .then((data) => {
        if (!cancelled) {
          setSettings(data);
          setStatus("ready");
        }
      })
      .catch(() => {
        if (!cancelled) {
          setStatus("error");
        }
      });
    return () => {
      cancelled = true;
    };
  }, [open]);

  // Move focus to the card heading on open (a11y: components.md focus management).
  useEffect(() => {
    if (open) {
      headingRef.current?.focus();
    }
  }, [open]);

  // Outside-click close: this card is not modal (no scrim), so close on a pointer-down outside the
  // card — but ignore the invoking avatar so opening it doesn't immediately close it. Scoped to
  // while-open and cleaned up on close/unmount.
  useEffect(() => {
    if (!open) {
      return;
    }
    function onPointerDown(event: MouseEvent) {
      const target = event.target as Node;
      const onInvoker = invokerRef?.current?.contains(target) ?? false;
      if (cardRef.current && !cardRef.current.contains(target) && !onInvoker) {
        onClose();
      }
    }
    document.addEventListener("mousedown", onPointerDown);
    return () => document.removeEventListener("mousedown", onPointerDown);
  }, [open, onClose, invokerRef]);

  if (!open) {
    return null;
  }

  return (
    <div
      className="header-reveal header-reveal-settings"
      role="dialog"
      aria-labelledby="settings-heading"
      ref={cardRef}
    >
      <header className="settings-head">
        <span className="settings-head-icon" aria-hidden="true">
          <Cog size={18} />
        </span>
        <h2 className="settings-heading" id="settings-heading" tabIndex={-1} ref={headingRef}>
          User settings
        </h2>
        <button type="button" className="settings-x" onClick={onClose} aria-label="Close settings">
          <X size={18} />
        </button>
      </header>

      <div className="settings-tabs" role="tablist" aria-label="Settings sections">
        {TABS.map((t) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            id={`settings-tab-${t.id}`}
            aria-selected={tab === t.id}
            aria-controls={`settings-panel-${t.id}`}
            className={`settings-tab ${tab === t.id ? "is-active" : ""}`}
            onClick={() => setTab(t.id)}
          >
            {t.label}
          </button>
        ))}
      </div>

      <div className="settings-body">
        {status === "loading" ? (
          <p className="settings-note" role="status">Loading your settings…</p>
        ) : status === "error" || !settings ? (
          <p className="settings-note settings-note-error" role="alert">
            Couldn’t load settings. The gateway may be offline — try again shortly.
          </p>
        ) : (
          <SettingsPanels tab={tab} settings={settings} onSettings={setSettings} />
        )}
      </div>

      <SignOutFooter />
    </div>
  );
}

// SignOutFooter is the ONLY way to end a session from the app.
//
// BUSINESS PURPOSE: there was no manual sign-out anywhere. The route (POST /api/v1/auth/logout) and the
// client call both existed, and the single caller was the forced-change-password screen's "Sign out
// instead" — so an ordinary signed-in engineer could not leave. On a shared bench machine that is the
// whole point of having accounts at all.
//
// It sits BESIDE the tab panels rather than inside one, because signing out is not a setting, and
// OUTSIDE the load/error gate above, because a gateway too unwell to serve settings is exactly when
// somebody wants out.
// CRITICALITY: HIGH (session hygiene). DEPENDS ON: api.logout.
function SignOutFooter() {
  const [state, setState] = useState<"idle" | "signing-out" | "error">("idle");
  const [error, setError] = useState("");

  const signOut = async () => {
    setState("signing-out");
    setError("");
    try {
      await logout();
    } catch (err) {
      // NOT swallowed and NOT followed by a reload. The cookie is HttpOnly, so a sign-out the gateway
      // never received leaves the session live — reloading here would show the sign-in screen and imply
      // the session had ended, which is the one lie this control must not tell.
      setState("error");
      setError(err instanceof Error ? err.message : "The sign-out did not complete.");
      return;
    }
    // The cookie is gone, so every route now answers 401; a reload hands the app to the auth screen
    // rather than leaving a signed-out shell holding the previous person's threads on screen.
    window.location.reload();
  };

  return (
    <footer className="settings-foot">
      <button
        type="button"
        className="settings-danger-soft"
        disabled={state === "signing-out"}
        onClick={() => void signOut()}
      >
        <LockClosed size={15} aria-hidden="true" />
        {state === "signing-out" ? "Signing out…" : "Sign out"}
      </button>
      <p className="settings-foot-hint">Ends this session on this machine.</p>
      {state === "error" ? (
        <p className="settings-note settings-note-error settings-foot-error" role="alert">
          {error} Try again.
        </p>
      ) : null}
    </footer>
  );
}

function SettingsPanels(props: {
  tab: Tab;
  settings: UserSettings;
  onSettings: (next: UserSettings) => void;
}) {
  const { tab, settings, onSettings } = props;
  return (
    <>
      {tab === "profile" && (
        <TabPanel id="profile">
          <ProfileTab settings={settings} onSettings={onSettings} />
        </TabPanel>
      )}
      {tab === "cache" && (
        <TabPanel id="cache">
          <CacheTab settings={settings} onSettings={onSettings} />
        </TabPanel>
      )}
      {tab === "memory" && (
        <TabPanel id="memory">
          <MemoryTab settings={settings} onSettings={onSettings} />
        </TabPanel>
      )}
      {tab === "threads" && (
        <TabPanel id="threads">
          <ThreadsTab settings={settings} onSettings={onSettings} />
        </TabPanel>
      )}
    </>
  );
}

function TabPanel(props: { id: Tab; children: React.ReactNode }) {
  return (
    <div role="tabpanel" id={`settings-panel-${props.id}`} aria-labelledby={`settings-tab-${props.id}`}>
      {props.children}
    </div>
  );
}

// SaveButton renders the save action + a polite status line shared by the editable tabs.
function SaveButton(props: { state: SaveState; onSave: () => void; label?: string }) {
  return (
    <div className="settings-actions">
      <button type="button" className="settings-save" onClick={props.onSave} disabled={props.state === "saving"}>
        {props.state === "saving" ? "Saving…" : props.label ?? "Save changes"}
      </button>
      <span className="settings-save-status" role="status" aria-live="polite">
        {props.state === "saved" ? "Saved" : props.state === "error" ? "Couldn’t save" : ""}
      </span>
    </div>
  );
}

// ProfileTab shows the engineer WHO THEY ARE and asks only for what the gateway cannot know.
//
// It used to present Name, Email and Role as empty editable boxes, saving them into a second identity
// record — so a signed-in engineer was asked to retype details the gateway already held, the operator
// directory showed different values, and customer email drafts were signed from whichever copy had been
// filled in. Name / Username / Email are now READ from the account and displayed, not asked for; the
// only writable fields are the two nobody else can supply.
function ProfileTab(props: { settings: UserSettings; onSettings: (s: UserSettings) => void }) {
  const identity = props.settings.profile;
  const [jobTitle, setJobTitle] = useState(identity.job_title);
  const [location, setLocation] = useState(identity.location);
  const [state, setState] = useState<SaveState>("idle");

  async function save() {
    setState("saving");
    try {
      const next = await updateUserSettings({ profile: { job_title: jobTitle, location } });
      props.onSettings({ ...props.settings, profile: next.profile });
      setState("saved");
    } catch {
      setState("error");
    }
  }

  return (
    <div className="settings-fields">
      <div className="settings-identity">
        <h3 className="settings-subhead">Your account</h3>
        <dl className="settings-identity-list">
          <div>
            <dt>Name</dt>
            <dd>{identity.display_name || "—"}</dd>
          </div>
          <div>
            <dt>Username</dt>
            <dd>{identity.username || "—"}</dd>
          </div>
          <div>
            <dt>Email</dt>
            <dd>{identity.email || "—"}</dd>
          </div>
        </dl>
        {/* Says WHERE, because a read-only field with no destination is a dead end. */}
        <p className="settings-hint">
          These come from your account and sign your customer email drafts. An administrator changes them
          in Operator › Access › People.
        </p>
      </div>
      <Field label="Job title" htmlFor="pf-job">
        <input id="pf-job" className="settings-input" value={jobTitle} placeholder="Field Service Engineer"
          onChange={(e) => setJobTitle(e.target.value)} />
      </Field>
      <Field label="Location" htmlFor="pf-location">
        <input id="pf-location" className="settings-input" value={location} placeholder="EMEA / POD-1"
          onChange={(e) => setLocation(e.target.value)} />
      </Field>
      <SaveButton state={state} onSave={() => void save()} />
    </div>
  );
}

function CacheTab(props: { settings: UserSettings; onSettings: (s: UserSettings) => void }) {
  const [cache, setCache] = useState(props.settings.cache);
  const [state, setState] = useState<SaveState>("idle");
  const [purging, setPurging] = useState(false);

  async function save() {
    setState("saving");
    try {
      const next = await updateUserSettings({ cache });
      props.onSettings({ ...props.settings, cache: next.cache });
      setState("saved");
    } catch {
      setState("error");
    }
  }

  async function purge() {
    setPurging(true);
    try {
      const res = await purgeUserCache();
      const nextCache = { ...cache, last_purged_at: res.last_purged_at };
      setCache(nextCache);
      props.onSettings({ ...props.settings, cache: nextCache });
    } catch {
      /* surfaced via the unchanged timestamp */
    } finally {
      setPurging(false);
    }
  }

  return (
    <div className="settings-fields">
      <Field label="Response cache cap (MB)" htmlFor="ca-mb" hint="0–8192 MB. Bounds the cached answers to repeated questions; saved case histories are untouched.">
        <input id="ca-mb" type="number" min={0} max={8192} className="settings-input settings-mono"
          value={cache.max_cache_mb}
          onChange={(e) => setCache({ ...cache, max_cache_mb: Number(e.target.value) })} />
      </Field>
      <fieldset className="settings-fieldset">
        <legend className="settings-legend">Retention policy</legend>
        <div className="settings-radios">
          {RETENTIONS.map((r) => (
            <label key={r.value} className="settings-radio">
              <input type="radio" name="retention" value={r.value}
                checked={cache.retention === r.value}
                onChange={() => setCache({ ...cache, retention: r.value })} />
              <span>{r.label}</span>
            </label>
          ))}
        </div>
      </fieldset>
      <div className="settings-purge">
        <div>
          <p className="settings-purge-title">Purge transient cache now</p>
          <p className="settings-hint">Last purged <span className="settings-mono">{formatStamp(cache.last_purged_at)}</span></p>
        </div>
        <button type="button" className="settings-danger-soft" onClick={() => void purge()} disabled={purging}>
          <Trash2 size={16} /> {purging ? "Purging…" : "Purge"}
        </button>
      </div>
      <SaveButton state={state} onSave={() => void save()} />
    </div>
  );
}

function MemoryTab(props: { settings: UserSettings; onSettings: (s: UserSettings) => void }) {
  const [memory, setMemory] = useState(props.settings.memory);
  const [state, setState] = useState<SaveState>("idle");

  async function save() {
    setState("saving");
    try {
      const next = await updateUserSettings({ memory });
      props.onSettings({ ...props.settings, memory: next.memory });
      setState("saved");
    } catch {
      setState("error");
    }
  }

  const levels: { value: EntityDisclosureLevel; label: string }[] = [
    { value: "full", label: "Full disclosure" },
    { value: "anonymized", label: "Anonymized client ID" }
  ];

  return (
    <div className="settings-fields">
      <label className="settings-switch">
        <input type="checkbox" checked={memory.semantic_memory_enabled}
          onChange={(e) => setMemory({ ...memory, semantic_memory_enabled: e.target.checked })} />
        <span className="settings-switch-label">Semantic response cache</span>
      </label>
      <p className="settings-hint">Reuse a cached answer for a repeated, near-identical question — instant, with no re-generation. Governed by the cap and retention on the Session cache tab.</p>

      <fieldset className="settings-fieldset">
        <legend className="settings-legend">Entity disclosure level</legend>
        <div className="settings-radios">
          {levels.map((l) => (
            <label key={l.value} className="settings-radio">
              <input type="radio" name="disclosure" value={l.value}
                checked={memory.entity_disclosure_level === l.value}
                onChange={() => setMemory({ ...memory, entity_disclosure_level: l.value })} />
              <span>{l.label}</span>
            </label>
          ))}
        </div>
        <p className="settings-hint">
          Saved as a preference. Anonymization is not yet applied to answers — this control is
          reserved until enforcement ships.
        </p>
      </fieldset>

      <Field label="Context window (tokens)" htmlFor="me-ctx" hint="1024–131072.">
        <input id="me-ctx" type="number" min={1024} max={131072} step={1024} className="settings-input settings-mono"
          value={memory.context_window_tokens}
          onChange={(e) => setMemory({ ...memory, context_window_tokens: Number(e.target.value) })} />
      </Field>
      <SaveButton state={state} onSave={() => void save()} />
    </div>
  );
}

function ThreadsTab(props: { settings: UserSettings; onSettings: (s: UserSettings) => void }) {
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [busy, setBusy] = useState(false);
  const threads = props.settings.threads;
  const allSelected = threads.length > 0 && selected.size === threads.length;

  function toggle(id: string) {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
    setConfirmDelete(false);
  }

  const selectedIds = useMemo(() => Array.from(selected), [selected]);

  async function run(action: BulkThreadActionKind) {
    if (selectedIds.length === 0) {
      return;
    }
    setBusy(true);
    try {
      const res = await bulkThreadAction(selectedIds, action);
      if (action === "export" && res.export && res.export.length > 0) {
        downloadThreadsJSON(res.export);
      }
      if (action === "delete" || action === "archive") {
        // Reflect the server's mutation locally: delete removes, archive flags.
        const affected = new Set(selectedIds);
        const nextThreads: ChatThreadMetadata[] =
          action === "delete"
            ? threads.filter((t) => !affected.has(t.id))
            : threads.map((t) => (affected.has(t.id) ? { ...t, is_archived: true } : t));
        props.onSettings({ ...props.settings, threads: nextThreads });
      }
      setSelected(new Set());
      setConfirmDelete(false);
    } catch {
      /* leave selection intact so the operator can retry */
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="settings-threads">
      <div className="settings-threads-head">
        <label className="settings-checkall">
          <input type="checkbox" checked={allSelected}
            onChange={() => setSelected(allSelected ? new Set() : new Set(threads.map((t) => t.id)))} />
          <span>{selected.size > 0 ? `${selected.size} selected` : "Select all"}</span>
        </label>
      </div>

      <ul className="settings-thread-list">
        {threads.length === 0 ? (
          <li className="settings-note">No chat threads yet.</li>
        ) : (
          threads.map((t) => (
            <li key={t.id} className="settings-thread">
              <label className="settings-thread-pick">
                <input type="checkbox" checked={selected.has(t.id)} onChange={() => toggle(t.id)} />
                <span className="settings-thread-title">
                  {t.title}
                  {t.is_archived ? <span className="settings-tag">Archived</span> : null}
                </span>
              </label>
              <span className="settings-thread-meta settings-mono">{t.message_count} msg</span>
            </li>
          ))
        )}
      </ul>

      <div className="settings-bulk">
        <button type="button" className="settings-bulk-btn" disabled={selected.size === 0 || busy}
          onClick={() => void run("archive")}>
          <Archive size={16} /> Archive
        </button>
        <button type="button" className="settings-bulk-btn" disabled={selected.size === 0 || busy}
          onClick={() => void run("export")}>
          <Download size={16} /> Export
        </button>
        {confirmDelete ? (
          <button type="button" className="settings-bulk-btn settings-bulk-danger" disabled={busy}
            onClick={() => void run("delete")}>
            <Trash2 size={16} /> Confirm delete ({selected.size})
          </button>
        ) : (
          <button type="button" className="settings-bulk-btn settings-bulk-danger" disabled={selected.size === 0 || busy}
            onClick={() => setConfirmDelete(true)}>
            <Trash2 size={16} /> Delete
          </button>
        )}
      </div>
    </div>
  );
}

function Field(props: { label: string; htmlFor: string; hint?: string; children: React.ReactNode }) {
  return (
    <div className="settings-field">
      <label className="settings-label" htmlFor={props.htmlFor}>{props.label}</label>
      {props.children}
      {props.hint ? <p className="settings-hint">{props.hint}</p> : null}
    </div>
  );
}

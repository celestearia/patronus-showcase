// Business Purpose: the FSE's chat surface and the app's single state owner. It holds the conversation
//   list and its server persistence, the active thread and its messages, the streaming generation
//   lifecycle, clarify prefetch, the Patronus share flow, and which surface (chat / admin) is mounted.
//   Everything it renders — thread, composer, rail, right panel — is a child that receives state as props.
// Criticality Level: [CRITICAL] — every answer an engineer reads passes through here. It must never render
//   an answer block it could not verify (see envelope.ts), never lose a thread on a reload, and never leave
//   a generation stuck with no way back.
// Interconnections & Dependencies: api.ts (/api/chat SSE, sessions, documents), envelope.ts (normalisation),
//   ThreadView / Composer / RightPanel / HistoryPanel (the rendering layers split out of this file),
//   AdminSurface, storage via the gateway. Upstream: the Go gateway; there is no direct model access here.
//
// SIZE NOTE: App() is ~1,870 lines and is a standing decomposition candidate (README §5). The rendering
// layers have already been lifted out; what remains is one orchestration whose hooks share too much state
// to split without inventing indirection. Add new display code to a child module, not to this file.

import {
  Archive,
  BookOpen,
  Check,
  ChevronRight,
  Copy,
  Crosshair,
  TableCells,
  Cube,
  Eye,
  EyeSlash,
  FileText,
  Info,
  Menu,
  Moon,
  PatronusMark,
  Pencil,
  Envelope,
  Plus,
  RotateCcw,
  ChevronDown,
  Cog,
  Send,
  SendBack,
  Share,
  ShieldCheck,
  Sparkles,
  Stop,
  Sun,
  Trash2,
  UserCircle,
  Warning,
  X
} from "./icons";
import { Fragment, memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type React from "react";
import {
  createGatewayChatSession,
  dismissChatSessionNotice,
  deleteChatSession,
  setChatSessionArchived,
  fetchAdminLauncher,
  onSessionLost,
  fetchChatSessionMessages,
  fetchChatSessionStatus,
  fetchEntityDisclosure,
  fetchGatewayHealth,
  fetchUserSettings,
  listGatewayChatSessions,
  streamChat,
  type GatewayChatMessage,
  type GatewayChatSessionListItem,
  type StreamEvent
} from "./api";
import type { RightPanelMode } from "./types";
import { RightPanel } from "./RightPanel";
import { Composer } from "./Composer";
import { EmptyThread, LotoGate, MessageBubble, answerPlainText } from "./ThreadView";
import { HistoryPanel, PatronusToast, SharePopover } from "./HistoryPanel";
import { UserGuide } from "./UserGuide";
import {
  canvasIdentity,
  canvasTitle,
  isRecord,
  normalizeCitations,
  normalizeEntities,
  normalizeStructuredAnswer,
  parseAnswerBlocks,
  tsvToMarkdownTable,
} from "./envelope";
import { UserSettingsSheet } from "./UserSettingsSheet";
import { isInjectionAttempt, pickWard } from "./easter";
import {
  COLLEAGUES,
  patronusToConversation,
  type Colleague,
  type IncomingPatronus
} from "./patronus";
import { AdminSurface } from "./AdminSurface";
import { initialSurface, reduceSurface, type SurfaceAction } from "./surfaces";
import { disclosures } from "./data";
import { DraftEmailCard } from "./DraftEmailCard";
import { ThoughtAccordion, demuxStreamingThought } from "./ThoughtAccordion";
import { CommandPalette } from "./CommandPalette";
import { GuidedTour, hasSeenTour } from "./GuidedTour";
import { CitationPopover } from "./CitationPopover";
import { ProcedureProgressBar, StepCheckbox } from "./FieldChecklist";
import { LexicalComposerInput, type LexicalComposerInputHandle } from "./LexicalComposerInput";
import { FigureReticleViewer, figureAssetUrl } from "./FigureReticleViewer";
import { Canvas } from "./Canvas";
import { reducePanels, type PanelState, type ViewportKind } from "./panels";
import { ANSWER_MODELS } from "./types";
import type {
  AnswerModel,
  AnswerVersion,
  CanvasDirective,
  ChatMessage,
  ChatTurn,
  Citation,
  Conversation,
  DisclosureData,
  EmailSourceMeta,
  EntityRef,
  Figure,
  GatewayChatSession,
  ScopedEntity,
  StructuredAnswer,
  StructuredAnswerBlock,
  Verbosity
} from "./types";
import { createClarifyPrefetch, PREFETCH_DISPOSED, type PrefetchController } from "./clarifyPrefetch";

type RuntimeTone = "checking" | "online" | "degraded" | "offline";
// The right panel has two modes: case/document disclosure, and the auto-surfaced part-spotlight Canvas.

// The arrival card's accept-exit duration — matches --dur-panel (the spatial-disclosure beat) so the
// card's expo-out settle lands on the same rhythm as the rest of the app's motion. Keep in sync with CSS.
const PATRONUS_EXIT_MS = 300;

function nowLabel() {
  return new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" }).format(new Date());
}

// Assistant turn ids must be unique even within a single millisecond: version ids (`${id}-v${n}`) key the
// per-answer checklist state in `completedSteps`, so two answers sharing a `Date.now()` id would bleed
// checkbox state into each other. A monotonic counter guarantees distinctness regardless of timing.
let assistantIdCounter = 0;
function nextAssistantId(): string {
  assistantIdCounter += 1;
  return `assistant-${Date.now()}-${assistantIdCounter}`;
}

// ConvSettings are the composer's per-thread generation toggles (see settingsByConv). Kept per conversation so a
// choice made in one thread never bleeds into another — or into every future new chat.
type ConvSettings = { think: boolean; deepSearch: boolean; answerModel: AnswerModel };
// answerModel defaults to the 9B (spike_29 §9.5): on the live golden gate it matched the previous gateway
// default on citation recall (0.925) and refusals (2) while running ~20% faster, whereas the 35B — which this
// UI used to default to — is a sparse MoE that measured NOTICEABLY worse (citation 0.85, fact 0.724, refusals 5).
// The 35B stays selectable in the switcher: it is the fastest by far, for when speed beats fidelity.
const CONV_SETTING_DEFAULTS: ConvSettings = { think: false, deepSearch: false, answerModel: "ornith-1.5:9b" };

const emptyConversation: Conversation = {
  id: "empty",
  title: "New support thread",
  snippet: "No prompt sent yet",
  updatedAt: "",
  touchedAt: 0,
  pinned: false,
  archived: false,
  messages: []
};

// Neutral fallback disclosure — used when no real (fetched or seeded) disclosure exists, so the panel never
// falls back to a DIFFERENT entity's seed (which would render that instrument's facts under the wrong entity).
const emptyDisclosure: DisclosureData = { id: "", kind: "document", title: "", facts: [], sections: [] };

const localConversationStoragePrefix = "patronus.chat.conversations.";

function localConversationStorageKey(localUserSessionId: string) {
  return `${localConversationStoragePrefix}${localUserSessionId}`;
}

function loadLocalConversations(localUserSessionId: string): Conversation[] | null {
  try {
    const raw = window.localStorage.getItem(localConversationStorageKey(localUserSessionId));
    if (!raw) {
      return null;
    }
    const parsed = JSON.parse(raw) as unknown;
    if (!Array.isArray(parsed)) {
      return null;
    }
    const conversations = parsed
      .filter(isStoredConversation)
      // Backfill touchedAt for data persisted before the field existed, so ordering never sees NaN.
      .map((conversation) => ({ ...conversation, touchedAt: typeof conversation.touchedAt === "number" ? conversation.touchedAt : 0 }));
    return conversations.length > 0 ? conversations : null;
  } catch {
    return null;
  }
}

function isStoredConversation(value: unknown): value is Conversation {
  if (!isRecord(value)) {
    return false;
  }
  return (
    typeof value.id === "string" &&
    value.id.trim() !== "" &&
    value.id !== emptyConversation.id &&
    typeof value.title === "string" &&
    typeof value.snippet === "string" &&
    typeof value.updatedAt === "string" &&
    typeof value.pinned === "boolean" &&
    typeof value.archived === "boolean" &&
    Array.isArray(value.messages)
  );
}

function storeLocalConversations(localUserSessionId: string, conversations: Conversation[]) {
  try {
    window.localStorage.setItem(localConversationStorageKey(localUserSessionId), JSON.stringify(conversations));
  } catch {
    // Local test/session persistence is best-effort; the gateway remains authoritative for runtime state.
  }
}

function fromGatewayChatSession(session: GatewayChatSession): Conversation {
  return {
    id: session.id,
    title: session.title,
    snippet: session.snippet,
    updatedAt: "",
    touchedAt: Date.now(), // freshly created -> sorts to the top
    pinned: false,
    archived: false,
    messages: []
  };
}

// fromServerSessionListItem builds a browser row from a server session. Messages start empty (loaded lazily on
// open) unless a local cache already holds this thread — reusing it avoids a fetch and keeps the rich
// (structured) rendering the server's flattened turns can't reproduce.
function fromServerSessionListItem(item: GatewayChatSessionListItem, cachedMessages?: ChatMessage[]): Conversation {
  return {
    id: item.id,
    title: item.title,
    snippet: item.snippet,
    updatedAt: item.updated_at,
    touchedAt: Date.parse(item.updated_at) || 0, // server timestamp -> sortable; 0 if unparseable
    pinned: false,
    archived: item.archived,
    messages: cachedMessages ?? []
  };
}

// mapServerMessages reconstructs a thread from persisted turns for a reopened chat. The server stores flattened
// text (not structured blocks/figures), so an assistant turn becomes a single ready version carrying its text +
// citations — enough to read the history; continuing the chat produces fresh structured answers.
function mapServerMessages(items: GatewayChatMessage[]): ChatMessage[] {
  return items.map((item, index) => {
    if (item.role === "assistant") {
      return {
        id: `srv-${index}`,
        role: "assistant",
        text: item.text,
        createdAt: item.created_at,
        versions: [{ id: `srv-v-${index}`, text: item.text, citations: normalizeCitations(item.citations), state: "ready" }],
        activeVersionIndex: 0
      };
    }
    return { id: `srv-${index}`, role: "user", text: item.text, createdAt: item.created_at };
  });
}

function summarizeRuntime(health: { status: string; model?: { status: string; chat_model: string } }): {
  label: string;
  tone: RuntimeTone;
} {
  if (health.model?.status === "available") {
    return { label: `Ollama connected: ${health.model.chat_model}`, tone: "online" };
  }
  if (health.model?.status === "model_missing") {
    return { label: `Model missing: ${health.model.chat_model}`, tone: "degraded" };
  }
  if (health.model?.status === "unavailable") {
    return { label: "Ollama offline", tone: "degraded" };
  }
  return health.status === "ok"
    ? { label: "Gateway online", tone: "online" }
    : { label: "Gateway degraded", tone: "degraded" };
}

function useViewportKind(): ViewportKind {
  const [viewport, setViewport] = useState<ViewportKind>(() => {
    if (window.innerWidth < 768) {
      return "phone";
    }
    if (window.innerWidth < 1360) {
      return "compact";
    }
    return "wide";
  });

  useEffect(() => {
    function onResize() {
      if (window.innerWidth < 768) {
        setViewport("phone");
      } else if (window.innerWidth < 1360) {
        setViewport("compact");
      } else {
        setViewport("wide");
      }
    }
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  return viewport;
}

// initialIncoming is a test-only seam: production renders <App/> with no arg, so no phantom Patronus is
// seeded (and its infinite arrival shimmer never mounts on load). Tests inject a seeded arrival to exercise
// the accept/badge flow. The incoming-Patronus feature is otherwise unchanged.
export function App({ initialIncoming }: { initialIncoming?: IncomingPatronus[] } = {}) {
  const viewport = useViewportKind();
  const [conversations, setConversations] = useState<Conversation[]>([emptyConversation]);
  const [activeConversationId, setActiveConversationId] = useState(emptyConversation.id);
  const [activeDisclosureId, setActiveDisclosureId] = useState("SN613");
  // Disclosures fetched live from the gateway (/api/entity), cached per entity id for the session.
  // Seed disclosures (data.ts) cover the SN613 sample; gateway case entities are fetched on click.
  const [fetchedDisclosures, setFetchedDisclosures] = useState<Record<string, DisclosureData>>({});
  const [disclosureStatus, setDisclosureStatus] = useState<"ready" | "loading" | "error">("ready");
  // Right-panel mode + whether a disclosure was ever opened this session (gates the Details tab). The Canvas
  // auto-opens once per answer that carries a spotlight (autoOpenedCanvasRef keys that "once" by canvas identity,
  // so streaming re-renders and a user's manual switch to Details never drag them back).
  const [rightPanelMode, setRightPanelMode] = useState<RightPanelMode>("disclosure");
  const [disclosureOpened, setDisclosureOpened] = useState(false);
  const autoOpenedCanvasRef = useRef<string | null>(null);
  // Patronus Sharing (Phase-0 prototype, simulated). sharePopover holds the anchored recipient picker;
  // incoming is the seeded arrival(s) in the Chats field; patronusToast tells the send/receipt story.
  const [sharePopover, setSharePopover] = useState<{ messageId: string; anchor: DOMRect } | null>(null);
  const [incoming, setIncoming] = useState<IncomingPatronus[]>(() => initialIncoming ?? []);
  const [patronusToast, setPatronusToast] = useState<
    { kind: "sending"; who: string; stage: "flying" | "received" } | { kind: "receipt"; who: string } | null
  >(null);
  // The Patronus currently animating out on accept — its arrival card plays the expo-out exit before the
  // carried thread opens, so accepting settles gracefully instead of the card popping out of the list.
  const [acceptingPatronusId, setAcceptingPatronusId] = useState<string | null>(null);
  const patronusTimersRef = useRef<number[]>([]);
  const [panels, setPanels] = useState<PanelState>({
    // Homepage: land with the conversation history already open on desktop, so past work is one glance away
    // beside the empty conversation. Wide only — on compact/phone the panel would crowd the chat, and the
    // viewport effects below keep it closed there. `viewport` is resolved synchronously above, so there's no
    // open-then-close flash. The user can still toggle it, and that choice sticks.
    historyOpen: viewport === "wide",
    disclosureOpen: false,
    mobileSheet: null
  });
  const [archivedOpen, setArchivedOpen] = useState(false);
  // The user guide opens from the Patronus mark and from the command palette. It is modal and owns its own
  // Escape (capture phase, see UserGuide.tsx), so it is deliberately NOT in the Escape chain below.
  const [guideOpen, setGuideOpen] = useState(false);
  const guideInvokerRef = useRef<HTMLButtonElement | null>(null);
  const [verbosity, setVerbosity] = useState<Verbosity>("standard");
  const [verbosityOpen, setVerbosityOpen] = useState(false);
  // The composer's generation toggles are PER-CONVERSATION, like the draft below — never one global flag. Setting
  // any of them for one hard diagnostic must NOT silently leave every other thread (and every NEW chat) on that
  // setting: think-ON and Deep Search both multiply latency (prompt-eval is the cost, ~590 tok/s), so sticky
  // globals were a real footgun. Each thread remembers its own; a fresh thread starts from the defaults —
  // reasoning OFF (matching the gateway default, spike_29), cases-only, and the spike_24 bakeoff's 35B.
  //  - think: reasoning on this thread.  - deepSearch: off = Salesforce cases only (fast); on = cases + documents.
  //  - answerModel: the model switcher's pick (sent per request; the gateway allowlists it).
  const [settingsByConv, setSettingsByConv] = useState<Record<string, ConvSettings>>({});
  // Per-conversation composer draft + in-flight state — TRUE multithreading: every thread streams, cancels, and
  // holds its unsent text INDEPENDENTLY, so a query running in one thread never freezes, clobbers, or bleeds into
  // another's composer. All keyed by conversation id; the ACTIVE thread's values are derived just below.
  //  - draftsByConv: each thread's unsent composer text.
  //  - streamingConvs: which threads are mid-stream (a composer shows Stop only for ITS OWN stream).
  //  - abortControllers: each thread's /api/chat AbortController, so its Stop cancels only that thread. A ref, not
  //    state: it's imperative and must never itself trigger a render. Set in sendPrompt, cleared in its finally.
  const [draftsByConv, setDraftsByConv] = useState<Record<string, string>>({});
  const [streamingConvs, setStreamingConvs] = useState<Record<string, boolean>>({});
  const abortControllers = useRef<Map<string, AbortController>>(new Map());
  const draft = draftsByConv[activeConversationId] ?? "";
  const streaming = Boolean(streamingConvs[activeConversationId]);
  // setDraft edits the ACTIVE thread's draft (the composer types into the visible thread); it supports a
  // functional updater, matching the useState setter it replaces. setDraftFor targets a SPECIFIC thread — used by
  // sendPrompt to clear the source thread on send and restore the prompt into the aborted thread.
  const setDraftFor = useCallback((convId: string, value: string) => {
    setDraftsByConv((prev) => ({ ...prev, [convId]: value }));
  }, []);
  const setDraft = useCallback((value: string | ((current: string) => string)) => {
    setDraftsByConv((prev) => {
      const current = prev[activeConversationId] ?? "";
      return { ...prev, [activeConversationId]: typeof value === "function" ? value(current) : value };
    });
  }, [activeConversationId]);
  // The ACTIVE thread's generation toggles (defaults for a thread that never touched them).
  const { think, deepSearch, answerModel } = settingsByConv[activeConversationId] ?? CONV_SETTING_DEFAULTS;
  const setConvSetting = useCallback(<K extends keyof ConvSettings>(key: K, value: ConvSettings[K]) => {
    setSettingsByConv((prev) => ({
      ...prev,
      [activeConversationId]: { ...(prev[activeConversationId] ?? CONV_SETTING_DEFAULTS), [key]: value }
    }));
  }, [activeConversationId]);
  const setThink = useCallback((on: boolean) => setConvSetting("think", on), [setConvSetting]);
  const setDeepSearch = useCallback((on: boolean) => setConvSetting("deepSearch", on), [setConvSetting]);
  const setAnswerModel = useCallback((model: AnswerModel) => setConvSetting("answerModel", model), [setConvSetting]);
  // Imperative focus into the Lexical composer (recall / edit / clarify flows re-focus the input).
  const composerRef = useRef<LexicalComposerInputHandle>(null);
  const focusComposer = () => requestAnimationFrame(() => composerRef.current?.focus());
  const [scopedEntity, setScopedEntity] = useState<ScopedEntity | null>(null);
  const [isCmdPaletteOpen, setIsCmdPaletteOpen] = useState(false);
  // The guided tour runs once, on first open, and never again unless replayed from the command palette.
  // Seeded from storage at mount so a returning FSE is not greeted by it on every load.
  const [tourOpen, setTourOpen] = useState(false);
  useEffect(() => {
    if (!hasSeenTour()) {
      setTourOpen(true);
    }
  }, []);
  const [completedSteps, setCompletedSteps] = useState<Record<string, boolean>>({});
  // Stable identity (useCallback, []): the MessageBubble memo comparator gates on `onToggleStep === `, so a
  // fresh closure each render would make every bubble re-render on every rAF streaming frame — the exact
  // O(n)-per-frame cost the rAF batcher exists to avoid. The state update uses the functional form, so the
  // empty dep list is correct (it never reads a stale `completedSteps`).
  const handleToggleStep = useCallback((stepKey: string) => {
    setCompletedSteps((prev) => ({ ...prev, [stepKey]: !prev[stepKey] }));
  }, []);
  const [editingMessageId, setEditingMessageId] = useState<string | null>(null);
  // Clarify prefetch: when Patronus asks "which instrument?", speculatively fetch each option's answer (best
  // match first, one at a time) so the FSE's pick renders instantly. The controller lives in a ref (imperative,
  // no re-render). A not-ready pick shows its "working" state through the normal pending-assistant bubble, so
  // the chips need no per-chip badges. clarifyContextRef carries the original question invisibly into the
  // composer for the "Other" path, so the typed follow-up reads as a continuation, not a restated query.
  const clarifyPrefetchRef = useRef<PrefetchController<BufferedClarifyAnswer> | null>(null);
  const clarifyPrefetchMsgRef = useRef<string | null>(null);
  const clarifyContextRef = useRef<string | null>(null);
  // Shell-style prompt recall: historyCursor indexes the active thread's user prompts (oldest→newest)
  // while cycling with Up/Down; null means "composing fresh". preRecallDraftRef stashes whatever was
  // typed before recall started, so Down past the newest (or Escape) restores it.
  const [historyCursor, setHistoryCursor] = useState<number | null>(null);
  const preRecallDraftRef = useRef("");
  // Recall position + timing, kept in refs so they survive the Lexical "echo" (the recalled prompt syncing into
  // the editor fires onDraftInput, which would otherwise clear the state). recallStepRef is the authoritative
  // index; lastRewindAtRef timestamps the last ↑/↓ so recall stays live for a grace window after each rewind —
  // that's what lets ↑ keep stepping back even though the recalled prompt now fills the box. Once the grace
  // lapses (or the user edits the recalled text), ↑ reverts to plain caret movement (Mika's free navigation).
  const recallStepRef = useRef<number | null>(null);
  const lastRewindAtRef = useRef<number>(0);
  // After a rewind, ↑/↓ keep cycling for this long even with text in the box; press again within the window to
  // keep going. A typed edit ends it early (see onDraftInput), so a generous window never risks clobbering text.
  const REWIND_GRACE_MS = 60_000;
  // A draft change landing within this window of a rewind is the recall echo, not typing — it must not end recall.
  const ECHO_WINDOW_MS = 400;
  // A brief, self-dismissing note under the composer — e.g. why ↑ did not rewind history (the composer holds
  // the user's own text). Null = hidden.
  const [composerHint, setComposerHint] = useState<string | null>(null);
  const composerHintTimer = useRef<number | null>(null);
  useEffect(
    () => () => {
      if (composerHintTimer.current !== null) {
        window.clearTimeout(composerHintTimer.current);
      }
    },
    []
  );
  const [runtimeLabel, setRuntimeLabel] = useState("Gateway checking");
  const [runtimeTone, setRuntimeTone] = useState<RuntimeTone>("checking");
  const [localUserSessionId, setLocalUserSessionId] = useState<string | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  // Onboarding: prompt the FSE to set up their profile so Patronus can sign emails with their real name. null =
  // unknown (no banner yet); false = unset → show the banner; true = configured → no banner. Dismissal persists
  // per browser (a private window that can't read localStorage just shows it again — acceptable).
  const [profileConfigured, setProfileConfigured] = useState<boolean | null>(null);
  const [profileBannerDismissed, setProfileBannerDismissed] = useState<boolean>(() => {
    try {
      return localStorage.getItem("patronus.profileBannerDismissed") === "1";
    } catch {
      return false;
    }
  });
  const dismissProfileBanner = useCallback(() => {
    setProfileBannerDismissed(true);
    try {
      localStorage.setItem("patronus.profileBannerDismissed", "1");
    } catch {
      /* private mode — the banner simply returns next load */
    }
  }, []);
  // Learn whether the profile is configured on mount, and RE-CHECK when the settings sheet closes (the user may
  // have just saved it there → the banner should disappear). Fail-safe: a fetch error leaves it null (no banner).
  useEffect(() => {
    if (settingsOpen) {
      return;
    }
    let cancelled = false;
    fetchUserSettings()
      .then((s) => {
        if (!cancelled) {
          setProfileConfigured(Boolean(s.profile?.configured));
        }
      })
      .catch(() => {
        /* leave null → no banner on a settings-fetch error */
      });
    return () => {
      cancelled = true;
    };
  }, [settingsOpen]);
  const settingsInvokerRef = useRef<HTMLButtonElement | null>(null);
  const [surfaceState, setSurfaceState] = useState(initialSurface);
  const [isAdmin, setIsAdmin] = useState(false);
  // Seconds left on this session's admin elevation, as the gateway reports it; 0 means none. Drives the
  // lock timer below — the window is fixed at escalation and never slides, so the deadline is knowable.
  const [cleanerStatus, setCleanerStatus] = useState("");
  const threadRef = useRef<HTMLDivElement | null>(null);
  // Auto-scroll follows the streaming answer ONLY while the reader is pinned near the bottom, so a user who
  // scrolled up to re-read an earlier turn is never yanked back down mid-stream. Flipped on manual scroll.
  const stickToBottomRef = useRef(true);
  // Surfaces the non-blocking "Jump to latest" pill when the reader has scrolled up from the newest turn, so a
  // long procedure can be read without losing the way back (React bails out of setState when the value is equal).
  const [showJumpLatest, setShowJumpLatest] = useState(false);
  const onThreadScroll = useCallback(() => {
    const el = threadRef.current;
    if (!el) {
      return;
    }
    const pinned = el.scrollHeight - el.scrollTop - el.clientHeight < 72;
    stickToBottomRef.current = pinned;
    setShowJumpLatest(!pinned);
  }, []);
  const jumpToLatest = useCallback(() => {
    const el = threadRef.current;
    if (!el) {
      return;
    }
    stickToBottomRef.current = true;
    setShowJumpLatest(false);
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
  }, []);

  // Close the settings sheet and return focus to the avatar that opened it (a11y: focus returns to
  // the invoker on close).
  function closeSettings() {
    setSettingsOpen(false);
    settingsInvokerRef.current?.focus();
  }

  function dispatchSurface(action: SurfaceAction) {
    setSurfaceState((current) => reduceSurface(current, action));
  }

  // Ask for the Admin surface: an already-elevated session switches straight in; otherwise the
  // reducer opens the passcode modal.
  function requestAdmin() {
    dispatchSurface({ type: "requestAdmin", isAdmin });
  }

  // Learn whether THIS USER'S ROLE reaches the admin surface, so the badge and the switch reflect what
  // the gateway would actually allow. Best-effort: anything unreadable leaves isAdmin false, which hides
  // the badge rather than offering a door that 403s.
  async function refreshAdminStatus() {
    try {
      const launcher = await fetchAdminLauncher();
      setIsAdmin(launcher.is_admin);
      setCleanerStatus(launcher.cleaner_status);
    } catch {
      setIsAdmin(false);
    }
  }

  useEffect(() => {
    void refreshAdminStatus();
  }, []);

  // A SESSION CAN END UNDERNEATH THE PERSON, and there is one place that notices.
  //
  // The two-timer arrangement this replaces existed because an elevation had a knowable 30-minute
  // deadline AND could vanish without warning when the gateway restarted. Neither applies now: there is
  // no elevation, and a session's end is announced by the first 401 any call gets back — which
  // api.ts's authFetch turns into exactly one notification however many cards were in flight.
  //
  // All this handler does is drop the admin badge and return to Chat. Putting the person back in front
  // of the sign-in screen is AuthGate's job, because the whole app is gated now, not just one surface.
  useEffect(() => onSessionLost(() => {
    setIsAdmin(false);
    dispatchSurface({ type: "goChat" });
  }), []);

  // Pause every CSS animation while the tab is backgrounded, so a hidden Patronus session costs ~nothing to
  // keep open. Chrome throttles rAF for hidden tabs but does not reliably pause CSS animations when the tab
  // is merely occluded/unfocused, and with the glass backdrop-filter each ambient tick would re-composite.
  // CRITICALITY: MED (idle client CPU). Toggles a root class the stylesheet keys `animation-play-state` off.
  useEffect(() => {
    const root = document.documentElement;
    const sync = () => root.classList.toggle("app-hidden", document.hidden);
    sync();
    document.addEventListener("visibilitychange", sync);
    return () => {
      document.removeEventListener("visibilitychange", sync);
      root.classList.remove("app-hidden");
    };
  }, []);

  // Sunlight mode: a high-contrast light palette for reading the screen under field/1000-lux glare. Persisted
  // per browser; sets data-theme on the root, which the stylesheet keys the whole token palette off.
  const [theme, setTheme] = useState<"dark" | "sunlight">(() => {
    try {
      const stored = window.localStorage.getItem("patronus.theme");
      if (stored === "sunlight" || stored === "dark") {
        return stored; // an explicit choice always wins
      }
      // No stored choice: honor the OS. A field laptop in daylight is often already in light mode, and
      // theming.md §1 mandates system-preference as the default signal (the toggle overrides + persists).
      if (window.matchMedia?.("(prefers-color-scheme: light)").matches) {
        return "sunlight";
      }
    } catch {
      // fall through to the dark default
    }
    return "dark";
  });
  useEffect(() => {
    const root = document.documentElement;
    if (theme === "sunlight") {
      root.setAttribute("data-theme", "sunlight");
    } else {
      root.removeAttribute("data-theme");
    }
    try {
      window.localStorage.setItem("patronus.theme", theme);
    } catch {
      // best-effort persistence
    }
  }, [theme]);

  useEffect(() => {
    if (viewport === "compact" && panels.historyOpen && panels.disclosureOpen) {
      setPanels({ historyOpen: false, disclosureOpen: true, mobileSheet: null });
    }
    if (viewport === "phone" && panels.mobileSheet === null) {
      setPanels({ historyOpen: false, disclosureOpen: false, mobileSheet: null });
    }
  }, [panels.disclosureOpen, panels.historyOpen, panels.mobileSheet, viewport]);

  useEffect(() => {
    let cancelled = false;

    fetchGatewayHealth()
      .then(async (health) => {
        if (cancelled) {
          return;
        }
        const runtime = summarizeRuntime(health);
        setRuntimeLabel(runtime.label);
        setRuntimeTone(runtime.tone);
        const localUser = health.local_user_session_id;

        // Server is authoritative for the session LIST (survives a cleared browser). Reuse any locally-cached
        // messages for a thread we still hold (keeps rich rendering, skips a fetch); server-only threads load
        // lazily on open. Any listing error falls through to the local cache / create path (fail-open).
        try {
          const serverSessions = await listGatewayChatSessions();
          if (cancelled) {
            return;
          }
          if (serverSessions.length > 0) {
            const cached = localUser ? loadLocalConversations(localUser) ?? [] : [];
            const cachedMessagesById = new Map(cached.map((conversation) => [conversation.id, conversation.messages]));
            const merged = serverSessions.map((session) =>
              fromServerSessionListItem(session, cachedMessagesById.get(session.id))
            );
            setConversations(merged);
            setActiveConversationId(merged[0]?.id ?? "");
            if (localUser) {
              setLocalUserSessionId(localUser);
            }
            return;
          }
        } catch {
          // fall through to the local-cache / create path
        }

        if (localUser) {
          const scopedConversations = loadLocalConversations(localUser);
          if (scopedConversations && scopedConversations.length > 0) {
            setConversations(scopedConversations);
            setActiveConversationId(scopedConversations[0]?.id ?? "");
            setLocalUserSessionId(localUser);
            return;
          }
        }

        const created = await createGatewayChatSession();
        if (cancelled) {
          return;
        }
        const conversation = fromGatewayChatSession(created.session);
        setConversations([conversation]);
        setActiveConversationId(conversation.id);
        setLocalUserSessionId(created.local_user_session_id);
      })
      .catch((error: unknown) => {
        if (cancelled) {
          return;
        }
        setRuntimeLabel(error instanceof Error && error.message.startsWith("chat_session_create_failed") ? "SQLite unavailable" : "Gateway offline");
        setRuntimeTone("offline");
      });

    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    if (!localUserSessionId) {
      return;
    }
    storeLocalConversations(localUserSessionId, conversations);
  }, [conversations, localUserSessionId]);

  // Thread switch is a discrete event: jump to the newest turn once and re-pin. Smooth is fine — it fires once.
  useEffect(() => {
    const el = threadRef.current;
    if (!el) {
      return;
    }
    stickToBottomRef.current = true;
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
  }, [activeConversationId]);

  // Growing content (streaming tokens, new turns): keep the newest content in view, but INSTANTLY and only
  // while pinned. The prior single effect re-fired behavior:"smooth" on every streaming flush (~60/s), so the
  // browser endlessly restarted a scroll animation that never settled AND read scrollHeight each frame — the
  // dominant "sluggish while responding" cost. "auto" + the pinned gate removes the thrash and stops yanking a
  // reader who scrolled up. One rAF coalesces the read to after layout.
  useEffect(() => {
    if (!stickToBottomRef.current) {
      return;
    }
    const el = threadRef.current;
    if (!el) {
      return;
    }
    const raf = requestAnimationFrame(() => {
      el.scrollTo({ top: el.scrollHeight, behavior: "auto" });
    });
    return () => cancelAnimationFrame(raf);
  }, [conversations]);

  const activeConversation =
    conversations.find((conversation) => conversation.id === activeConversationId) ?? conversations[0] ?? emptyConversation;
  const hasExpandedHistory = conversations.some((conversation) => conversation.pinned);

  // The Canvas binds to the LATEST assistant answer's ACTIVE version — so a regenerated answer without a spotlight
  // clears it, and switching versions re-derives it (per the version-bound rule).
  // The tail assistant answer's companion canvas + the id of the answer carrying it. The auto-open "once" is
  // keyed by the ANSWER (not the canvas CONTENT): re-asking the same question is a NEW answer that must re-open
  // the panel, while a streaming re-render of the SAME answer must not (the content-only key made a repeated
  // query look "already opened" and never re-open — the reported "doesn't auto-open anymore" regression).
  const activeCanvasInfo = useMemo<{ canvas: CanvasDirective; answerId: string } | undefined>(() => {
    const messages = activeConversation.messages;
    for (let i = messages.length - 1; i >= 0; i--) {
      const message = messages[i];
      if (message.role !== "assistant" || !message.versions || message.versions.length === 0) {
        continue;
      }
      const version = message.versions[message.activeVersionIndex ?? message.versions.length - 1];
      return version?.canvas ? { canvas: version.canvas, answerId: message.id } : undefined;
    }
    return undefined;
  }, [activeConversation]);
  const activeCanvas = activeCanvasInfo?.canvas;
  // Per-answer key (answerId + canvas identity): changes on a new answer OR a regenerate to a different canvas,
  // stays constant across a streaming re-render of the same answer. A primitive so the effect fires only on a
  // real change.
  const autoOpenCanvasKey = activeCanvasInfo
    ? `${activeCanvasInfo.answerId}|${canvasIdentity(activeCanvasInfo.canvas)}`
    : null;

  // Group conversation turns so each user prompt and subsequent response reside in a turn group.
  // BUSINESS PURPOSE: Gives each turn a localized sticky boundary so earlier prompts naturally un-stick
  // when their turn scrolls past, eliminating multi-turn prompt stacking collisions.
  // CRITICALITY: HIGH for chat ergonomics and viewport scroll fidelity.
  // INTERCONNECTIONS: Rendered inside .thread-track; consumed by turn-scoped CSS rules in styles.css.
  const turnGroups = useMemo(() => {
    const groups: { id: string; items: { message: ChatMessage; index: number }[] }[] = [];
    let currentGroup: { id: string; items: { message: ChatMessage; index: number }[] } | null = null;
    activeConversation.messages.forEach((message, index) => {
      if (message.role === "user" || !currentGroup) {
        currentGroup = { id: `turn-${message.id}`, items: [{ message, index }] };
        groups.push(currentGroup);
      } else {
        currentGroup.items.push({ message, index });
      }
    });
    return groups;
  }, [activeConversation.messages]);

  // Auto-open the Canvas ONCE per answer that carries a canvas (spotlight or table), and only on WIDE — on
  // compact/phone the answer card shows a "View" action instead (auto-opening a sheet over the answer is disruptive).
  // The viewport gate comes BEFORE the ref is stamped, so a non-wide render never marks the answer "already opened"
  // and block a later wide open. Opening goes through the SAME openCanvas() the "Spotlight" button uses.
  useEffect(() => {
    if (!autoOpenCanvasKey || viewport !== "wide") {
      return;
    }
    if (autoOpenedCanvasRef.current === autoOpenCanvasKey) {
      return; // already auto-opened THIS answer's canvas; don't fight a manual close or a streaming re-render
    }
    autoOpenedCanvasRef.current = autoOpenCanvasKey;
    openCanvas();
  }, [autoOpenCanvasKey, viewport]);

  // Switching threads abandons any in-flight edit/recall — the cursor indexed the OLD thread's prompts.
  useEffect(() => {
    setEditingMessageId(null);
    setHistoryCursor(null);
    recallStepRef.current = null;
    lastRewindAtRef.current = 0;
  }, [activeConversationId]);

  // A new-thread placeholder ("empty") left without sending never persists: drop it the moment the FSE navigates
  // to another thread. Keyed STRICTLY on the placeholder id — real threads load their messages lazily, so a bare
  // messages.length===0 check would wrongly delete an unopened thread.
  const prevActiveIdRef = useRef(activeConversationId);
  useEffect(() => {
    const prev = prevActiveIdRef.current;
    prevActiveIdRef.current = activeConversationId;
    if (prev !== activeConversationId && prev === emptyConversation.id) {
      setConversations((current) => current.filter((conversation) => conversation.id !== emptyConversation.id));
    }
  }, [activeConversationId]);

  // The active clarify card is a clarify answer sitting at the thread's tail (unanswered). Its id keys the
  // prefetch effect so it fires once per card, not on every render/token.
  const tailMessage = activeConversation.messages[activeConversation.messages.length - 1];
  const tailClarify =
    tailMessage && tailMessage.role === "assistant"
      ? tailMessage.versions?.[tailMessage.activeVersionIndex ?? 0]?.structured
      : undefined;
  const activeClarifyId =
    tailClarify?.clarify && (tailClarify.clarifyInstruments?.length ?? 0) > 0 ? tailMessage!.id : null;

  // Speculatively prefetch every proposed instrument's answer the moment a clarify card becomes the tail, so
  // the pick renders instantly (createClarifyPrefetch fetches best-match-first, one at a time). A prior batch
  // is torn down first. Disposal happens at the pick, on "Other", on a fresh send, on thread-switch, or on
  // unmount — never here on the tail changing, which would abort a pick mid-flight.
  useEffect(() => {
    if (activeClarifyId === null || clarifyPrefetchMsgRef.current === activeClarifyId) {
      return;
    }
    const instruments = tailClarify?.clarifyInstruments ?? [];
    const originalQuestion = [...activeConversation.messages].reverse().find((m) => m.role === "user")?.text ?? "";
    if (instruments.length === 0 || originalQuestion.trim() === "") {
      return;
    }
    clarifyPrefetchRef.current?.dispose();
    clarifyPrefetchMsgRef.current = activeClarifyId;
    const sessionId = activeConversation.id;
    const useDeep = deepSearch;
    const useVerbosity = verbosity;
    clarifyPrefetchRef.current = createClarifyPrefetch<BufferedClarifyAnswer>({
      options: instruments,
      fetchOne: (instrument, signal) =>
        fetchClarifyAnswer(
          sessionId,
          composeClarifyQuery(originalQuestion, instrument),
          useVerbosity,
          useDeep,
          answerModel,
          think,
          `clarify-${activeClarifyId}-${instrument}`,
          signal
        )
    });
    // Fire once per clarify card; capturing deepSearch/verbosity at appearance time is intentional.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeClarifyId, activeConversation.id]);

  // Drop the prefetch batch when the thread changes or the app unmounts (a pick disposes its own batch).
  useEffect(
    () => () => {
      clarifyPrefetchRef.current?.dispose();
      clarifyPrefetchRef.current = null;
      clarifyPrefetchMsgRef.current = null;
    },
    [activeConversation.id]
  );

  // Cold-storage banner: on opening a chat, ask the gateway whether it was moved to cold storage (retention)
  // and not yet acknowledged. Fail-open — any error (offline, never-persisted session) shows no banner.
  const [restoreNotice, setRestoreNotice] = useState(false);
  useEffect(() => {
    let cancelled = false;
    const id = activeConversation.id;
    if (!id) {
      setRestoreNotice(false);
      return;
    }
    fetchChatSessionStatus(id)
      .then((status) => {
        if (!cancelled) {
          setRestoreNotice(Boolean(status?.restore_notice));
        }
      })
      .catch(() => {
        if (!cancelled) {
          setRestoreNotice(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [activeConversation.id]);

  // Dismiss the cold-storage banner for good (persists across reloads via the server flag). Optimistic: hide
  // immediately, then tell the gateway; a failed POST just leaves the flag to reappear next open.
  function dismissRestoreNotice() {
    setRestoreNotice(false);
    void dismissChatSessionNotice(activeConversation.id);
  }

  // Reopen from the server browser: when an opened thread has no messages loaded (server-only, e.g. after a
  // cleared browser, or a not-yet-cached session), fetch its turns from the gateway and populate it. Read-only
  // — it does not un-archive a cold-stored chat; continuing the chat does. Fail-open: any error leaves it empty.
  useEffect(() => {
    let cancelled = false;
    const conversation = activeConversation;
    if (!conversation.id || conversation.messages.length > 0) {
      return;
    }
    fetchChatSessionMessages(conversation.id)
      .then((items) => {
        if (cancelled || items.length === 0) {
          return;
        }
        const restored = mapServerMessages(items);
        setConversations((current) =>
          current.map((entry) => (entry.id === conversation.id ? { ...entry, messages: restored } : entry))
        );
      })
      .catch(() => {
        // leave the thread empty; the user can still send a message to continue it
      });
    return () => {
      cancelled = true;
    };
  }, [activeConversation.id]);

  // Which user prompt (if any) is loaded for editing, and what sending it will do: "regenerate" the
  // answer in place when it's the LAST prompt, or "resend" it as a fresh turn when it's an earlier one
  // (so the messages that followed the original are preserved, not erased).
  const activeUserPrompts = activeConversation.messages.filter((message) => message.role === "user");
  const lastActiveUserId = activeUserPrompts.length ? activeUserPrompts[activeUserPrompts.length - 1].id : null;
  const editMode: "regenerate" | "resend" | null =
    editingMessageId === null ? null : editingMessageId === lastActiveUserId ? "regenerate" : "resend";
  const disclosure = fetchedDisclosures[activeDisclosureId] ?? disclosures[activeDisclosureId] ?? emptyDisclosure;

  function dispatchPanel(action: Parameters<typeof reducePanels>[1]) {
    setPanels((current) => reducePanels(current, action));
  }

  // Escape dismisses the right panel, then collapses any expanded chat histories (ui-shell-backlog
  // P1). Most-recent context first; the composer's own Escape (verbosity pill) is handled locally.
  useEffect(() => {
    function onEscape(event: KeyboardEvent) {
      if (event.key !== "Escape") {
        return;
      }
      // Close order (components.md): settings sheet → disclosure/mobile sheet → expanded history rows.
      // The escalation modal used to head this list; it is gone with passcode elevation.
      if (settingsOpen) {
        closeSettings();
      } else if (panels.disclosureOpen) {
        dispatchPanel(viewport === "phone" ? { type: "closeSheet" } : { type: "closeDisclosure" });
      } else if (hasExpandedHistory) {
        collapseAllHistories();
      }
    }
    window.addEventListener("keydown", onEscape);
    return () => window.removeEventListener("keydown", onEscape);
  }, [panels.disclosureOpen, hasExpandedHistory, viewport, settingsOpen]);

  // Cmd/Ctrl+Shift+A requests the Admin surface (nav plan shortcut). It's additive and does not
  // shadow browser find; the reducer gates entry on elevation.
  useEffect(() => {
    function onShortcut(event: KeyboardEvent) {
      if ((event.metaKey || event.ctrlKey) && event.shiftKey && event.key.toLowerCase() === "a") {
        event.preventDefault();
        requestAdmin();
        return;
      }
      if ((event.metaKey || event.ctrlKey) && !event.shiftKey && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setIsCmdPaletteOpen((prev) => {
          if (!prev) {
            setSettingsOpen(false); // mutually exclusive reveals: opening search closes settings
          }
          return !prev;
        });
        return;
      }
    }
    window.addEventListener("keydown", onShortcut);
    return () => window.removeEventListener("keydown", onShortcut);
  }, [isAdmin, surfaceState.surface]);

  // Open the right panel for a clicked entity. Cases are fetched fresh from the gateway
  // (/api/entity) — real corpus facts, so the demo seed never shadows a real case; on failure we
  // fall back to a seed disclosure if one exists, else show an error. Non-case sample entities
  // (instrument/part) render straight from the seed until Phase 2 backs them with the worker.
  // openCanvas switches the right panel to Canvas mode and opens it (a sheet on phone) — the "Spotlight"
  // action on an answer card, and the way back to the spotlight after visiting Details.
  function openCanvas() {
    setRightPanelMode("canvas");
    dispatchPanel({ type: "openDisclosure", viewport });
  }

  async function openDisclosure(entity: EntityRef) {
    setActiveDisclosureId(entity.id);
    setDisclosureOpened(true); // a real disclosure now exists → the Details tab becomes available
    setRightPanelMode("disclosure"); // opening a citation/entity always shows Details (switch away from Canvas)
    dispatchPanel({ type: "openDisclosure", viewport });
    if (fetchedDisclosures[entity.id]) {
      setDisclosureStatus("ready");
      return;
    }
    // Cases, cited documents, and cited emails are fetched fresh from the gateway; other sample kinds
    // (instrument/part) render from the seed until Phase 2 backs them.
    if (entity.kind !== "case" && entity.kind !== "document" && entity.kind !== "email") {
      setDisclosureStatus(disclosures[entity.id] ? "ready" : "error");
      return;
    }
    setDisclosureStatus("loading");
    try {
      const data = await fetchEntityDisclosure(entity.kind, entity.id);
      setFetchedDisclosures((current) => ({ ...current, [entity.id]: data }));
      setDisclosureStatus("ready");
    } catch {
      setDisclosureStatus(disclosures[entity.id] ? "ready" : "error");
    }
  }

  async function createCleanConversation() {
    const created = await createGatewayChatSession();
    const next = fromGatewayChatSession(created.session);
    setLocalUserSessionId(created.local_user_session_id);
    return next;
  }

  // A NEW thread is a LOCAL placeholder — no server session until the first message is sent (ensureActive-
  // Conversation creates it then), so an empty thread never persists across reload. Reuse the single empty-
  // placeholder id; switching away from it while still empty removes it (the switch-away cleanup effect).
  function createConversation() {
    const placeholder: Conversation = { ...emptyConversation, touchedAt: Date.now() };
    setConversations((current) => [placeholder, ...current.filter((conversation) => conversation.id !== emptyConversation.id)]);
    setActiveConversationId(emptyConversation.id);
    if (viewport !== "wide") {
      dispatchPanel({ type: "closeHistory" });
    }
  }

  async function ensureActiveConversation() {
    if (activeConversation.id !== emptyConversation.id) {
      return activeConversation;
    }

    const next = await createCleanConversation();
    // Carry the placeholder's composer toggles onto the real thread, then DROP them: "empty" is a constant id
    // reused by every future new chat, so leftovers there would silently start every new thread with those
    // settings — the very stickiness settingsByConv exists to prevent.
    setSettingsByConv((prev) => {
      const carried = prev[emptyConversation.id];
      if (carried === undefined) {
        return prev;
      }
      const { [emptyConversation.id]: _placeholder, ...rest } = prev;
      return { ...rest, [next.id]: carried };
    });
    setConversations((current) => [next, ...current.filter((conversation) => conversation.id !== emptyConversation.id)]);
    setActiveConversationId(next.id);
    return next;
  }

  function updateConversationById(conversationId: string, updater: (conversation: Conversation) => Conversation) {
    setConversations((current) =>
      current.map((conversation) => (conversation.id === conversationId ? updater(conversation) : conversation))
    );
  }

  function updateConversation(updater: (conversation: Conversation) => Conversation) {
    updateConversationById(activeConversation.id, updater);
  }

  // ---- Patronus Sharing (Phase-0 prototype, simulated client-side) ----

  // Clear any scheduled Patronus toast transitions (a new flight/receipt supersedes the last).
  function clearPatronusTimers() {
    patronusTimersRef.current.forEach((id) => window.clearTimeout(id));
    patronusTimersRef.current = [];
  }
  useEffect(() => clearPatronusTimers, []);

  function openSharePopover(messageId: string, anchor: DOMRect) {
    setSharePopover({ messageId, anchor });
  }

  // Send flow: the Patronus "flies" to the colleague, then a receipt returns (acceptance is simulated
  // here; in the real build it would arrive over the share channel). No receipt would mean rejected.
  function sendPatronus(colleague: Colleague) {
    setSharePopover(null);
    clearPatronusTimers();
    setPatronusToast({ kind: "sending", who: colleague.name, stage: "flying" });
    patronusTimersRef.current.push(
      window.setTimeout(() => setPatronusToast({ kind: "sending", who: colleague.name, stage: "received" }), 1800)
    );
    patronusTimersRef.current.push(window.setTimeout(() => setPatronusToast(null), 4600));
  }

  // Accept, phase 1: play the arrival card's expo-out exit (fade + settle + collapse), THEN open the
  // thread — so the moment reads as the Patronus opening, consistent with the app's motion language.
  // Reduced-motion (or a missing matchMedia) skips straight to the open.
  function beginAcceptPatronus(patronus: IncomingPatronus) {
    const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    if (reduced || acceptingPatronusId) {
      acceptPatronus(patronus);
      return;
    }
    setAcceptingPatronusId(patronus.id);
    patronusTimersRef.current.push(window.setTimeout(() => {
      acceptPatronus(patronus);
      setAcceptingPatronusId((current) => (current === patronus.id ? null : current));
    }, PATRONUS_EXIT_MS));
  }

  // Receive flow: accepting a Patronus opens the carried Q+A as a provenance-tagged thread and sends a
  // receipt back to the sender (simulated). Dismissing sends nothing — silence is the rejection.
  function acceptPatronus(patronus: IncomingPatronus) {
    const conversation = patronusToConversation(patronus, nowLabel());
    setConversations((current) => [conversation, ...current.filter((item) => item.id !== conversation.id)]);
    setActiveConversationId(conversation.id);
    setIncoming((current) => current.filter((item) => item.id !== patronus.id));
    if (viewport !== "wide") {
      dispatchPanel({ type: "closeHistory" });
    }
    clearPatronusTimers();
    setPatronusToast({ kind: "receipt", who: patronus.from });
    patronusTimersRef.current.push(window.setTimeout(() => setPatronusToast(null), 3200));
  }

  function dismissPatronus(id: string) {
    setIncoming((current) => current.filter((item) => item.id !== id));
  }

  function togglePinned(id: string) {
    setConversations((current) =>
      current.map((conversation) =>
        conversation.id === id ? { ...conversation, pinned: !conversation.pinned } : conversation
      )
    );
  }

  function collapseAllHistories() {
    setConversations((current) =>
      current.map((conversation) => (conversation.pinned ? { ...conversation, pinned: false } : conversation))
    );
  }

  function archiveConversation(id: string) {
    const target = conversations.find((conversation) => conversation.id === id);
    if (!target) {
      return;
    }
    const nextArchived = !target.archived; // toggle: the row's button archives AND unarchives
    setConversations((current) =>
      current.map((conversation) =>
        conversation.id === id ? { ...conversation, archived: nextArchived, pinned: false } : conversation
      )
    );
    // Persist so it survives a reload (skip the local-only placeholder, which has no server session yet).
    if (id !== emptyConversation.id) {
      void setChatSessionArchived(id, nextArchived).catch(() => {
        setRuntimeLabel("SQLite unavailable");
        setRuntimeTone("degraded");
      });
    }
  }

  // Finalize a delete. The row (ConversationRow) owns the recoverable window: clicking delete swaps the
  // row's actions for a live 30s countdown + Undo, and only when the countdown elapses does the row call
  // this to actually remove the conversation. Idempotent (filter by id) so a stray double-fire is a no-op.
  function deleteConversation(id: string) {
    setConversations((current) => current.filter((item) => item.id !== id));
    if (activeConversationId === id) {
      setActiveConversationId(conversations.find((item) => item.id !== id)?.id ?? "");
    }
    // Persist the removal so it survives a reload (skip the local-only placeholder, which has no server session).
    if (id !== emptyConversation.id) {
      void deleteChatSession(id).catch(() => {
        setRuntimeLabel("SQLite unavailable");
        setRuntimeTone("degraded");
      });
    }
  }

  // Load a user prompt into the composer for editing. Any prompt is editable (not just the last);
  // whether sending regenerates or resends is decided at send time by editMode. Also seeds the
  // recall cursor so Up/Down continue from this prompt, and focuses the composer.
  function editPrompt(message: ChatMessage) {
    const index = activeUserPrompts.findIndex((prompt) => prompt.id === message.id);
    preRecallDraftRef.current = draft;
    setHistoryCursor(index >= 0 ? index : null);
    setDraft(message.text);
    setEditingMessageId(message.id);
    focusComposer();
  }

  // Set the draft and refocus the composer. The Lexical editor reloads from the new draft and drops the caret
  // at the end (ValueSyncPlugin.selectEnd), so the next Up keeps cycling rather than moving within the text.
  function setDraftCaretEnd(text: string) {
    setDraft(text);
    focusComposer();
  }

  // Flash a brief, self-dismissing note under the composer. Re-flashing resets the timer so rapid keystrokes
  // don't stack timeouts. The unmount cleanup below clears any pending timer.
  function flashComposerHint(message: string) {
    setComposerHint(message);
    if (composerHintTimer.current !== null) {
      window.clearTimeout(composerHintTimer.current);
    }
    composerHintTimer.current = window.setTimeout(() => {
      setComposerHint(null);
      composerHintTimer.current = null;
    }, 3200);
  }

  // Apply a recall step: stamp the position + timestamp in refs (they survive the editor echo that nulls
  // historyCursor) and load that prompt into the composer.
  function applyRecall(index: number) {
    const message = activeUserPrompts[index];
    recallStepRef.current = index;
    lastRewindAtRef.current = Date.now();
    setHistoryCursor(index);
    setEditingMessageId(message.id);
    setDraftCaretEnd(message.text);
  }

  // Leave recall entirely (escape, step past the newest, thread switch, a settled typed edit): forget both the
  // position and the grace so ↑ starts fresh next time.
  function exitRecall() {
    recallStepRef.current = null;
    lastRewindAtRef.current = 0;
    setHistoryCursor(null);
    setEditingMessageId(null);
  }

  // True while ↑/↓ should keep cycling: there's a recall position AND the last rewind is still within the grace
  // window. historyCursor is NOT consulted — the editor echo nulls it after each step — the refs are the truth.
  function withinRecallGrace(): boolean {
    return recallStepRef.current !== null && Date.now() - lastRewindAtRef.current < REWIND_GRACE_MS;
  }

  // Up-arrow recall. From an EMPTY composer, start at the newest prompt. While still within the grace window
  // after a rewind, keep stepping back even though the recalled prompt fills the box (this is the fix for "it
  // locks after one rewind"). Otherwise the composer holds the user's own settled text, so ↑ does NOT rewind —
  // it moves the caret — and a reminder says why. Returns false to let the keystroke do its normal thing.
  function recallOlderPrompt(): boolean {
    if (activeUserPrompts.length === 0) {
      return false;
    }
    if (draft.trim() === "") {
      preRecallDraftRef.current = draft; // fresh start, ignoring any stale grace from a prior turn/thread
      applyRecall(activeUserPrompts.length - 1);
      return true;
    }
    if (!withinRecallGrace()) {
      flashComposerHint("Composer isn't empty — clear it to rewind to earlier messages.");
      return false;
    }
    const from = recallStepRef.current ?? activeUserPrompts.length - 1;
    applyRecall(Math.max(0, from - 1));
    return true;
  }

  // Down-arrow recall: step to a newer prompt, or exit recall (restoring the stashed draft) once we step past
  // the newest. Only meaningful while still cycling (within the grace window).
  function recallNewerPrompt(): boolean {
    // Bail when not cycling, or when the composer is empty (e.g. right after a send): there's no recalled prompt
    // on screen to step past, so ↓ shouldn't resurrect one from a stale grace window.
    if (!withinRecallGrace() || draft.trim() === "") {
      return false;
    }
    const next = (recallStepRef.current ?? 0) + 1;
    if (next >= activeUserPrompts.length) {
      exitRecall();
      setDraftCaretEnd(preRecallDraftRef.current);
      return true;
    }
    applyRecall(next);
    return true;
  }

  // Leave recall/edit mode, restoring whatever was typed before recall began.
  function cancelRecall(): boolean {
    if (recallStepRef.current === null && historyCursor === null && editingMessageId === null) {
      return false;
    }
    exitRecall();
    setDraftCaretEnd(preRecallDraftRef.current);
    return true;
  }

  // A genuine typed edit ends recall: afterwards ↑ moves the caret (Mika) and the edit is safe from a rewind
  // clobbering it. A change within ECHO_WINDOW_MS of a rewind is the recalled prompt syncing into the editor —
  // NOT typing — so it must not end recall. historyCursor is still dropped so other consumers see a fresh state.
  function onDraftInput(value: string) {
    setDraft(value);
    if (recallStepRef.current !== null && Date.now() - lastRewindAtRef.current > ECHO_WINDOW_MS) {
      recallStepRef.current = null;
      lastRewindAtRef.current = 0;
    }
    if (historyCursor !== null) {
      setHistoryCursor(null);
    }
  }

  async function sendPrompt(override?: string, opts?: { deepSearch?: boolean; promptType?: "standard" | "troubleshoot" | "email_draft" }) {
    const useDeepSearch = opts?.deepSearch ?? deepSearch;
    const prompt = (override ?? draft).trim();
    if (!prompt) {
      return;
    }
    const sourceConvId = activeConversationId; // the thread the FSE typed in (may become a fresh thread below)
    // One in-flight query PER THREAD: ignore a fresh send while THIS thread is already streaming — different
    // threads stream concurrently (multithreading). The composer shows Stop for a streaming thread, so this only
    // guards the Enter-key and the programmatic retry/regenerate/draft-email paths from double-sending into it.
    if (abortControllers.current.has(sourceConvId)) {
      return;
    }
    // A fresh send is an explicit "follow my new query": re-pin to the bottom so the streaming answer stays in
    // view even if the reader had scrolled up in the previous turn.
    stickToBottomRef.current = true;
    // Any fresh send supersedes a pending clarify prefetch — drop it so speculation never outlives its card.
    clarifyPrefetchRef.current?.dispose();
    clarifyPrefetchRef.current = null;
    clarifyPrefetchMsgRef.current = null;
    // A clarify follow-up (the "Other" path, or a chip pick with no usable prefetch) carries the original
    // question as HIDDEN context: the gateway retrieves against both, but the thread shows only what the FSE
    // typed — so the turn reads as a continuation, not a restated query. contextPrefix is consumed once.
    const contextPrefix = clarifyContextRef.current;
    clarifyContextRef.current = null;
    const backendMessage = contextPrefix ? `${contextPrefix} — ${prompt}` : prompt;

    let targetConversation: Conversation;
    try {
      targetConversation = await ensureActiveConversation();
    } catch {
      setRuntimeLabel("SQLite unavailable");
      setRuntimeTone("degraded");
      return;
    }

    setDraftFor(sourceConvId, ""); // clear the thread we sent FROM (for a new thread that's the placeholder slot)
    setVerbosityOpen(false);

    // Easter egg: a jailbreak / prompt-injection attempt gets a warded reply, never a gateway call.
    // The real defense is the worker's security preamble; this is its playful face.
    if (isInjectionAttempt(prompt)) {
      const now = Date.now();
      const { spell, flourish } = pickWard();
      const ward = `${flourish}\n${spell}\n${flourish}`;
      const wardId = nextAssistantId();
      const wardUser: ChatMessage = { id: `user-${now}`, role: "user", text: prompt, createdAt: nowLabel() };
      const wardMessage: ChatMessage = {
        id: wardId,
        role: "assistant",
        text: ward,
        createdAt: nowLabel(),
        activeVersionIndex: 0,
        versions: [{ id: `${wardId}-v1`, text: ward, state: "ready", citations: [], ward: true }]
      };
      setEditingMessageId(null);
      setHistoryCursor(null);
      updateConversationById(targetConversation.id, (conversation) => ({
        ...conversation,
        title: conversation.messages.length === 0 ? prompt.slice(0, 42) : conversation.title,
        snippet: prompt,
        updatedAt: nowLabel(),
        touchedAt: Date.now(),
        messages: [...conversation.messages, wardUser, wardMessage]
      }));
      return;
    }

    // Editing the LAST prompt regenerates its answer in place (reusing the answer's id + version
    // history so the version switcher keeps prior takes). Editing an EARLIER prompt — or a fresh
    // send — appends a brand-new turn, so the messages that followed the original stay intact.
    const targetUserPrompts = targetConversation.messages.filter((message) => message.role === "user");
    const targetLastUserId = targetUserPrompts.length ? targetUserPrompts[targetUserPrompts.length - 1].id : null;
    const regenerate = editingMessageId !== null && editingMessageId === targetLastUserId;

    const userMessage: ChatMessage = {
      id: regenerate ? editingMessageId! : `user-${Date.now()}`,
      role: "user",
      text: prompt,
      createdAt: nowLabel()
    };
    let answerID = nextAssistantId();
    let priorVersions: AnswerVersion[] = [];
    if (regenerate) {
      const editedIndex = targetConversation.messages.findIndex((message) => message.id === editingMessageId);
      const editedAnswer =
        editedIndex >= 0 && targetConversation.messages[editedIndex + 1]?.role === "assistant"
          ? targetConversation.messages[editedIndex + 1]
          : undefined;
      answerID = editedAnswer?.id ?? answerID;
      priorVersions = editedAnswer?.versions ?? [];
    }
    const pendingVersionIndex = priorVersions.length;
    const pendingAnswer: ChatMessage = {
      id: answerID,
      role: "assistant",
      text: "",
      createdAt: nowLabel(),
      activeVersionIndex: pendingVersionIndex,
      versions: [
        ...priorVersions,
        {
          id: `${answerID}-v${pendingVersionIndex + 1}`,
          text: "",
          state: "sending",
          citations: [],
          deepSearch: useDeepSearch
          // `draft` is set from the gateway answer (envelope `draft` flag) — the router auto-detects an
          // email-compose request, so the client no longer marks it up front.
        }
      ]
    };

    updateConversationById(targetConversation.id, (conversation) => {
      const base = [...conversation.messages];
      if (regenerate) {
        const index = base.findIndex((message) => message.id === editingMessageId);
        if (index >= 0) {
          const deleteCount = base[index + 1]?.role === "assistant" ? 2 : 1;
          base.splice(index, deleteCount);
        }
      }
      return {
        ...conversation,
        title: contextPrefix ? conversation.title : prompt.slice(0, 42),
        snippet: prompt,
        updatedAt: nowLabel(),
        touchedAt: Date.now(),
        messages: [...base, userMessage, pendingAnswer]
      };
    });
    setEditingMessageId(null);
    setHistoryCursor(null);

    // Coalesce streamed tokens: buffer delta text and flush at most once per animation frame, instead of
    // one setConversations per token. At 30-60 tok/s the per-token path re-rendered the whole thread AND
    // re-ran parseAnswerBlocks over the entire growing markdown on every token (O(n^2)); rAF-batching caps
    // it at ~1 render/frame. Non-delta events (answer/error/done) drain the buffer first so token order is
    // preserved. CRITICALITY: HIGH (client CPU/GC during streaming). rAF exists in the browser + vitest env.
    let pendingDelta = "";
    let pendingThought = "";
    let deltaRaf = 0;
    function flushDelta() {
      deltaRaf = 0;
      // Reasoning tokens flush BEFORE answer tokens (the model thinks, then answers) so the live thought is
      // fully in place before the answer phase flips `thinking` off.
      if (pendingThought !== "") {
        const t = pendingThought;
        pendingThought = "";
        applyEventNow({ event: "thought", data: { text: t } });
      }
      if (pendingDelta === "") {
        return;
      }
      const text = pendingDelta;
      pendingDelta = "";
      applyEventNow({ event: "delta", data: { text } });
    }
    function applyEvent(event: StreamEvent) {
      if (event.event === "thought" && typeof event.data === "object" && event.data) {
        pendingThought += (event.data as { text?: string }).text ?? "";
        if (deltaRaf === 0) {
          deltaRaf = requestAnimationFrame(flushDelta);
        }
        return;
      }
      if (event.event === "delta" && typeof event.data === "object" && event.data) {
        pendingDelta += (event.data as { text?: string }).text ?? "";
        if (deltaRaf === 0) {
          deltaRaf = requestAnimationFrame(flushDelta);
        }
        return;
      }
      // Non-delta event: cancel any pending flush frame first (else it fires orphaned, and a delta arriving
      // right after could schedule a second concurrent rAF), then drain buffered tokens synchronously so they
      // land before this event applies.
      if (deltaRaf !== 0) {
        cancelAnimationFrame(deltaRaf);
        deltaRaf = 0;
      }
      flushDelta();
      applyEventNow(event);
    }

    function applyEventNow(event: StreamEvent) {
      updateConversationById(targetConversation.id, (conversation) => ({
        ...conversation,
        messages: conversation.messages.map((message) => {
          if (message.id !== answerID || !message.versions) {
            return message;
          }
          const activeIndex = message.activeVersionIndex ?? 0;
          const version = message.versions[activeIndex] ?? message.versions[0];
          const replaceActiveVersion = (nextVersion: AnswerVersion) => {
            const nextVersions = [...message.versions!];
            nextVersions[activeIndex] = nextVersion;
            return nextVersions;
          };
          if (event.event === "stage" && typeof event.data === "object" && event.data) {
            // Live progress for the long pre-answer wait (TTFT 5-10s): the gateway reports "retrieving" when the
            // turn opens and "generating" on the first real token, so the chip says what is happening instead of
            // a generic "working". Purely cosmetic — it never changes the answer or its state machine.
            const stage = (event.data as { stage?: AnswerVersion["stage"] }).stage;
            if (stage !== "retrieving" && stage !== "generating") {
              return message; // unknown stage: ignore rather than render something meaningless
            }
            return { ...message, versions: replaceActiveVersion({ ...version, stage }) };
          }
          if (event.event === "thought" && typeof event.data === "object" && event.data) {
            // Live reasoning: accumulate the streamed thought and mark the version as still thinking, so the
            // ThoughtAccordion shows the trace filling in and stays expanded until the answer begins.
            const piece = (event.data as { text?: string }).text ?? "";
            return {
              ...message,
              versions: replaceActiveVersion({
                ...version,
                thought: (version.thought ?? "") + piece,
                thinking: true,
                state: "generating"
              })
            };
          }
          if (event.event === "answer") {
            // Model panic button: the worker flagged this prompt as an injection/jailbreak attempt
            // (the [[PROTEGO]] sentinel) and sent warded:true with no prose. Render the protego
            // easter egg — the same ward the client's instant-regex short-circuit shows — and drop
            // any partial deltas that arrived before the flag.
            if (typeof event.data === "object" && event.data && (event.data as { warded?: boolean }).warded) {
              const { spell, flourish } = pickWard();
              return {
                ...message,
                entities: [],
                versions: replaceActiveVersion({
                  ...version,
                  text: `${flourish}\n${spell}\n${flourish}`,
                  structured: undefined,
                  citations: [],
                  ward: true,
                  rawStream: undefined,
                  state: "generating"
                })
              };
            }
            const answer = normalizeStructuredAnswer(event.data);
            if (!answer) {
              return {
                ...message,
                versions: replaceActiveVersion({
                  ...version,
                  text: "The gateway returned an answer shape the Chat surface cannot safely render.",
                  state: "blocked",
                  errorCode: "invalid_answer_envelope",
                  safeNextAction: "Check the gateway answer schema and try again."
                })
              };
            }
            return {
              ...message,
              // Entities are retrieval-derived (gateway envelope) — the renderer links only these
              // in the prose, which is the injection defense (content-security.md §2).
              entities: normalizeEntities(event.data),
              versions: replaceActiveVersion({
                ...version,
                rawStream: undefined,
                text: answerPlainText({ ...version, structured: answer, citations: answer.citations }),
                structured: answer,
                citations: answer.citations,
                thought: answer.thought ?? version.thought,
                thinking: false, // the answer envelope is here — reasoning is done, collapse it
                // The router auto-detects an email-compose request and flags the envelope; the client renders
                // the editable DraftEmailCard off this instead of a manual toggle.
                draft: Boolean((event.data as { draft?: boolean }).draft),
                // Present => the answer ESCALATED to the past-correspondence email corpus (docs+cases missed);
                // the client renders it as an email (subject + "John S." sender + date) off this header.
                emailSource: (event.data as { email_source?: EmailSourceMeta }).email_source,
                // Companion spotlight for the right-panel Canvas (gateway-decided). Version-bound: a regenerated
                // answer without a canvas clears it; switching versions re-derives the panel from this field.
                canvas: answer.canvas,
                state: "generating"
              })
            };
          }
          if (event.event === "delta" && typeof event.data === "object" && event.data) {
            // Append streamed tokens live, keeping the RAW markdown so the renderer can structure it
            // into the answer card as it grows (parseAnswerBlocks tolerates partial markdown). The
            // final "answer" event swaps in the validated structured envelope + citations. Tokens are
            // already scrubbed by the worker; structure is decided at render, text stays escaped.
            const piece = (event.data as { text?: string }).text ?? "";
            const currentRaw = (version.rawStream ?? version.text ?? "") + piece;
            const { thought, text } = demuxStreamingThought(currentRaw);
            return {
              ...message,
              versions: replaceActiveVersion({
                ...version,
                rawStream: currentRaw,
                text,
                thought: thought || version.thought,
                thinking: false, // answer tokens are flowing — the reasoning phase is over
                state: "generating"
              })
            };
          }
          if (event.event === "error" && typeof event.data === "object" && event.data) {
            const data = event.data as { code?: string; message?: string; safe_next_action?: string };
            return {
              ...message,
              versions: replaceActiveVersion(
                {
                  ...version,
                  rawStream: undefined,
                  text: data.message ?? "The local runtime did not return a grounded answer.",
                  thinking: false,
                  state: "blocked",
                  errorCode: data.code,
                  safeNextAction: data.safe_next_action
                }
              )
            };
          }
          if (event.event === "done") {
            return {
              ...message,
              versions: replaceActiveVersion({
                ...version,
                rawStream: undefined,
                thinking: false,
                state: version.state === "blocked" ? "blocked" : "ready"
              })
            };
          }
          return message;
        })
      }));
    }

    const controller = new AbortController();
    abortControllers.current.set(targetConversation.id, controller);
    setStreamingConvs((prev) => ({ ...prev, [targetConversation.id]: true }));
    try {
      await streamChat(
        {
          session_id: targetConversation.id,
          message: backendMessage,
          stream: true,
          prompt_type: opts?.promptType ?? "troubleshoot",
          verbosity,
          deep_search: useDeepSearch,
          model: answerModel,
          think,
          scoped_entity: scopedEntity ? { type: scopedEntity.type, ref: scopedEntity.ref, label: scopedEntity.label } : undefined,
          // The clarify path already inlines its context into backendMessage, so only a plain follow-up
          // threads the conversation-so-far for the gateway to rewrite against.
          history: contextPrefix ? undefined : buildChatHistory(targetConversation.messages)
        },
        applyEvent,
        controller.signal
      );
      // Drain any tokens still buffered when the stream ends (a trailing `done` normally flushes; this
      // covers a stream that closes without one, so the last tokens are never dropped).
      flushDelta();
    } catch {
      if (controller.signal.aborted) {
        // FSE stopped the query mid-flight (the Stop button). Cancel any buffered flush frame, drop the pending
        // turn, and return the typed prompt to the composer so it can be edited and resent. A regenerate keeps
        // its earlier takes (the prompt stays in the thread as the user message), so only its pending take is
        // dropped and the box is left alone.
        if (deltaRaf !== 0) {
          cancelAnimationFrame(deltaRaf);
          deltaRaf = 0;
        }
        const regenerateKeepsTurn = regenerate && priorVersions.length > 0;
        updateConversationById(targetConversation.id, (conversation) => {
          if (regenerateKeepsTurn) {
            return {
              ...conversation,
              messages: conversation.messages.map((message) =>
                message.id === answerID && message.versions
                  ? { ...message, versions: priorVersions, activeVersionIndex: priorVersions.length - 1 }
                  : message
              )
            };
          }
          return {
            ...conversation,
            messages: conversation.messages.filter(
              (message) => message.id !== userMessage.id && message.id !== answerID
            )
          };
        });
        if (!regenerateKeepsTurn) {
          // Restore the prompt into the ABORTED thread's box (only when empty), so returning to that thread shows
          // it ready to edit and resend — even if the FSE has since switched to another thread.
          setDraftsByConv((prev) =>
            (prev[targetConversation.id] ?? "").trim() === "" ? { ...prev, [targetConversation.id]: prompt } : prev
          );
        }
      } else {
        applyEvent({
          event: "error",
          data: {
            code: "gateway_unreachable",
            message: "The gateway did not accept the chat request.",
            safe_next_action: "Start the Go gateway and try again."
          }
        });
        applyEvent({ event: "done", data: { status: "blocked" } });
      }
    } finally {
      // Release THIS thread's in-flight marker only if it's still ours — a superseding send in the SAME thread
      // would have replaced it. This flips that thread's composer from Stop back to Send (other threads untouched).
      if (abortControllers.current.get(targetConversation.id) === controller) {
        abortControllers.current.delete(targetConversation.id);
        setStreamingConvs((prev) => {
          if (!prev[targetConversation.id]) {
            return prev;
          }
          const next = { ...prev };
          delete next[targetConversation.id];
          return next;
        });
      }
    }
  }

  // The "search the manuals" nudge: cases came up empty, so re-ask the last question with Deep Search
  // forced on (and latch the toggle on, so follow-ups stay deep). Appends a fresh turn.
  function retryWithDeepSearch() {
    const lastUser = [...activeConversation.messages].reverse().find((message) => message.role === "user");
    if (!lastUser) {
      return;
    }
    setDeepSearch(true);
    void sendPrompt(lastUser.text, { deepSearch: true });
  }

  // Regenerate an email draft: re-run the last user prompt, appending a fresh drafted turn. The prompt still
  // carries the "draft an email…" phrasing, so the router re-detects the email intent — no mode to force.
  function regenerateDraft() {
    const lastUser = [...activeConversation.messages].reverse().find((message) => message.role === "user");
    if (!lastUser) {
      return;
    }
    void sendPrompt(lastUser.text);
  }

  // One-click draft customer email: compose a helpful email based on Patronus's LAST answer — the one this
  // button sits on — without the engineer re-typing anything. Scoped to the last answer, NOT "this conversation":
  // a multi-topic thread would otherwise confuse the draft (an earlier topic could hijack it). This matches the
  // backend, which already narrows retrieval + context-weaving to the last exchange (lastExchange). The old
  // "summarizing this procedure and resolution" phrasing also pushed it toward an unrelated case recap.
  // onDraftEmail is wired only to the last message.
  function handleDraftCustomerEmail() {
    void sendPrompt("Draft an email to the customer based on your last answer.", {
      promptType: "email_draft"
    });
  }

  // Build the assistant turn from a prefetched answer (instant path) — one ready version, entities attached.
  function bufferedToMessage(answerID: string, buffered: BufferedClarifyAnswer): ChatMessage {
    return {
      id: answerID,
      role: "assistant",
      text: buffered.version.text,
      createdAt: nowLabel(),
      entities: buffered.entities,
      activeVersionIndex: 0,
      versions: [{ ...buffered.version, id: `${answerID}-v1` }]
    };
  }

  // Fill a "working" placeholder assistant with the prefetched answer once it lands.
  function fillAssistant(conversationId: string, answerID: string, buffered: BufferedClarifyAnswer) {
    updateConversationById(conversationId, (conversation) => ({
      ...conversation,
      messages: conversation.messages.map((message) =>
        message.id === answerID
          ? {
              ...message,
              text: buffered.version.text,
              entities: buffered.entities,
              activeVersionIndex: 0,
              versions: [{ ...buffered.version, id: `${answerID}-v1` }]
            }
          : message
      )
    }));
  }

  // A prefetch that failed AFTER the FSE committed to it: turn the placeholder into a blocked note they can retry.
  function fillAssistantError(conversationId: string, answerID: string) {
    updateConversationById(conversationId, (conversation) => ({
      ...conversation,
      messages: conversation.messages.map((message) =>
        message.id === answerID
          ? {
              ...message,
              versions: [
                {
                  id: `${answerID}-v1`,
                  text: "I couldn't finish pulling that up — send it again and I'll retry.",
                  state: "blocked",
                  citations: [],
                  errorCode: "prefetch_failed"
                }
              ]
            }
          : message
      )
    }));
  }

  // The FSE tapped an instrument chip. If its answer was prefetched (ready), splice it in THIS frame — zero
  // latency. If it is still generating, splice a "working" placeholder and fill it the moment the prefetch
  // lands (all other options are abandoned by the controller). No usable prefetch falls back to a normal
  // grounded send that carries the original question as hidden context. The user bubble shows the natural
  // short reply ("It's a Ginkgo"); the backend query threaded BOTH the question and the instrument.
  function answerClarify(instrument: string) {
    const convo = activeConversation;
    const originalQuestion = [...convo.messages].reverse().find((message) => message.role === "user")?.text ?? "";
    const controller = clarifyPrefetchRef.current;

    // Take ownership of the controller: detach it from the effect's view so the upcoming splice (which changes
    // the tail) cannot trigger an effect that aborts the pick mid-flight. We dispose it ourselves when done.
    clarifyPrefetchRef.current = null;
    clarifyPrefetchMsgRef.current = null;

    const status = controller?.status(instrument);
    if (!controller || status === undefined || status === "error") {
      controller?.dispose();
      clarifyContextRef.current = originalQuestion || null;
      void sendPrompt(`It's a ${instrument}`);
      return;
    }

    const now = Date.now();
    const userMessage: ChatMessage = { id: `user-${now}`, role: "user", text: `It's a ${instrument}`, createdAt: nowLabel() };
    const answerID = nextAssistantId();
    const appendPair = (assistant: ChatMessage) => {
      setEditingMessageId(null);
      setHistoryCursor(null);
      updateConversationById(convo.id, (conversation) => ({
        ...conversation,
        snippet: userMessage.text,
        updatedAt: nowLabel(),
        touchedAt: Date.now(),
        messages: [...conversation.messages, userMessage, assistant]
      }));
    };

    const buffered = controller.get(instrument); // synchronous — defined iff ready
    if (buffered) {
      appendPair(bufferedToMessage(answerID, buffered));
      controller.dispose();
      return;
    }

    // Still generating: append the natural reply + a "working" placeholder assistant (its aria-busy/StatusChip
    // IS the "working on it" indicator), then fill it the moment the pick resolves.
    appendPair({
      id: answerID,
      role: "assistant",
      text: "",
      createdAt: nowLabel(),
      activeVersionIndex: 0,
      versions: [{ id: `${answerID}-v1`, text: "", state: "sending", citations: [] }]
    });
    controller.pick(instrument).then(
      (result) => {
        fillAssistant(convo.id, answerID, result);
        controller.dispose();
      },
      (err) => {
        if (err === PREFETCH_DISPOSED) {
          return; // torn down elsewhere (thread switch / new send); that path owns the UI
        }
        fillAssistantError(convo.id, answerID);
        controller.dispose();
      }
    );
  }

  // "Other": none of the proposed instruments fit. Drop the speculative batch, then focus an EMPTY composer —
  // but stash the original question so the typed follow-up sends WITH it as hidden context (a continuation, not
  // a restated query). sendPrompt reads clarifyContextRef and composes the backend message while the thread
  // shows only what the FSE typed.
  function answerClarifyOther() {
    const originalQuestion = [...activeConversation.messages].reverse().find((message) => message.role === "user")?.text ?? "";
    clarifyPrefetchRef.current?.dispose();
    clarifyPrefetchRef.current = null;
    clarifyPrefetchMsgRef.current = null;
    clarifyContextRef.current = originalQuestion || null;
    setDraft("");
    focusComposer();
  }

  // Enter=send, Shift+Enter=newline, list continuation, ↑/↓ recall, Escape cancel, and table-paste→Markdown all
  // live inside the Lexical composer now (LexicalComposerInput's KeyBindingsPlugin), wired via the onSend /
  // onRecall* / onPasteTsv props above — the editor owns the caret, so this component no longer touches it.

  const shellClass = useMemo(() => {
    return ["shell", panels.historyOpen ? "hist" : "", panels.disclosureOpen ? "panel" : ""]
      .filter(Boolean)
      .join(" ");
  }, [panels.disclosureOpen, panels.historyOpen]);

  return (
    <main className="app-shell" data-motion="standard" data-surface={surfaceState.surface}>
      <div className="canvas" aria-hidden="true">
        <div className="blob b1" />
        <div className="blob b2" />
        <div className="blob b3" />
      </div>
      <div className="frame">
        <header className="top">
          <div className="brand-lockup">
            <h1 className="brand">
              <button
                type="button"
                className="brand-btn"
                ref={guideInvokerRef}
                aria-haspopup="dialog"
                aria-expanded={guideOpen}
                title="User guide"
                onClick={() => { setIsCmdPaletteOpen(false); setSettingsOpen(false); setGuideOpen(true); }}
              >
                <PatronusMark size={24} className="brand-mark" />
                <span className="brand-name">Patronus<span className="dot">.</span></span>
              </button>
            </h1>
            {/* OPERATOR INFORMATION, so it lives on the operator surface. Which model is loaded and
                whether Ollama is reachable is something an operator acts on; an FSE mid-answer cannot,
                and a permanently-green pill beside the brand is chrome that earns no attention. If the
                runtime is actually down the answer path says so where it matters — in the answer. */}
            {surfaceState.surface === "admin" ? (
              <span className={`runtime-pill ${runtimeTone}`} aria-live="polite" title={runtimeLabel}>
                <span className="runtime-dot" aria-hidden="true" />
                <span className="runtime-pill-label">{runtimeLabel}</span>
              </span>
            ) : null}
          </div>
          <CommandPalette
            isOpen={isCmdPaletteOpen}
            onOpen={() => { setSettingsOpen(false); setIsCmdPaletteOpen(true); }}
            onClose={() => setIsCmdPaletteOpen(false)}
            conversations={conversations}
            activeConversationId={activeConversation.id}
            onSelectConversation={(id) => {
              setActiveConversationId(id);
              if (viewport !== "wide") dispatchPanel({ type: "closeHistory" });
            }}
            onNewConversation={() => void createConversation()}
            onToggleTheme={() => setTheme((t) => (t === "sunlight" ? "dark" : "sunlight"))}
            theme={theme}
            answerModel={answerModel}
            onSelectModel={setAnswerModel}
            deepSearch={deepSearch}
            onToggleDeepSearch={() => setDeepSearch(!deepSearch)}
            onOpenAdmin={requestAdmin}
            onStartTour={() => setTourOpen(true)}
            onOpenUserGuide={() => setGuideOpen(true)}
          />
          <button
            type="button"
            className="theme-toggle"
            aria-pressed={theme === "sunlight"}
            title={theme === "sunlight" ? "Switch to dark" : "Sunlight mode — high contrast for glare"}
            aria-label={theme === "sunlight" ? "Switch to dark theme" : "Switch to sunlight high-contrast theme"}
            onClick={() => setTheme((t) => (t === "sunlight" ? "dark" : "sunlight"))}
          >
            {theme === "sunlight" ? <Moon size={16} /> : <Sun size={16} />}
          </button>
          {/* THE BADGE IS CONDITIONAL NOW, and that is a change rather than a tidy-up. It was always
              visible because clicking it opened the passcode modal — that WAS the way in, so hiding it
              would have hidden the only route to the admin surface. ADR-0017 removed the modal: a
              person whose role lacks admin.access has no way in at all, so a button that silently does
              nothing is worse than no button. The gateway refuses the routes independently; this only
              decides whether to offer the door. */}
          {isAdmin ? (
            <button
              type="button"
              className={`admin-badge ${surfaceState.surface === "admin" ? "is-active" : ""}`}
              aria-pressed={surfaceState.surface === "admin"}
              aria-keyshortcuts="Meta+Shift+A Control+Shift+A"
              title="Admin workspace (⌘/Ctrl+Shift+A)"
              onClick={() => (surfaceState.surface === "admin" ? dispatchSurface({ type: "goChat" }) : requestAdmin())}
            >
              <ShieldCheck size={16} />
              <span className="admin-badge-label">Admin</span>
              {/* The cleaner's READY state used to ride along here. It is not news: the badge is a way
                  IN to the operator surface, and the cleaner's own status card states it once, in the
                  place an operator would go to act on it. A second copy on a navigation control is the
                  same fact in two places. */}
            </button>
          ) : null}
          <div className="header-settings">
            <button
              type="button"
              className="avatar-btn"
              ref={settingsInvokerRef}
              aria-haspopup="dialog"
              aria-expanded={settingsOpen}
              aria-label="User settings"
              onClick={() => { setIsCmdPaletteOpen(false); setSettingsOpen(true); }}
            >
              <UserCircle size={24} />
            </button>
            <UserSettingsSheet open={settingsOpen} onClose={closeSettings} invokerRef={settingsInvokerRef} />
            {tourOpen ? <GuidedTour onClose={() => setTourOpen(false)} /> : null}
            <UserGuide open={guideOpen} onClose={() => setGuideOpen(false)} invokerRef={guideInvokerRef} />
          </div>
        </header>

      {surfaceState.surface === "admin" ? (
        <AdminSurface cleanerStatus={cleanerStatus} onExit={() => dispatchSurface({ type: "goChat" })} />
      ) : (
      <section className={shellClass} aria-label="Chat workspace">
        <HistoryPanel
          conversations={conversations}
          activeConversationId={activeConversation.id}
          visible={panels.historyOpen}
          archivedOpen={archivedOpen}
          onNew={() => void createConversation()}
          onSelect={(id) => {
            setActiveConversationId(id);
            if (viewport !== "wide") {
              dispatchPanel({ type: "closeHistory" });
            }
          }}
          onPin={togglePinned}
          onArchive={archiveConversation}
          onDelete={deleteConversation}
          onEntityOpen={openDisclosure}
          incoming={incoming}
          acceptingPatronusId={acceptingPatronusId}
          onAcceptPatronus={beginAcceptPatronus}
          onDismissPatronus={dismissPatronus}
          onClose={() => dispatchPanel({ type: "closeHistory" })}
          onToggleArchived={() => setArchivedOpen((open) => !open)}
        />

        <section className="col chat-col" data-layout="center-capped" aria-labelledby="chat-title">
          <h2 className="sr-only" id="chat-title">{activeConversation.title}</h2>
          <div className="chat-stack">
            {/* aria-busy holds the polite log's announcements while tokens stream, so a screen reader hears the
                completed answer once instead of a per-frame token dribble (Assessment A: streaming live-region). */}
            <div className="thread" role="log" aria-live="polite" aria-busy={streaming || undefined} ref={threadRef} onScroll={onThreadScroll}>
              {activeConversation.receivedFrom ? (
                <div className="patronus-banner" role="note">
                  <PatronusMark size={14} aria-hidden="true" />
                  Carried by a Patronus from {activeConversation.receivedFrom}
                </div>
              ) : null}
              {activeConversation.messages.length === 0 ? (
                <EmptyThread onSelectPrompt={setDraftCaretEnd} />
              ) : (
                <div className="thread-track">
                {turnGroups.map((group) => (
                  <div key={group.id} className="turn-group">
                    {group.items.map(({ message, index }) => (
                      <MessageBubble
                        key={message.id}
                        message={message}
                        editable
                        isEditing={message.id === editingMessageId}
                        onEntityOpen={openDisclosure}
                        onEditPrompt={editPrompt}
                        onShare={openSharePopover}
                        onDeepSearch={index === activeConversation.messages.length - 1 ? retryWithDeepSearch : undefined}
                        onRegenerateDraft={index === activeConversation.messages.length - 1 ? regenerateDraft : undefined}
                        onDraftEmail={index === activeConversation.messages.length - 1 ? handleDraftCustomerEmail : undefined}
                        onViewSpotlight={index === activeConversation.messages.length - 1 ? openCanvas : undefined}
                        onClarify={index === activeConversation.messages.length - 1 ? answerClarify : undefined}
                        onClarifyOther={index === activeConversation.messages.length - 1 ? answerClarifyOther : undefined}
                        onCopy={(text) => void navigator.clipboard?.writeText(text)}
                        completedSteps={completedSteps}
                        onToggleStep={handleToggleStep}
                        onVersionChange={(messageId, activeVersionIndex) => {
                          updateConversation((conversation) => ({
                            ...conversation,
                            messages: conversation.messages.map((item) =>
                              item.id === messageId ? { ...item, activeVersionIndex } : item
                            )
                          }));
                        }}
                      />
                    ))}
                  </div>
                ))}
                </div>
              )}
            </div>
            {showJumpLatest ? (
              <button type="button" className="jump-latest" onClick={jumpToLatest} aria-label="Jump to latest">
                <ChevronDown size={16} aria-hidden="true" />
                <span>Jump to latest</span>
              </button>
            ) : null}
          </div>
          {restoreNotice && (
            <div className="cold-banner" role="status">
              <Info size={16} aria-hidden />
              <span className="cold-banner-text">
                This chat was moved to cold storage to save space and has been restored — pick up where you left off.
              </span>
              <button type="button" className="cold-banner-dismiss" onClick={dismissRestoreNotice} aria-label="Dismiss cold-storage notice">
                <X size={16} />
              </button>
            </div>
          )}
          {profileConfigured === false && !profileBannerDismissed && (
            <div className="cold-banner" role="note">
              <UserCircle size={16} aria-hidden />
              <button
                type="button"
                className="cold-banner-text profile-banner-action"
                onClick={() => setSettingsOpen(true)}
              >
                Add your job title so Patronus can sign your emails with your role →
              </button>
              <button type="button" className="cold-banner-dismiss" onClick={dismissProfileBanner} aria-label="Dismiss profile setup prompt">
                <X size={16} />
              </button>
            </div>
          )}
          {composerHint && (
            <div className="composer-hint" role="status" aria-live="polite">
              {composerHint}
            </div>
          )}
          <Composer
            draft={draft}
            editMode={editMode}
            scopedEntity={scopedEntity}
            onClearScope={() => setScopedEntity(null)}
            verbosity={verbosity}
            verbosityOpen={verbosityOpen}
            deepSearch={deepSearch}
            answerModel={answerModel}
            think={think}
            patronusWaiting={panels.historyOpen ? 0 : incoming.length}
            onDeepSearchChange={setDeepSearch}
            onAnswerModelChange={setAnswerModel}
            onThinkChange={setThink}
            onDraftChange={onDraftInput}
            onRecallOlder={recallOlderPrompt}
            onRecallNewer={recallNewerPrompt}
            onCancelRecall={cancelRecall}
            onPasteTsv={tsvToMarkdownTable}
            composerRef={composerRef}
            onSend={() => void sendPrompt()}
            streaming={streaming}
            onStop={() => abortControllers.current.get(activeConversationId)?.abort()}
            onNewConversation={() => void createConversation()}
            onToggleHistory={() => dispatchPanel({ type: "toggleHistory", viewport })}
            onVerbosityOpenChange={setVerbosityOpen}
            onVerbosityChange={setVerbosity}
          />
        </section>

        <RightPanel
          disclosure={disclosure}
          status={disclosureStatus}
          pendingLabel={activeDisclosureId}
          hasDisclosure={disclosureOpened}
          canvas={activeCanvas}
          mode={rightPanelMode}
          onModeChange={setRightPanelMode}
          visible={panels.disclosureOpen}
          sheet={panels.mobileSheet === "disclosure"}
          onClose={() => dispatchPanel(viewport === "phone" ? { type: "closeSheet" } : { type: "closeDisclosure" })}
          // BUSINESS PURPOSE: Wire drill-down row navigation for related cases, companion canvas jump links,
          //   document disclosures, and suggested prompt resolutions.
          // CRITICALITY: HIGH (enables seamless lateral investigation between cases, documents, and the part spotlight).
          // INTERCONNECTIONS: Invoked by RightPanel offer items; drives openDisclosure, setRightPanelMode, and composer draft.
          onOpenRow={(ref, row) => {
            if (ref === "canvas" || (row && /canvas|spotlight/i.test(row.meta + " " + row.title))) {
              setRightPanelMode("canvas");
              return;
            }
            if (ref.startsWith("doc:")) {
              openDisclosure({ id: ref, kind: "document", label: row?.title ?? ref });
              return;
            }
            const caseMatch = row?.meta?.match(/Case\s+(\d+)/i) ?? ref.match(/^case-(\d+)$/i) ?? (ref.length >= 4 && /^\d+$/.test(ref) ? [null, ref] : null);
            if (caseMatch && caseMatch[1]) {
              const caseNum = caseMatch[1].padStart(8, "0");
              openDisclosure({ id: caseNum, kind: "case", label: row?.title ?? `Case ${caseNum}` });
              return;
            }
            if (row && (/suggested resolutions/i.test(row.meta ?? "") || ref.startsWith("res-"))) {
              setDraft(`How do I ${row.title.toLowerCase()}?`);
              focusComposer();
              return;
            }
            openDisclosure({ id: ref, kind: "case", label: row?.title ?? `Case ${ref}` });
          }}
          onScopeEntity={(scope) => {
            setScopedEntity(scope);
            focusComposer();
          }}
        />
      </section>
      )}
      </div>
      {sharePopover ? (
        <SharePopover
          anchor={sharePopover.anchor}
          onPick={sendPatronus}
          onClose={() => setSharePopover(null)}
        />
      ) : null}
      {patronusToast ? <PatronusToast toast={patronusToast} /> : null}
    </main>
  );
}

// Recipient picker for "Send a Patronus" — a fixed-position popover anchored under the share button
// (fixed so the thread's own overflow can't clip it — components.md). Closes on Escape / outside
// click / scroll; first colleague focused on open.
function composeClarifyQuery(originalQuestion: string, instrument: string): string {
  return `${originalQuestion.trim()} — it's a ${instrument}`;
}

// A prefetched clarify answer, buffered client-side: the completed answer version plus its retrieval entities,
// ready to splice into the thread the instant the FSE picks that instrument.
interface BufferedClarifyAnswer {
  version: AnswerVersion;
  entities: EntityRef[];
}

// fetchClarifyAnswer runs one instrument-specific query to completion and buffers the final answer. It mirrors
// sendPrompt's stream handling but accumulates into locals instead of the live thread (no partial tokens are
// shown — a prefetch is invisible until picked). Reused for the "working" path too, so a not-yet-ready pick
// resolves through the same buffer. Rejects only on abort (signal) — the caller treats that as "dropped".
async function fetchClarifyAnswer(
  sessionId: string,
  backendMessage: string,
  verbosity: Verbosity,
  deepSearch: boolean,
  model: AnswerModel,
  think: boolean,
  versionId: string,
  signal: AbortSignal
): Promise<BufferedClarifyAnswer> {
  let text = "";
  let structured: StructuredAnswer | undefined;
  let citations: Citation[] = [];
  let figures: Figure[] | undefined;
  let entities: EntityRef[] = [];
  let ward = false;
  let blocked = false;
  let errorCode: string | undefined;
  let safeNextAction: string | undefined;

  await streamChat(
    {
      session_id: sessionId,
      message: backendMessage,
      stream: true,
      prompt_type: "troubleshoot",
      verbosity,
      deep_search: deepSearch,
      model,
      think
    },
    (event: StreamEvent) => {
      if (event.event === "answer") {
        if (isRecord(event.data) && (event.data as { warded?: boolean }).warded) {
          const { spell, flourish } = pickWard();
          text = `${flourish}\n${spell}\n${flourish}`;
          ward = true;
          structured = undefined;
          citations = [];
          return;
        }
        const answer = normalizeStructuredAnswer(event.data);
        if (!answer) {
          blocked = true;
          errorCode = "invalid_answer_envelope";
          safeNextAction = "Check the gateway answer schema and try again.";
          text = "The gateway returned an answer shape the Chat surface cannot safely render.";
          return;
        }
        structured = answer;
        citations = answer.citations;
        figures = answer.figures;
        entities = normalizeEntities(event.data);
        text = answerPlainText({ id: versionId, text, citations, structured: answer, state: "generating" });
      } else if (event.event === "delta" && isRecord(event.data)) {
        text += (event.data as { text?: string }).text ?? "";
      } else if (event.event === "error" && isRecord(event.data)) {
        const data = event.data as { code?: string; message?: string; safe_next_action?: string };
        blocked = true;
        text = data.message ?? "The local runtime did not return a grounded answer.";
        errorCode = data.code;
        safeNextAction = data.safe_next_action;
      }
    },
    signal
  );

  return {
    version: {
      id: versionId,
      text,
      citations,
      figures,
      structured,
      state: blocked ? "blocked" : "ready",
      errorCode,
      safeNextAction,
      ward,
      deepSearch
    },
    entities
  };
}





// buildChatHistory turns the conversation-so-far into the recent turns the gateway uses to rewrite a
// follow-up into a standalone query. It keeps the last few real exchanges (user prompts + ready, grounded
// answers), skipping ward easter-eggs and clarify prompts (noise for the rewrite), and truncates each turn
// so the request body stays small. Returns undefined when there is nothing useful to send.
const HISTORY_MAX_TURNS = 6;
const HISTORY_USER_CHARS = 1500;
const HISTORY_ANSWER_CHARS = 1200;

function buildChatHistory(messages: ChatMessage[]): ChatTurn[] | undefined {
  const turns: ChatTurn[] = [];
  for (const message of messages) {
    if (message.role === "user") {
      const content = message.text.trim();
      if (content) {
        turns.push({ role: "user", content: content.slice(0, HISTORY_USER_CHARS) });
      }
      continue;
    }
    const version = message.versions?.[message.activeVersionIndex ?? 0];
    if (!version || version.ward || version.structured?.clarify || version.state !== "ready") {
      continue;
    }
    const content = answerPlainText(version).trim();
    if (content) {
      turns.push({ role: "assistant", content: content.slice(0, HISTORY_ANSWER_CHARS) });
    }
  }
  const recent = turns.slice(-HISTORY_MAX_TURNS);
  return recent.length ? recent : undefined;
}


// Tip — the app's styled, instant tooltip (see the verbosity .vtip), shared across the composer controls so
// every button speaks one visual language instead of the browser's delayed native `title`. `text` mirrors the
// wrapped control's aria-label, so the tip is aria-hidden (screen-reader users already hear the label). `side`
// picks the open direction; left-rail buttons open to the right so the tip never lands over the stacked sibling.
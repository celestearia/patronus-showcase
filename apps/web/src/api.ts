import type {
  AuthSessionResponse,
  AdminUsersPage,
  AdminLauncherResponse,
  BulkThreadActionKind,
  BulkThreadActionResponse,
  ChatRequest,
  CorporaPage,
  SourcesPage,
  StoragePage,
  SalesforceCleanRequest,
  SalesforceCleanResponse,
  ParseDocumentRequest,
  ParseDocumentResponse,
  BatchCleanRequest,
  BatchCleanResponse,
  CreateChatSessionResponse,
  CleanerStatus,
  DisclosureData,
  HealthResponse,
  ReingestLogs,
  ReingestStatus,
  ReingestTrigger,
  UserCacheSettings,
  UserMemorySettings,
  ProfileUpdate,
  UserSettingsResponse,
  AdminDBPage,
  AdminModelsPage,
  AdminRolesPage,
  AdminSettingsPage,
  UploadResponse
} from "./types";

export interface StreamEvent {
  event: string;
  data: unknown;
}

export function parseSSEEvents(chunk: string): StreamEvent[] {
  const events: StreamEvent[] = [];
  const blocks = chunk.split(/\n\n+/).filter(Boolean);

  for (const block of blocks) {
    let event = "message";
    const dataLines: string[] = [];
    for (const line of block.split(/\n/)) {
      if (line.startsWith("event: ")) {
        event = line.slice("event: ".length);
      }
      if (line.startsWith("data: ")) {
        dataLines.push(line.slice("data: ".length));
      }
    }
    if (dataLines.length > 0) {
      const rawData = dataLines.join("\n");
      try {
        events.push({ event, data: JSON.parse(rawData) });
      } catch {
        events.push({ event, data: rawData });
      }
    }
  }

  return events;
}

export async function streamChat(
  request: ChatRequest,
  onEvent: (event: StreamEvent) => void,
  signal?: AbortSignal
): Promise<void> {
  const response = await fetch("/api/chat", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify(request),
    signal
  });

  if (!response.ok || !response.body) {
    throw new Error(`chat_request_failed:${response.status}`);
  }

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  for (;;) {
    const { value, done } = await reader.read();
    if (done) {
      break;
    }
    buffer += decoder.decode(value, { stream: true });
    const parts = buffer.split(/\n\n/);
    buffer = parts.pop() ?? "";
    for (const part of parts) {
      for (const event of parseSSEEvents(`${part}\n\n`)) {
        onEvent(event);
      }
    }
  }

  if (buffer.trim() !== "") {
    for (const event of parseSSEEvents(buffer)) {
      onEvent(event);
    }
  }
}

export async function fetchGatewayHealth(): Promise<HealthResponse> {
  const response = await fetch("/healthz", { credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`gateway_health_failed:${response.status}`);
  }
  return response.json() as Promise<HealthResponse>;
}

export async function createGatewayChatSession(): Promise<CreateChatSessionResponse> {
  const response = await fetch("/api/chat/sessions", {
    method: "POST",
    credentials: "same-origin"
  });
  if (!response.ok) {
    throw new Error(`chat_session_create_failed:${response.status}`);
  }
  return response.json() as Promise<CreateChatSessionResponse>;
}

// ChatSessionStatus is a session's cold-storage state, used to drive the persistent "restored from cold
// storage" banner and to know whether reopening will rehydrate.
export interface ChatSessionStatus {
  id: string;
  compressed: boolean;
  restore_notice: boolean;
  message_count: number;
}

// fetchChatSessionStatus reads one owned session's cold-storage status. A 404 (unknown, foreign, or a session
// never persisted server-side) resolves to null so the caller simply shows no banner instead of erroring.
export async function fetchChatSessionStatus(id: string): Promise<ChatSessionStatus | null> {
  const response = await fetch(`/api/chat/sessions/${encodeURIComponent(id)}`, { credentials: "same-origin" });
  if (response.status === 404) {
    return null;
  }
  if (!response.ok) {
    throw new Error(`chat_session_status_failed:${response.status}`);
  }
  return response.json() as Promise<ChatSessionStatus>;
}

// dismissChatSessionNotice clears the cold-storage banner for a session (best-effort — the caller has already
// hidden it optimistically).
export async function dismissChatSessionNotice(id: string): Promise<void> {
  await fetch(`/api/chat/sessions/${encodeURIComponent(id)}/dismiss-notice`, {
    method: "POST",
    credentials: "same-origin"
  });
}

// deleteChatSession permanently removes a server-backed session (and its turns). Throws on a non-OK response so
// the caller can surface a degraded state — the client has already removed the row locally.
export async function deleteChatSession(id: string): Promise<void> {
  const response = await fetch(`/api/chat/sessions/${encodeURIComponent(id)}`, { method: "DELETE", credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`chat_session_delete_failed:${response.status}`);
  }
}

// setChatSessionArchived persists a session's archived flag so archive/unarchive survives a reload. Throws on a
// non-OK response; the client has already updated the row locally.
export async function setChatSessionArchived(id: string, archived: boolean): Promise<void> {
  const response = await fetch(`/api/chat/sessions/${encodeURIComponent(id)}/archive`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ archived })
  });
  if (!response.ok) {
    throw new Error(`chat_session_archive_failed:${response.status}`);
  }
}

// GatewayChatSessionListItem is one row of the server-side session browser.
export interface GatewayChatSessionListItem {
  id: string;
  title: string;
  snippet: string;
  updated_at: string;
  message_count: number;
  compressed: boolean;
  archived: boolean;
  restore_notice: boolean;
}

// listGatewayChatSessions lists the local user's chats from the SERVER (newest first) so history survives a
// cleared browser. Throws on a non-OK response; the caller falls back to its local cache.
export async function listGatewayChatSessions(): Promise<GatewayChatSessionListItem[]> {
  const response = await fetch("/api/chat/sessions", { credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`chat_sessions_list_failed:${response.status}`);
  }
  const data = (await response.json()) as { sessions?: GatewayChatSessionListItem[] };
  return data.sessions ?? [];
}

// GatewayChatMessage is one persisted turn returned when reopening a chat. `citations` is raw (the caller
// normalizes it — the shape is source_type, not the client's sourceType).
export interface GatewayChatMessage {
  role: "user" | "assistant";
  text: string;
  citations: unknown;
  created_at: string;
}

// fetchChatSessionMessages loads a session's turns for display when it is reopened (read-only — it does not
// rehydrate cold storage; sending a message does).
export async function fetchChatSessionMessages(id: string): Promise<GatewayChatMessage[]> {
  const response = await fetch(`/api/chat/sessions/${encodeURIComponent(id)}/messages`, { credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`chat_session_messages_failed:${response.status}`);
  }
  const data = (await response.json()) as { messages?: GatewayChatMessage[] };
  return data.messages ?? [];
}

// fetchEntityDisclosure gets the right-panel data for a clicked entity (butler UI). The gateway
// fails closed (404 when nothing is available, 503 when the worker is down), surfaced here as a throw
// so the panel can show an error state instead of stale/blank data.
export async function fetchEntityDisclosure(type: string, ref: string): Promise<DisclosureData> {
  const response = await fetch("/api/entity", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ type, ref })
  });
  if (!response.ok) {
    throw new Error(`entity_disclosure_failed:${response.status}`);
  }
  return response.json() as Promise<DisclosureData>;
}

// --- User settings (FSE-facing; session-scoped on the gateway) ---

export async function fetchUserSettings(): Promise<UserSettingsResponse> {
  const response = await fetch("/api/v1/user/settings", { credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`user_settings_failed:${response.status}`);
  }
  return response.json() as Promise<UserSettingsResponse>;
}

// updateUserSettings sends a partial update (any subset of sections). The gateway validates enums and
// bounds and returns 400 on invalid input, surfaced here as a throw carrying the status.
export async function updateUserSettings(patch: {
  profile?: ProfileUpdate;
  cache?: UserCacheSettings;
  memory?: UserMemorySettings;
}): Promise<UserSettingsResponse> {
  const response = await fetch("/api/v1/user/settings", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify(patch)
  });
  if (!response.ok) {
    throw new Error(`user_settings_update_failed:${response.status}`);
  }
  return response.json() as Promise<UserSettingsResponse>;
}

export async function purgeUserCache(): Promise<{ ok: boolean; last_purged_at: string }> {
  const response = await fetch("/api/v1/user/cache/purge", {
    method: "POST",
    credentials: "same-origin"
  });
  if (!response.ok) {
    throw new Error(`user_cache_purge_failed:${response.status}`);
  }
  return response.json() as Promise<{ ok: boolean; last_purged_at: string }>;
}

// --- Session lifecycle ------------------------------------------------------------------------------
//
// THIS REPLACES THE ELEVATION LIFECYCLE. The old version watched for the gateway's `elevation_required`
// denial on a 403, because admin access was a 30-minute window that also died whenever the gateway
// restarted. ADR-0017 deleted elevation: access is a property of the signed-in account, so the thing
// that can now end mid-use is the SESSION, and it ends with a 401 rather than a 403.
//
// The shape of the fix is kept because it was the right shape. There is ONE place that notices: every
// authenticated call goes through authFetch, which recognises a 401 and tells whoever is listening. The
// alternative — each of twenty cards discovering it separately, each with its own "the gateway may be
// unreachable" message — is the dead end that machinery was built to end.
type SessionLostListener = () => void;

const sessionLostListeners = new Set<SessionLostListener>();

// onSessionLost registers a listener for "this session is no longer valid", returning an unsubscribe.
export function onSessionLost(listener: SessionLostListener): () => void {
  sessionLostListeners.add(listener);
  return () => sessionLostListeners.delete(listener);
}

function announceSessionLost() {
  for (const listener of sessionLostListeners) {
    listener();
  }
}

// authFetch is the chokepoint for every call that needs a session.
//
// It is NOT used by the auth routes themselves: /auth/session reports "nobody is signed in" as its
// payload rather than as a failure, and /auth/login is the fix, so routing either through here would
// announce a lost session while the person is in the middle of restoring one.
//
// A 403 is deliberately NOT treated as a lost session. 403 means the account's role lacks the
// permission, which signing in again cannot change — telling the person to sign in would waste their
// time. That distinction is the whole reason the gateway answers 401 and 403 differently.
async function authFetch(path: string, init?: RequestInit): Promise<Response> {
  const response = await fetch(path, { credentials: "same-origin", ...init });
  if (response.status === 401) {
    announceSessionLost();
  }
  return response;
}

// adminFetch is authFetch under its old name, kept so the twenty-odd admin calls that use it do not all
// churn in this change. Admin calls and chat calls now want exactly the same handling.
const adminFetch = authFetch;

// --- Authentication ---------------------------------------------------------------------------------

// fetchAuthSession answers "who am I?", and on an unclaimed instance "can this be claimed?".
//
// It never throws on an anonymous caller: the gateway answers 200 with authenticated:false, because the
// login screen has to call this to choose between a sign-in form and a claim form, and an expected state
// should not arrive as an error.
export async function fetchAuthSession(): Promise<AuthSessionResponse> {
  const response = await fetch("/api/v1/auth/session", { credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`auth_session_failed:${response.status}`);
  }
  return response.json() as Promise<AuthSessionResponse>;
}

// login exchanges an IDENTIFIER — a username or an email — and a password for a session cookie.
//
// The field is `identifier` rather than `email` because either is accepted, and a field named for one
// of two accepted things is a field that will be read as a restriction. The namespaces are disjoint (a
// username cannot contain "@", an email must), so one value is unambiguous to the gateway.
//
// The gateway answers ONE 401 for an unknown identifier and a wrong password alike, on purpose, so this
// cannot tell them apart either — and must not invent a distinction the server refused to make.
export async function login(identifier: string, password: string): Promise<AuthSessionResponse> {
  const response = await fetch("/api/v1/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ identifier, password })
  });
  if (!response.ok) {
    throw new Error(`login_failed:${response.status}:${await authFailureCode(response)}`);
  }
  return response.json() as Promise<AuthSessionResponse>;
}

// logout ends the session server-side and clears the cookie.
//
// IT CAN FAIL, and the caller must handle that rather than assume. This said "it always succeeds",
// which was true of the GATEWAY (HandleLogout answers 200 for an unknown or already-expired token, so
// an expiry is deliberately not an error) but not of this function: fetch REJECTS when the gateway does
// not answer at all, and that case matters more than any other. The session cookie is HttpOnly, so no
// client-side code can clear it — a sign-out the gateway never received leaves the session live, and
// telling somebody they are signed out when they are not is the one outcome worth a thrown error.
export async function logout(): Promise<void> {
  let response: Response;
  try {
    response = await fetch("/api/v1/auth/logout", { method: "POST", credentials: "same-origin" });
  } catch {
    throw new Error("The gateway did not answer, so your session is still open.");
  }
  if (!response.ok) {
    throw new Error("The gateway refused the sign-out, so your session is still open.");
  }
}

// changeOwnPassword replaces the signed-in person's own password.
//
// It requires the CURRENT password even though the caller already holds a session: the session alone
// would let whoever borrowed a signed-in browser lock the owner out of their own account. It is also
// the one route a session opened with an administrator-set password may reach, which is what makes the
// forced change possible rather than circular.
export async function changeOwnPassword(currentPassword: string, newPassword: string): Promise<void> {
  const response = await fetch("/api/v1/auth/password", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ current_password: currentPassword, new_password: newPassword })
  });
  if (!response.ok) {
    throw new Error(`password_change_failed:${response.status}:${await authFailureCode(response)}`);
  }
}

// claimInstance creates the first administrator on a gateway that has no accounts yet.
export async function claimInstance(input: {
  passcode: string;
  email: string;
  username: string;
  displayName: string;
  password: string;
}): Promise<AuthSessionResponse> {
  const response = await fetch("/api/v1/auth/claim", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({
      passcode: input.passcode,
      email: input.email,
      username: input.username,
      display_name: input.displayName,
      password: input.password
    })
  });
  if (!response.ok) {
    throw new Error(`claim_failed:${response.status}:${await authFailureCode(response)}`);
  }
  return response.json() as Promise<AuthSessionResponse>;
}

// authFailureCode pulls the gateway's error code out of its envelope so a caller can key copy on the
// CAUSE rather than on the status — several of these share a status and need different sentences.
async function authFailureCode(response: Response): Promise<string> {
  const body = (await response.json().catch(() => null)) as
    | { error?: { code?: string; message?: string } }
    | null;
  return body?.error?.code ?? "";
}

// authFailureMessage pulls the gateway's own sentence out of its envelope, for the cases where it says
// something more specific than the client could (a weak password naming the minimum, say).
export async function authFailureMessage(response: Response): Promise<string> {
  const body = (await response.json().catch(() => null)) as
    | { error?: { message?: string } }
    | null;
  return body?.error?.message ?? "";
}

// --- Admin navigation (the admin-surface gate) ---

// fetchAdminLauncher reports whether THIS user's role reaches the admin surface. The badge and surface
// switch read it; it never grants anything on its own, and it asks the same resolver the route guard
// asks so the badge cannot disagree with the door.
export async function fetchAdminLauncher(): Promise<AdminLauncherResponse> {
  const response = await authFetch("/api/v1/admin/nav/launcher");
  if (!response.ok) {
    throw new Error(`admin_launcher_failed:${response.status}`);
  }
  return response.json() as Promise<AdminLauncherResponse>;
}

// fetchStorage lists every location the gateway reads or writes, each measured now.
export async function fetchStorage(): Promise<StoragePage> {
  const response = await adminFetch("/api/v1/admin/storage");
  if (!response.ok) {
    throw new Error(`storage_failed:${response.status}`);
  }
  return response.json() as Promise<StoragePage>;
}

// addStorageLocation registers a directory to read documents from, or the one to write cleaned files to.
// The gateway measures the path and refuses what cannot work, so its message is preferred over a generic one.
export async function addStorageLocation(kind: "source" | "output", path: string, label?: string): Promise<void> {
  const response = await adminFetch("/api/v1/admin/storage/add", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ kind, path, ...(label ? { label } : {}) })
  });
  if (!response.ok) {
    const payload = (await response.json().catch(() => null)) as { error?: string } | null;
    throw new Error(payload?.error ?? `storage_add_failed:${response.status}`);
  }
}

export async function removeStorageLocation(id: string): Promise<void> {
  const response = await adminFetch("/api/v1/admin/storage/remove", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ id })
  });
  if (!response.ok) {
    throw new Error(`storage_remove_failed:${response.status}`);
  }
}

// fetchSources lists the content sources and which are switched on. The SAME endpoint the operator TUI
// reads, which is what keeps the two surfaces from disagreeing about what the corpus is built from.
export async function fetchSources(): Promise<SourcesPage> {
  const response = await adminFetch("/api/v1/admin/sources");
  if (!response.ok) {
    throw new Error(`sources_failed:${response.status}`);
  }
  return response.json() as Promise<SourcesPage>;
}

// --- the cleaners -----------------------------------------------------------------------------------
// These three operations were built, routed and audited on the gateway and had NO client: the Document
// cleaner panel could only trigger a re-ingest. Each is a MUTATION behind cleaner.run, so each throws on a
// non-2xx carrying the status, and the panel surfaces the gateway's own error text rather than inventing one.

async function postCleaner<TRequest, TResponse>(path: string, body: TRequest, label: string): Promise<TResponse> {
  const response = await adminFetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body)
  });
  const payload = (await response.json().catch(() => null)) as (TResponse & { error?: string }) | null;
  if (!response.ok) {
    // The gateway explains its own refusals (a path outside the allowed roots, a missing token, a bad
    // directory). Preferring its message over a generic one is the difference between an actionable error
    // and "something went wrong".
    throw new Error(payload?.error ?? `${label}_failed:${response.status}`);
  }
  if (!payload) {
    throw new Error(`${label}_failed:unreadable_response`);
  }
  return payload;
}

// cleanSalesforceCase pulls one case read-only and returns the cleaned Markdown. The access token is sent
// per request and never persisted by the gateway — the response states the access mode it used.
export async function cleanSalesforceCase(request: SalesforceCleanRequest): Promise<SalesforceCleanResponse> {
  return postCleaner("/api/v1/admin/cleaner/salesforce", request, "salesforce_clean");
}

// parseDocument cleans ONE document from local disk, a mounted file server, or an M365/SharePoint URL.
export async function parseDocument(request: ParseDocumentRequest): Promise<ParseDocumentResponse> {
  return postCleaner("/api/v1/admin/cleaner/parse", request, "parse_document");
}

// cleanBatch cleans an entire directory in one audited run.
// uploadCleanerFiles sends local files to a registered source directory, so a document on the operator's own
// machine can enter the corpus without first reaching the gateway host by some other means (scp, a mounted
// share, the PTY shell) — which is what every other cleaner route required.
//
// NOT postCleaner: that sets a JSON content type, and multipart needs the browser to set its own boundary. A
// 200 can still carry refusals — per-file outcomes ride in the body — so only a non-2xx throws.
export async function uploadCleanerFiles(files: File[], destination?: string): Promise<UploadResponse> {
  const form = new FormData();
  if (destination) {
    form.append("destination", destination);
  }
  for (const file of files) {
    form.append("file", file);
  }
  const response = await adminFetch("/api/v1/admin/cleaner/upload", { method: "POST", body: form });
  const payload = (await response.json().catch(() => null)) as UploadResponse | null;
  if (!response.ok) {
    throw new Error(payload?.error ?? `upload_failed:${response.status}`);
  }
  if (!payload) {
    throw new Error("upload_failed:unreadable_response");
  }
  return payload;
}

export async function cleanBatch(request: BatchCleanRequest): Promise<BatchCleanResponse> {
  return postCleaner("/api/v1/admin/cleaner/batch", request, "batch_clean");
}

// fetchCorpora reads the corpus registry with a live probe of each row — what every answer is grounded in,
// measured by the gateway itself. It replaced a client that proxied the Python worker for LanceDB
// table counts: that reported a database chat does not read, by asking a service the Go path replaced.
export async function fetchCorpora(): Promise<CorporaPage> {
  const response = await adminFetch("/api/v1/admin/corpora");
  if (!response.ok) {
    throw new Error(`corpora_failed:${response.status}`);
  }
  return response.json() as Promise<CorporaPage>;
}

// triggerReingest kicks a corpus re-ingest so newly-described figures surface. A 202 (started) and a 409
// (a re-ingest is already running) are BOTH normal outcomes carrying {started, reason} — only other
// statuses throw. So "already running" renders as state, not an error toast.
export async function triggerReingest(): Promise<ReingestTrigger> {
  const response = await adminFetch("/api/v1/admin/cleaner/reingest", {
    method: "POST",
    credentials: "same-origin"
  });
  if (response.status === 202 || response.status === 409) {
    return response.json() as Promise<ReingestTrigger>;
  }
  throw new Error(`reingest_failed:${response.status}`);
}

// fetchReingestStatus reads the live state of the current/last re-ingest job (state + counts). Polled by
// the panel while a job runs; a non-2xx throws so the panel can show the worker is unreachable.
export async function fetchReingestStatus(): Promise<ReingestStatus> {
  const response = await adminFetch("/api/v1/admin/cleaner/reingest/status");
  if (!response.ok) {
    throw new Error(`reingest_status_failed:${response.status}`);
  }
  return response.json() as Promise<ReingestStatus>;
}

// fetchReingestLogs reads the streamed progress lines with absolute index >= `after`, plus the new cursor.
// The console polls this with its last cursor to render live ingest progress in the terminal.
export async function fetchReingestLogs(after: number): Promise<ReingestLogs> {
  const response = await fetch(`/api/v1/admin/cleaner/reingest/logs?after=${after}`, { credentials: "same-origin" });
  if (!response.ok) {
    throw new Error(`reingest_logs_failed:${response.status}`);
  }
  return response.json() as Promise<ReingestLogs>;
}

// fetchCleanerStatus reads the document-cleaner service posture (status, vision model, worker pool, allowed
// roots) for the admin panel + console `cleaner` command. Admin-gated; a non-2xx throws.
export async function fetchCleanerStatus(): Promise<CleanerStatus> {
  const response = await adminFetch("/api/v1/admin/cleaner/status");
  if (!response.ok) {
    throw new Error(`cleaner_status_failed:${response.status}`);
  }
  return response.json() as Promise<CleanerStatus>;
}

// AdminRefusalCause names why an ADMIN call was refused, so a surface can say something true.
//
// THREE DIFFERENT THINGS RETURN 403 on the admin tree, and they need three different answers:
//   - the Vite edge refused it because the request came over the network (use the gateway host)
//   - the gateway's own network guard refused the source IP             (admin_local_only)
//   - the account's role does not carry the permission                  (permission_denied)
//
// This used to serve the escalation modal, which is gone — admin access is a role now, so there is no
// passcode box to explain a refusal in. It is kept because the FIRST TWO CAUSES ARE STILL REAL and are
// the confusing ones: an operator who genuinely holds the Admin role but opened Patronus over the LAN
// gets a 403 from the edge, and "ask an administrator for the Admin role" would be exactly the wrong
// advice. The admin surface keys its own copy off this.
export type AdminRefusalCause = "network" | "permission" | "unknown";

// adminRefusalCause classifies a refused admin call from its body. The body is matched loosely because
// the sources emit different shapes: the Vite edge sends plain text, the gateway's network guard and its
// permission check both send the httpx error envelope. A body that matches nothing is "unknown" rather
// than a guess — a wrong diagnosis is worse than an honest one.
export async function adminRefusalCause(response: Response): Promise<AdminRefusalCause> {
  let body = "";
  try {
    body = (await response.text()).toLowerCase();
  } catch {
    return "unknown"; // body already consumed or unreadable; the status alone cannot tell us which cause
  }
  if (body.includes("not available over the network") || body.includes("admin_local_only")) {
    return "network";
  }
  if (body.includes("permission_denied")) {
    return "permission";
  }
  return "unknown";
}

export async function bulkThreadAction(
  threadIds: string[],
  action: BulkThreadActionKind
): Promise<BulkThreadActionResponse> {
  const response = await fetch("/api/v1/user/threads/bulk", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "same-origin",
    body: JSON.stringify({ thread_ids: threadIds, action })
  });
  if (!response.ok) {
    throw new Error(`bulk_thread_action_failed:${response.status}`);
  }
  return response.json() as Promise<BulkThreadActionResponse>;
}

// --- Admin instance settings ---

// fetchAdminSettings reads the Configuration page: what may be changed, what may not, and the derived
// security posture. Admin-gated on the gateway; a non-2xx throws so the panel degrades rather than
// rendering a half-empty page as if it were the truth.
export async function fetchAdminSettings(): Promise<AdminSettingsPage> {
  const response = await adminFetch("/api/v1/admin/settings");
  if (!response.ok) {
    throw new Error(`admin_settings_failed:${response.status}`);
  }
  return response.json() as Promise<AdminSettingsPage>;
}

// writeAdminSetting saves or resets one setting and returns the WHOLE page back, so the caller never has
// to guess what the change did — including whether it needs a restart to take effect.
//
// A 400 is a normal outcome carrying the gateway's reason (a locked floor, a value out of range), so it
// is surfaced as a message rather than thrown: the operator needs to read it, not see a stack trace.
async function writeAdminSetting(path: string, body: Record<string, string>): Promise<AdminSettingsPage> {
  const response = await fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body)
  });
  if (response.status === 400) {
    const refusal = (await response.json().catch(() => ({}))) as { error?: string };
    throw new Error(refusal.error ?? "That value was refused");
  }
  if (!response.ok) {
    throw new Error(`admin_setting_write_failed:${response.status}`);
  }
  return response.json() as Promise<AdminSettingsPage>;
}

export function saveAdminSetting(key: string, value: string): Promise<AdminSettingsPage> {
  return writeAdminSetting("/api/v1/admin/settings/set", { key, value });
}

export function resetAdminSetting(key: string): Promise<AdminSettingsPage> {
  return writeAdminSetting("/api/v1/admin/settings/reset", { key });
}

// --- Admin model health ---

// fetchAdminModels reads per-role residency, sizes and memory pressure. An unreachable Ollama is a
// REPORTED state inside a 200 (roles still listed, no sizes claimed), so only a transport/auth failure
// throws here.
export async function fetchAdminModels(): Promise<AdminModelsPage> {
  const response = await adminFetch("/api/v1/admin/models");
  if (!response.ok) {
    throw new Error(`admin_models_failed:${response.status}`);
  }
  return response.json() as Promise<AdminModelsPage>;
}

// --- Admin roles ---

export async function fetchAdminRoles(): Promise<AdminRolesPage> {
  const response = await adminFetch("/api/v1/admin/roles");
  if (!response.ok) {
    throw new Error(`admin_roles_failed:${response.status}`);
  }
  return response.json() as Promise<AdminRolesPage>;
}

// writeRole posts one role mutation. The gateway refuses a bad name, an unknown permission or any change
// to a built-in with a 4xx carrying its reason, so that reason is surfaced to the operator rather than
// thrown away behind a status code.
// writeRole goes through adminFetch like every other admin write.
//
// It used a bare fetch, which meant a role mutation refused for a dead session was the ONE admin write
// that did not announce it — the page would show a refusal and no prompt. Easy to miss, and easy to copy
// into the user-directory writes below, which is why it is fixed rather than worked around.
async function writeRole(path: string, body: Record<string, unknown>): Promise<void> {
  const response = await adminFetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body)
  });
  if (response.ok) {
    return;
  }
  const refusal = (await response.json().catch(() => ({}))) as { error?: string };
  throw new Error(refusal.error ?? `role_write_failed:${response.status}`);
}

export function createAdminRole(name: string, permissions: string[]): Promise<void> {
  return writeRole("/api/v1/admin/roles/create", { name, permissions });
}

export function updateAdminRole(name: string, permissions: string[]): Promise<void> {
  return writeRole("/api/v1/admin/roles/update", { name, permissions });
}

export function deleteAdminRole(name: string): Promise<void> {
  return writeRole("/api/v1/admin/roles/delete", { name });
}

// --- Admin gateway database ---

export async function fetchAdminDB(): Promise<AdminDBPage> {
  const response = await adminFetch("/api/v1/admin/db");
  if (!response.ok) {
    throw new Error(`admin_db_failed:${response.status}`);
  }
  return response.json() as Promise<AdminDBPage>;
}

// --- User directory (Admin → Access) ----------------------------------------------------------------

// fetchAdminUsers lists the accounts and, per account, how many live sessions it holds — so an operator
// can see "signed in on three devices" and act on it rather than guessing.
export async function fetchAdminUsers(): Promise<AdminUsersPage> {
  const response = await adminFetch("/api/v1/admin/users");
  if (!response.ok) {
    throw new Error(`users_failed:${response.status}`);
  }
  return response.json() as Promise<AdminUsersPage>;
}

// createAdminUser adds an account. The password is set here and never returned by any read.
export async function createAdminUser(input: {
  email: string;
  username: string;
  displayName: string;
  role: string;
  password: string;
}): Promise<void> {
  await writeUser("/api/v1/admin/users/create", {
    email: input.email,
    username: input.username,
    display_name: input.displayName,
    role: input.role,
    password: input.password
  });
}

// updateAdminUser changes a name, role or status. It deliberately cannot change a password: a directory
// edit that could silently reset a credential is one mis-click from locking somebody out.
export async function updateAdminUser(
  id: string,
  input: { displayName: string; username: string; role: string; status: string }
): Promise<void> {
  await writeUser(`/api/v1/admin/users/${encodeURIComponent(id)}/update`, {
    display_name: input.displayName,
    username: input.username,
    role: input.role,
    status: input.status
  });
}

// setAdminUserPassword resets a credential. The gateway revokes that user's other sessions as it does
// so, which is correct: a password reset BECAUSE it leaked must not leave the leaked session alive.
export async function setAdminUserPassword(id: string, password: string): Promise<void> {
  await writeUser(`/api/v1/admin/users/${encodeURIComponent(id)}/password`, { password });
}

export async function deleteAdminUser(id: string): Promise<void> {
  await writeUser(`/api/v1/admin/users/${encodeURIComponent(id)}/delete`, {});
}

// writeUser surfaces the gateway's OWN sentence for a refusal.
//
// These refusals are the useful kind — "the last remaining administrator cannot be removed", "a user
// with that email already exists" — and the gateway is the only place that knows which applies. A
// generic "could not save" here would throw that away.
async function writeUser(path: string, body: Record<string, unknown>): Promise<void> {
  const response = await adminFetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body)
  });
  if (response.ok) {
    return;
  }
  const message = await authFailureMessage(response);
  throw new Error(message || `user_write_failed:${response.status}`);
}

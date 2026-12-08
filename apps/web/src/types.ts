export type EntityKind = "instrument" | "case" | "part" | "document" | "email";

export type Verbosity = "brief" | "standard" | "verbose";

export type MessageRole = "user" | "assistant";

export type RuntimeState =
  | "ready"
  | "sending"
  | "retrieving"
  | "generating"
  | "blocked"
  | "error";

export interface EntityRef {
  id: string;
  kind: EntityKind;
  label: string;
}

export interface Citation {
  id: string;
  label: string;
  sourceType: "salesforce" | "manual" | "sheet" | "email";
}

// A retrieved image the answer references inline as [Figure N] (figure-grounded answers). `image` is the
// asset filename, fetched through the gateway's /api/asset proxy — never a model-supplied URL.
export interface Figure {
  label: string; // "Figure 1" — matches the [Figure N] marker in the prose
  image: string; // asset filename (resolved via /api/asset)
  caption: string; // the figure's description (full; the client truncates it inline)
  title?: string; // source document title — shown as provenance in the zoom view
  // block is the answer-block index this figure illustrates, decided SERVER-side by embedding each block
  // against each caption (spike_34: 11 correct / 1 wrong over 22 figures, against caption-overlap's 7/1 and
  // the model's own markers at 4/3). Absent => the gateway did not place it; see anchorFiguresByCaption.
  block?: number;
}

export type AnswerConfidence = "model_only" | "low" | "medium" | "high" | "refusal";

// EmailSourceMeta is the PII-safe header of the primary past-correspondence email an escalated answer draws
// from: subject, sender as "John S." (first name + last initial — never an address), and date. Present =>
// the answer escalated to the email corpus and is rendered AS an email.
export interface EmailSourceMeta {
  subject: string;
  from: string;
  date?: string;
}

export type StructuredAnswerBlockType = "summary" | "step" | "note" | "escalation";

export interface StructuredAnswerBlock {
  type: StructuredAnswerBlockType;
  title?: string;
  text: string;
}

// CanvasTable is a grounded, verbatim table surfaced in the Canvas: headers + rows lifted EXACTLY from the top
// document's chunk (gateway-side pkg/rag extractGroundedTable), never constructed by the model.
export interface CanvasTable {
  title?: string; // the table's caption/heading, if any
  headers: string[];
  rows: string[][];
  source?: string; // source document title (provenance)
}

// CanvasDirective tells the client to auto-open the right panel's Canvas mode with a rich companion visual for
// this answer. It is a discriminated union on `kind`:
//   - "schematic": `figure` is a grounded, cited part figure and `part` is its canonical label (the schematics
//     registry).
//   - "table": `table` is a grounded reference table (reagents, settings, recipe) from the answer's top document.
// Gateway-owned (decided server-side), never model markup.
export type CanvasDirective =
  | { kind: "schematic"; figure: Figure; part: string }
  | { kind: "table"; table: CanvasTable };

export interface StructuredAnswer {
  type: "patronus_answer";
  confidence: AnswerConfidence;
  blocks: StructuredAnswerBlock[];
  citations: Citation[];
  figures?: Figure[]; // images referenced inline as [Figure N]; empty/absent => none
  // figuresAnchored => the gateway's embedding matcher RAN AND SUCCEEDED, so figure.block is authoritative
  // and a figure without one was deliberately withheld. Absent/false => it did not run or it failed, and the
  // client falls back to anchorFiguresByCaption. The flag exists because "no figure has a block" is
  // produced by BOTH a successful withhold and a dead embedder, which need opposite handling.
  figuresAnchored?: boolean;
  clarify?: boolean; // the router is asking follow-up questions (instrument-ambiguous), not answering
  clarifyInstruments?: string[]; // the ambiguous instruments (relevance order) — rendered as chips, never parsed
  thought?: string; // chain-of-thought verification trace when think: true
  canvas?: CanvasDirective; // present => auto-open the right-panel Canvas with this companion visual
}

export interface AnswerVersion {
  id: string;
  text: string;
  citations: Citation[];
  figures?: Figure[]; // carried at version level (mirrors citations) so each regenerated answer keeps its own
  state: RuntimeState;
  structured?: StructuredAnswer;
  thought?: string; // extracted reasoning trace
  thinking?: boolean; // true while reasoning tokens are still streaming (before the answer begins)
  // stage: live progress for the in-flight turn, from the gateway's `stage` SSE event. "retrieving" = reflex +
  // search; "generating" = the first token arrived, so the model is writing. Both are OBSERVED, never timers.
  stage?: "retrieving" | "generating";
  rawStream?: string; // transient stream buffer for demuxing thoughts
  errorCode?: string;
  safeNextAction?: string;
  ward?: boolean; // easter-egg ward response to a jailbreak attempt (rendered verbatim, not parsed)
  deepSearch?: boolean; // whether this answer was produced with Deep Search on (drives the "try deeper" nudge)
  draft?: boolean; // this answer is an editable email draft (sent with prompt_type "email_draft")
  emailSource?: EmailSourceMeta; // present => this answer ESCALATED to the email corpus; render it as an email
  canvas?: CanvasDirective; // companion spotlight/table to show in the right-panel Canvas (version-bound)
}

export interface ChatMessage {
  id: string;
  role: MessageRole;
  text: string;
  createdAt: string;
  entities?: EntityRef[];
  versions?: AnswerVersion[];
  activeVersionIndex?: number;
}

export interface Conversation {
  id: string;
  title: string;
  snippet: string;
  updatedAt: string; // display label ("2:34 PM") — NOT sortable; use touchedAt for ordering
  touchedAt: number; // ms epoch of the last activity — the sort key for last-touched-first thread ordering
  pinned: boolean;
  archived: boolean;
  messages: ChatMessage[];
  // Set when this thread was opened from a Patronus a colleague sent (prototype: the carried Q+A).
  receivedFrom?: string;
}

export interface DisclosureData {
  id: string;
  kind: EntityKind;
  title: string;
  confidentiality?: string; // document classification badge ("Confidential" / "Proprietary")
  facts: Array<{ label: string; value: string }>;
  // A short, PII-scrubbed body preview (email disclosure only): contact details are redacted and people
  // reduced to "John S." by the reflex before this is ever set. Absent for other kinds / when unavailable.
  excerpt?: string;
  sections: Array<{
    title: string;
    rows: Array<{ id: string; title: string; meta: string; chip?: string }>;
  }>;
  // trunkStock surfaces depot/van inventory for a part (the "spatial context" of availability).
  trunkStock?: { available: number; location: string; leadTimeDays: number };
}

// AnswerModel — the answer models the switcher offers (must match the gateway's allowlist). Empty/omitted
// on a request => the gateway default.
export type AnswerModel = "ornith-1.5:35b" | "ornith-1.5:9b";

export const ANSWER_MODELS: Array<{ value: AnswerModel; label: string; short: string }> = [
  { value: "ornith-1.5:35b", label: "Ornith 1.5 · 35B", short: "35B" },
  { value: "ornith-1.5:9b", label: "Ornith 1.5 · 9B", short: "9B" }
];

export interface ScopedEntity {
  type: "case" | "document";
  ref: string;
  label?: string;
}

export interface ChatRequest {
  session_id: string;
  message: string;
  stream: true;
  prompt_type: "standard" | "troubleshoot" | "email_draft";
  verbosity: Verbosity;
  deep_search: boolean; // false = Salesforce cases only (default); true = cases + documents
  // model optionally overrides the answer model for this turn (the model switcher). Omitted => gateway
  // default. The gateway allowlists it, so only the offered models are honoured.
  model?: AnswerModel;
  // think optionally toggles the model's reasoning for this turn (the think toggle). Omitted => gateway default.
  think?: boolean;
  // scoped_entity restricts retrieval to a single case or document
  scoped_entity?: ScopedEntity;
  // Recent turns (oldest-first) the gateway uses to rewrite a follow-up into a standalone query. Omitted
  // on the first turn and when the message already inlines its context (the clarify path).
  history?: ChatTurn[];
}

export interface ChatTurn {
  role: "user" | "assistant";
  content: string;
}

export interface GatewayChatSession {
  id: string;
  title: string;
  snippet: string;
  created_at: string;
  updated_at: string;
  message_count: number;
}

export interface CreateChatSessionResponse {
  request_id: string;
  local_user_session_id: string;
  session: GatewayChatSession;
}

export interface HealthResponse {
  request_id: string;
  service: string;
  status: string;
  local_user_session_id?: string;
  model?: {
    status: "available" | "model_missing" | "unavailable" | string;
    chat_model: string;
    error_code?: string;
  };
}

// --- User Settings (wire shapes mirror pkg/api/user_settings.go, snake_case) ---

// UserProfile is the RESPONSE shape. The first three fields come from the engineer's ACCOUNT and are
// read-only here — the sheet SHOWS them rather than asking for details the gateway already holds. Use
// ProfileUpdate to write; it is a separate type precisely so a name cannot be sent to a route that
// cannot store one.
export interface UserProfile {
  display_name: string;
  username: string;
  email: string;
  // The engineer's own. job_title is free text ("Field Service Engineer") and is NOT the authz role —
  // that one lives in the directory and is the only one that grants anything.
  job_title: string;
  location: string;
  // False until the engineer saves — drives the "set up your profile" onboarding banner. It describes
  // job_title/location only: the identity exists from the moment the account does.
  configured: boolean;
}

// ProfileUpdate is what the client may WRITE. The gateway decodes strictly, so sending display_name,
// username or email is a 400 rather than a silent no-op.
export interface ProfileUpdate {
  job_title: string;
  location: string;
}

export type CacheRetention = "24h" | "7d" | "never";

export interface UserCacheSettings {
  max_cache_mb: number;
  retention: CacheRetention;
  last_purged_at: string;
}

// entity_disclosure_level is stored server-side but NOT yet enforced (the gateway marks it as such).
// The UI must present it as a saved preference, not an active privacy control, until enforcement lands.
export type EntityDisclosureLevel = "full" | "anonymized";

export interface UserMemorySettings {
  semantic_memory_enabled: boolean;
  entity_disclosure_level: EntityDisclosureLevel;
  context_window_tokens: number;
}

export interface ChatThreadMetadata {
  id: string;
  title: string;
  created_at: string;
  updated_at: string;
  message_count: number;
  is_archived: boolean;
}

export interface UserSettings {
  profile: UserProfile;
  cache: UserCacheSettings;
  memory: UserMemorySettings;
  threads: ChatThreadMetadata[];
}

export interface UserSettingsResponse extends UserSettings {
  ok: boolean;
}

// --- Admin navigation / escalation (mirror pkg/api/admin_nav.go) ---

// Corpus overview for the admin Document-Cleaner panel (counts + describe progress).
// One registered corpus as the operator plane renders it (GET /api/v1/admin/corpora).
//
// The measured fields come from the SNAPSHOT, not from the registry row: embedding_model is what the corpus
// was BUILT with, and CorporaPage.embed_model is what the gateway QUERIES with. When those differ the corpus
// cannot serve, which is why both travel together.
// One allowed cleaner root, as measured. The panel used to render a green pip per configured path, which
// asserted health for three shipped roots (mnt, volumes, /mnt) that do not exist on a normal install.
// `resolved` matters because a relative root resolves against the gateway's working directory, and "missing"
// is not actionable until you can see which path was checked. `entries` is -1 when unknown.
// One storage location, MEASURED (GET /api/v1/admin/storage).
//
// `remote` is measured from the filesystem, not declared by the operator; `remote_known` is false where the
// platform cannot tell, and the surface must render that differently from "local" — an unmeasured answer
// shown as a measurement is how someone puts a corpus on a share by accident.
//
// `consequence` is what being remote costs FOR THIS LOCATION, and it differs per kind: the corpus is read
// once at boot, so a share slows startup rather than answers.
export interface LocationView {
  id: string;
  kind: "source" | "output" | "corpus" | "gateway_db";
  path: string;
  label: string;
  configured: boolean;
  removable: boolean;
  resolved: string;
  exists: boolean;
  writable: boolean;
  fs_type: string;
  remote: boolean;
  remote_known: boolean;
  latency_micros: number;
  reason: string;
  detail: string;
  consequence: string;
}

export interface StoragePage {
  ok: boolean;
  locations: LocationView[];
  note: string;
}

// One content source as the operator plane renders it (GET /api/v1/admin/sources).
//
// The provider set is CODE, not data: a source the binary has no connector for cannot be made to work by
// activating it, which is why `implemented` and `reason` travel with every row. The TUI reads this same
// endpoint, so what is switched on here is what is switched on there.
export interface SourceView {
  id: string;
  label: string;
  kind: "document" | "case" | "email";
  implemented: boolean;
  active: boolean;
  base_url: string;
  reason: string;
  chunk_sources: string[];
  host_suffixes: string[];
  self_hosted: boolean;
}

export interface SourcesPage {
  ok: boolean;
  sources: SourceView[];
}

// --- the cleaners -----------------------------------------------------------------------------------
// Three cleaner operations have existed on the gateway, audited and permission-gated, with NO client at all:
// Salesforce case extraction, single-document parse, and batch directory parse. These are their contracts.

// A Salesforce case pulled read-only and cleaned to Markdown. The token is sent per request and never
// stored: access_mode / token_state come back so the surface can show what the gateway actually did.
export interface SalesforceCleanRequest {
  instance_url: string;
  access_token: string;
  case_id?: string;
  output_dir?: string;
}

export interface SalesforceCleanResponse {
  ok: boolean;
  error?: string;
  document?: Record<string, unknown>;
  markdown?: string;
  access_mode: string;
  token_state: string;
}

// One document from local disk, a mounted file server, or an M365/SharePoint URL.
export interface ParseDocumentRequest {
  location: string;
  output_dir?: string;
  auth_header?: string;
}

export interface ParseDocumentResponse {
  ok: boolean;
  error?: string;
  document?: Record<string, unknown>;
  markdown?: string;
  saved_markdown?: string;
}

// A whole directory, cleaned in one audited run.
export interface BatchCleanRequest {
  directory: string;
  output_dir?: string;
}

export interface BatchCleanResponse {
  ok: boolean;
  error?: string;
  total_files: number;
  success_count: number;
  output_dir: string;
  cleaned_files?: string[];
}

export interface RootStatus {
  path: string;
  resolved: string;
  readable: boolean;
  entries: number;
  reason: "missing" | "not_a_directory" | "unreadable" | "empty" | "readable";
  detail: string;
}

export interface CorpusView {
  id: string;
  label: string;
  role: "primary" | "escalation" | "inactive";
  kind: "docs" | "email";
  path: string;
  resolved_path: string;
  available: boolean;
  reason: string;
  detail: string;
  embedding_model: string;
  schema_version: number;
  dim: number;
  chunks: number;
  size_bytes: number;
  // Per source label: chunks, and the DOCUMENTS they came from. It was a bare number that the panel printed
  // under the source name, so "315 / salesforce.case" read as 315 cases for a corpus holding 128.
  // docs is 0 when the snapshot has no doc_id column to count — not measured, not zero documents.
  //
  // The bare-number form is still in the type because a gateway older than this change sends it, and reading
  // `.chunks` off a number yields undefined — which took the whole Content page down with it, the same way a
  // flat `capabilities` once broke the Sources panel. Normalise with sourceCountOf() before rendering.
  sources: Record<string, SourceCount | number>;
  problems: string[];
}

export interface SourceCount {
  chunks: number;
  docs: number;
}

export interface CorporaPage {
  ok: boolean;
  corpora: CorpusView[];
  root: string;
  embed_model: string;
  // Where a re-ingest WRITES — a different store from the corpora above, and one the gateway cannot open.
  // A description, never a count: the panel this replaced reported LanceDB counts via a worker that was not
  // running, so it read "unreachable" on every Go-native deployment.
  ingest_store: string;
}


// Live state of the re-ingest job on the Document-Cleaner panel (mirrors reingest.py's status snapshot).
export type ReingestState = "idle" | "running" | "done" | "failed";

export interface ReingestStatus {
  state: ReingestState;
  started_at: number | null;
  finished_at: number | null;
  returncode: number | null;
  result?: { docs: number; chunks: number; skipped: number };
  error?: string;
}

// Outcome of triggering a re-ingest: started (202) or refused because one is already running (409).
export interface ReingestTrigger {
  started: boolean;
  reason: string;
}

// A cursored batch of streamed re-ingest progress lines (for live monitoring in the operator console).
export interface ReingestLogs {
  lines: string[];
  cursor: number;
}

// Document-cleaner service status (mirrors pkg/api/admin_cleaner.go StatusResponse).
//
// MEASURED fields sit at the top level; `capabilities` holds properties of the BUILD. The split is
// deliberate and must survive into the UI: `status` used to be the string "READY" returned
// unconditionally, and this surface rendered a green pip off it.
export interface CleanerStatus {
  ok: boolean;
  status: string; // "READY" | "DEGRADED" — measured per request
  reason?: string; // what is degraded; absent when READY
  ollama_url: string;
  ollama_reachable: boolean;
  ollama_model: string;
  output_dir: string;
  output_writable: boolean;
  allowed_roots: RootStatus[];
  max_workers: number;
  // The document types the gateway will accept, so the upload picker filters on exactly those. Optional so an
  // older gateway degrades to an unfiltered picker rather than one that accepts nothing.
  allowed_extensions?: string[];
  capabilities: {
    processing: string;
    salesforce_mode: string;
    security_guard: string;
  };
}

// --- Admin instance settings (mirrors pkg/api/admin_settings.go) ------------------------------------

// One operator-changeable setting. `value` is what is SAVED (in force after a restart) and
// `running_value` is what this process is using — never collapsed into one number, because a saved
// setting does not reconfigure a live retrieval path.
export interface AdminSetting {
  key: string;
  label: string;
  state: "available" | "failed";
  value: string;
  running_value: string;
  source: "admin" | "env" | "default";
  restart_required: boolean;
  detail?: string;
}

// A deployment value the Admin surface may display but never change. `secret` entries carry
// "configured" / "not configured" rather than the value itself.
export interface AdminLockedSetting {
  key: string;
  label: string;
  env_var: string;
  value: string;
  secret: boolean;
  // reason is the shared CATEGORY ("security floor…" / "set at boot…"), so the surface groups by it and
  // prints it once; note is the one sentence specific to this row, and is absent when there isn't one.
  reason: string;
  note?: string;
}

// Security posture, DERIVED from the running configuration rather than asserted in the UI.
export interface AdminPosture {
  network_zone: string;
  bind_address: string;
  admin_reach: string;
  audience: string;
  contact_pii_redacted: boolean;
  answer_path_egress: string;
  source_fetch_hosts: string[];
}

export interface AdminSettingsPage {
  ok: boolean;
  settings: AdminSetting[];
  locked: AdminLockedSetting[];
  posture: AdminPosture;
}

// One uploaded file's outcome. A multi-file upload reports per file, because one unsupported extension must
// not discard the nineteen documents that were fine.
export interface UploadedFile {
  name: string;
  saved: boolean;
  bytes: number;
  path?: string;
  reason?: string;
  detail?: string;
}

export interface UploadResponse {
  ok: boolean;
  destination: string;
  files: UploadedFile[];
  saved: number;
  refused: number;
  error?: string;
}

export interface AdminLauncherResponse {
  ok: boolean;
  // Whether THIS user's role carries admin.access. It is not an elevation flag any more: ADR-0017 made
  // admin access a property of the account, so elevation_expires_in_seconds is gone with it — the
  // session's own remaining time comes from AuthSessionResponse, which is the one place that belongs.
  is_admin: boolean;
  route: string;
  shortcut_key: string;
  cleaner_status: string;
  message: string;
}

// --- Authentication (mirrors pkg/api/auth.go) -------------------------------------------------------

// The signed-in person, as the browser is allowed to see them. No password hash and no session token:
// the token lives in an HttpOnly cookie and is never readable from script.
export interface AuthUser {
  id: string;
  email: string;
  // Absent for an account that has none and signs in by email.
  username?: string;
  display_name: string;
  role: string;
}

// The answer to "who am I?", and on an unclaimed instance "can this be claimed?".
//
// `claimed` is the one thing this endpoint discloses to an anonymous caller, and it has to: an unclaimed
// instance must advertise that it is unclaimed or nobody could ever claim it. It says nothing about who
// exists once the instance IS claimed.
//
// `claim_available` is narrower — claimable AND a passcode is configured — so the login screen can
// explain why no claim form is offered rather than showing one that cannot succeed.
export interface AuthSessionResponse {
  ok: boolean;
  authenticated: boolean;
  claimed: boolean;
  claim_available?: boolean;
  // The session is real but may do almost nothing until the owner replaces a password an
  // administrator chose for them. The GATEWAY enforces that — it refuses every other route with a
  // 403 `password_change_required` — so this field is how the client knows to show the right screen
  // rather than discovering it one failed request at a time.
  password_change_required?: boolean;
  user?: AuthUser;
  // ABSENT IN PRACTICE, and kept declared only so a client that reinstates a time-bounded session has
  // somewhere to read it. Sessions are bounded by the NETWORK, not the clock: the gateway ends one when
  // it sees the machine on a different network, so there is no deadline to count down to and nothing
  // here for a UI to warn about. A session that outlives a move is refused at the next request, not at
  // a predictable moment this field could have announced.
  expires_in_seconds?: number;
}

export type BulkThreadActionKind = "archive" | "delete" | "export";

export interface ExportedThreadMessage {
  role: string;
  content: string;
  created_at: string;
}

export interface ExportedThread {
  id: string;
  title: string;
  messages: ExportedThreadMessage[];
}

export interface BulkThreadActionResponse {
  ok: boolean;
  error?: string;
  action: string;
  affected_count: number;
  thread_ids?: string[];
  export?: ExportedThread[]; // populated for action "export" — the client downloads it
}

// Which pane the chat surface's right column is showing: citation/provenance Details, or the Canvas
// (a reticled part schematic or a grounded table). Lives here rather than in App.tsx so RightPanel.tsx
// can name it without importing back into App — that would be a cycle.
export type RightPanelMode = "disclosure" | "canvas";

// --- Admin model health (mirrors pkg/api/admin_models.go) -------------------------------------------

// One job Patronus needs a model for. `reported_bytes` is OLLAMA'S OWN ACCOUNTING, not process RSS —
// measured 27% above actual llama-server RSS on an Apple Silicon host — which is why the UI labels its
// provenance rather than calling it RAM usage. `on_disk_bytes` is a real file size; the gap between the
// two is the KV cache.
export interface AdminModelRole {
  role: string;
  model: string;
  configured: boolean;
  installed: boolean;
  loaded: boolean;
  on_disk_bytes: number;
  reported_bytes: number;
  context_length?: number;
  parameter_size?: string;
  quantization?: string;
  expires_in_seconds?: number;
  note?: string;
}

// A model resident right now, including ones another process on this host loaded — they compete for the
// same RAM, so hiding them would misattribute the pressure.
export interface AdminResidentModel {
  model: string;
  reported_bytes: number;
  vram_bytes: number;
  context_length?: number;
  expires_in_seconds?: number;
  used_by_patronus: boolean;
}

export interface AdminModelMemory {
  models_reported_bytes: number;
  gateway_heap_bytes: number;
  gateway_sys_bytes: number;
  host_total_bytes: number;
  host_total_known: boolean;
  share_percent?: number;
  note: string;
}

export interface AdminModelsPage {
  ok: boolean;
  ollama_reachable: boolean;
  ollama_endpoint: string;
  error?: string;
  roles: AdminModelRole[];
  resident: AdminResidentModel[];
  memory: AdminModelMemory;
}

// --- Admin roles (mirrors pkg/api/admin_roles.go + pkg/authz) ---------------------------------------

// A named permission set. Built-ins (Admin, User) are owned by the CODE and re-asserted on every gateway
// boot, so the surface renders them read-only rather than offering edits the API would refuse.
export interface AdminRole {
  name: string;
  permissions: string[];
  builtin: boolean;
}

export interface AdminRolesPage {
  ok: boolean;
  roles: AdminRole[];
  // The full catalog, so the matrix shows permissions a role does NOT hold as well as those it does.
  permissions: string[];
}

// --- User directory (mirrors pkg/api/admin_users.go) ------------------------------------------------

// One account, as the Access section renders it.
//
// NO PASSWORD HASH, deliberately: this payload is drawn on screen and would otherwise put a credential
// at rest into any browser cache that holds the response. `signed_in_sessions` is a count rather than a
// boolean so an operator can see "three devices" and decide whether that is expected.
export interface AdminUser {
  id: string;
  email: string;
  // Empty for an account that signs in by email only. Usernames are optional.
  username: string;
  display_name: string;
  role: string;
  status: string;
  // Still holding a password an administrator typed, so its owner will be made to replace it at their
  // next sign-in. Shown so an operator can tell a handover that has landed from one that has not.
  temporary_password: boolean;
  created_at: string;
  last_login_at?: string;
  signed_in_sessions: number;
}

export interface AdminUsersPage {
  ok: boolean;
  users: AdminUser[];
}

// --- Admin gateway-database health (mirrors pkg/api/admin_db.go) ------------------------------------

// Measured counts for the one store the gateway owns. `size_bytes` includes the WAL, because a WAL-mode
// database keeps recent writes beside the main file.
export interface AdminStoreStats {
  path: string;
  size_bytes: number;
  sessions: number;
  archived: number;
  compressed: number;
  messages: number;
  cold_archives: number;
  roles: number;
  settings: number;
}

export interface AdminDBPage {
  ok: boolean;
  store: AdminStoreStats;
}

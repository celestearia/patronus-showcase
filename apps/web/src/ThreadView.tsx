// Business Purpose: the thread's rendering layer — message bubbles and answer cards, and everything that
//   turns a structured answer into designed blocks: bottom-line summaries, numbered steps with their field
//   checklist, callouts, inline entity chips, anchored figures, citations, clarify prompts and email drafts.
//   It also holds the LOTO gate, which makes an FSE acknowledge a high-voltage hazard before the procedure
//   is readable.
// Criticality Level: [HIGH] — this is the surface an engineer reads as fact in front of an instrument. It
//   renders retrieved text and REAL retrieved figures; it never synthesises a value, a step, or an image, and
//   a block it cannot vouch for is dropped rather than shown.
// Interconnections & Dependencies: envelope.ts (normalised answers), FieldChecklist / ThoughtAccordion /
//   CitationPopover / DraftEmailCard / FigureReticleViewer (children), types.ts. Rendered by App.tsx, which
//   owns the thread state and passes every input as a prop — nothing here reads App state directly.
//
// Split out of App.tsx, which had grown to 4k lines with its top-level component alone spanning 1,876.
import { Warning } from "./icons";
import { Fragment } from "react";

import { CitationPopover } from "./CitationPopover";
import { DraftEmailCard } from "./DraftEmailCard";
import { ProcedureProgressBar, StepCheckbox } from "./FieldChecklist";
import { FigureReticleViewer, figureAssetUrl } from "./FigureReticleViewer";
import { ThoughtAccordion } from "./ThoughtAccordion";
import { deployment } from "./deploymentVocabulary";
import { parseAnswerBlocks } from "./envelope";
import { BookOpen, Check, Copy, Crosshair, Envelope, FileText, Info, PatronusMark, Pencil, Share, Sparkles, TableCells } from "./icons";
import type { AnswerVersion, ChatMessage, EmailSourceMeta, EntityRef, Figure, StructuredAnswer, StructuredAnswerBlock } from "./types";
import { memo, useEffect, useRef, useState } from "react";

// The deployment's instruments (generated from pkg/deployment + pkg/taxonomy), so a starter never names a
// product this deployment does not have. "the <name>" throughout: it reads correctly whichever article a
// product name takes.
const STARTER_INSTRUMENTS = deployment.exampleInstruments;
const FIRST_INSTRUMENT = STARTER_INSTRUMENTS[0];
const SECOND_INSTRUMENT = STARTER_INSTRUMENTS[1];
const LAST_INSTRUMENT = STARTER_INSTRUMENTS[STARTER_INSTRUMENTS.length - 1];

const INTENT_STARTERS = [
  {
    label: `${FIRST_INSTRUMENT} battery replacement`,
    prompt: `What is the procedure for swapping the CMOS battery on the ${FIRST_INSTRUMENT}?`
  },
  { label: `${SECOND_INSTRUMENT} display boot failure`, prompt: `Diagnose ${SECOND_INSTRUMENT} no display output after cold boot.` },
  {
    label: `${LAST_INSTRUMENT} pump calibration`,
    prompt: `What is the calibration procedure for the peristaltic pump on the ${deployment.productFamily.name} ${LAST_INSTRUMENT}?`
  }
];

export function EmptyThread({ onSelectPrompt }: { onSelectPrompt?: (prompt: string) => void }) {
  return (
    <div className="empty-thread" role="note" aria-label="How to use Patronus">
      <PatronusMark size={72} className="empty-mark" aria-hidden="true" />
      <p className="empty-hint">
        Ask about a case, instrument, or part — in plain words, the way you’d tell a colleague
        (“no display on the {FIRST_INSTRUMENT} after a CMOS swap”, “change the clock on the {SECOND_INSTRUMENT}”).
      </p>
      <p className="empty-sub">
        Every answer is grounded in your service manuals, cited to its source, and never leaves this machine.
      </p>
      {onSelectPrompt ? (
        <div className="empty-starters" role="group" aria-label="Suggested questions">
          <span className="empty-starters-label">Try asking:</span>
          <div className="empty-starters-grid">
            {INTENT_STARTERS.map((item) => (
              <button
                key={item.label}
                type="button"
                className="starter-chip"
                onClick={() => onSelectPrompt(item.prompt)}
              >
                <Sparkles size={12} aria-hidden="true" />
                <span>{item.label}</span>
              </button>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}

// Skip re-rendering a bubble whose message is unchanged. During token streaming setConversations produces a
// new array each frame, but every COMPLETED message keeps its object reference (updateConversationById only
// replaces the one streaming message), so this memo lets only the live bubble re-render/re-parse. Callbacks
// are intentionally excluded from the comparison: their identity churns every render but they act on stable
// ids via functional setState, so a memoized bubble holding a prior closure behaves identically.
// CRITICALITY: MED (client render cost during streaming). Depends on React.memo + ref-preserving updates.
export const MessageBubble = memo(MessageBubbleImpl, (prev, next) =>
  prev.message === next.message &&
  prev.isEditing === next.isEditing &&
  prev.editable === next.editable &&
  prev.completedSteps === next.completedSteps &&
  prev.onToggleStep === next.onToggleStep &&
  Boolean(prev.onDeepSearch) === Boolean(next.onDeepSearch) &&
  Boolean(prev.onDraftEmail) === Boolean(next.onDraftEmail) &&
  Boolean(prev.onViewSpotlight) === Boolean(next.onViewSpotlight) &&
  Boolean(prev.onClarify) === Boolean(next.onClarify) &&
  Boolean(prev.onClarifyOther) === Boolean(next.onClarifyOther)
);

// CopyButton — an icon button that confirms the copy: it swaps to a check + accent tint and an "…copied" label
// for 2s so a click is never silent. Self-contained state (each button is independent); the timer is cleared on
// unmount and re-armed on rapid clicks.
function CopyButton({ text, onCopy, label }: { text: string; onCopy: (t: string) => void; label: string }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | null>(null);
  useEffect(() => () => { if (timerRef.current !== null) window.clearTimeout(timerRef.current); }, []);
  const handleCopy = () => {
    onCopy(text);
    setCopied(true);
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }
    timerRef.current = window.setTimeout(() => setCopied(false), 2000);
  };
  return (
    <button
      type="button"
      className={`icon-btn${copied ? " is-copied" : ""}`}
      aria-label={copied ? `${label} — copied` : label}
      title={copied ? "Copied" : label}
      onClick={handleCopy}
    >
      {copied ? <Check size={16} /> : <Copy size={16} />}
    </button>
  );
}

function MessageBubbleImpl(props: {
  message: ChatMessage;
  editable: boolean;
  isEditing: boolean;
  onEntityOpen: (entity: EntityRef) => void;
  onEditPrompt: (message: ChatMessage) => void;
  onShare?: (messageId: string, anchor: DOMRect) => void;
  onDeepSearch?: () => void;
  onRegenerateDraft?: () => void;
  onDraftEmail?: () => void;
  onViewSpotlight?: () => void; // opens the right-panel Canvas for this answer (spotlight OR table; present => has one)
  onClarify?: (instrument: string) => void;
  onClarifyOther?: () => void;
  onCopy: (text: string) => void;
  completedSteps?: Record<string, boolean>;
  onToggleStep?: (stepKey: string) => void;
  onVersionChange: (messageId: string, activeVersionIndex: number) => void;
}) {
  if (props.message.role === "user") {
    return (
      <article className={`user-msg ${props.isEditing ? "editing" : ""}`} aria-current={props.isEditing ? "true" : undefined}>
        <div className="turn-body">
          <div className="you">
            <span className="who-id">
              You
              {props.message.createdAt ? <time className="msg-time">{props.message.createdAt}</time> : null}
            </span>
            {props.editable ? (
              <button type="button" onClick={() => props.onEditPrompt(props.message)} aria-label="Edit prompt" title="Edit prompt">
                <Pencil size={15} />
              </button>
            ) : null}
          </div>
          <p>{props.message.text}</p>
        </div>
      </article>
    );
  }

  const version = props.message.versions?.[props.message.activeVersionIndex ?? 0];
  if (!version) {
    return null;
  }

  return (
    <article className={`answer-card ${version.state === "blocked" ? "blocked" : ""}`} aria-busy={version.state === "sending" || version.state === "generating"}>
      <div className="turn-body">
      <div className="answer-head">
        <div className="who-line">
          <span className="who">Patronus</span>
          <StatusChip version={version} />
          {props.message.createdAt ? <time className="msg-time">{props.message.createdAt}</time> : null}
        </div>
        <div className="answer-actions">
          {props.message.versions && props.message.versions.length > 1 ? (
            <VersionSwitcher
              activeIndex={props.message.activeVersionIndex ?? 0}
              count={props.message.versions.length}
              onChange={(index) => props.onVersionChange(props.message.id, index)}
            />
          ) : null}
        </div>
      </div>
      <div className="abody">
        {(version.thought ?? version.structured?.thought) || version.thinking ? (
          // Reasoning panel: while `thinking` it streams live and stays expanded; when the answer begins it
          // auto-collapses to a trigger. Shown whenever a trace exists OR reasoning is actively streaming. No
          // trace and not thinking (think off / non-reasoning model) → no accordion.
          <ThoughtAccordion
            thought={version.thought ?? version.structured?.thought}
            isStreaming={version.thinking}
            onCopy={props.onCopy}
          />
        ) : null}
        {version.ward
          ? renderWard(version.text)
          : version.structured?.clarify
            ? renderClarify(version.structured, props.onClarify, props.onClarifyOther)
            : version.draft && version.state === "ready" && version.structured
              ? renderEmailDraft(version, props.message.entities ?? [], props.onEntityOpen, props.onCopy, props.onRegenerateDraft)
              : version.emailSource && version.structured
                ? renderEmailAnswer(version.emailSource, version.structured, props.message.entities ?? [], props.onEntityOpen, version.id)
                : needsLoto(version)
                ? <LotoGate>{renderStructuredAnswer(version.structured!, props.message.entities ?? [], props.onEntityOpen, version.id, props.completedSteps, props.onToggleStep)}</LotoGate>
                : version.structured
                  ? renderStructuredAnswer(version.structured, props.message.entities ?? [], props.onEntityOpen, version.id, props.completedSteps, props.onToggleStep)
                  : renderPlainAnswerText(version.text, props.message.entities ?? [], props.onEntityOpen, version.state === "sending" || version.state === "generating")}
      </div>
      {version.safeNextAction ? <p className="safe-action">{version.safeNextAction}</p> : null}
      {props.onDeepSearch && !version.ward && version.deepSearch === false
        && version.structured?.confidence === "refusal" ? (
        <button type="button" className="deep-nudge" onClick={props.onDeepSearch}>
          <BookOpen size={15} />
          Nothing in the cases — search the product manuals with Deep Search
        </button>
      ) : null}
      {version.citations.length > 0 ? (
        <footer className="citations" aria-label="Citations">
          {version.citations.map((citation) => {
            // A salesforce citation is a case; a manual citation is a document; an email citation opens the
            // email disclosure (sender as "John S.", date, a PII-scrubbed excerpt). All open the right panel.
            const openKind = citation.sourceType === "salesforce" ? "case"
              : citation.sourceType === "manual" ? "document"
                : citation.sourceType === "email" ? "email" : null;
            const openable = openKind !== null;
            return (
              <CitationPopover key={citation.id} citation={citation}>
                <button
                  type="button"
                  className={`citation-btn ${openKind ?? "doc"}`}
                  onClick={openable ? () => props.onEntityOpen({ id: citation.id, kind: openKind, label: citation.label }) : undefined}
                  aria-label={openable ? `Open ${citation.label}` : undefined}
                  title={openable ? `Open ${citation.label}` : undefined}
                >
                  <FileText size={14} />
                  {citation.label}
                </button>
              </CitationPopover>
            );
          })}
        </footer>
      ) : null}
      <div className="bottom-action-rail" role="toolbar" aria-label="Answer actions">
        {props.onShare && !version.ward && version.state === "ready" ? (
          <button
            type="button"
            className="icon-btn"
            aria-label="Send a Patronus"
            title="Send a Patronus"
            onClick={(event) => props.onShare!(props.message.id, event.currentTarget.getBoundingClientRect())}
          >
            <Share size={16} />
          </button>
        ) : null}
        {props.onDraftEmail && !version.draft && !version.ward && version.state === "ready" && version.structured ? (
          <button
            type="button"
            className="icon-btn"
            aria-label="Draft customer email"
            title="Draft customer email"
            onClick={() => props.onDraftEmail!()}
          >
            <Envelope size={16} />
          </button>
        ) : null}
        {props.onViewSpotlight && version.canvas && !version.ward && version.state === "ready" ? (
          <button
            type="button"
            className="icon-btn"
            aria-label={version.canvas.kind === "table" ? "View table" : `Spotlight ${version.canvas.part}`}
            title={version.canvas.kind === "table" ? "View table" : `Spotlight ${version.canvas.part}`}
            onClick={() => props.onViewSpotlight!()}
          >
            {version.canvas.kind === "table" ? <TableCells size={16} /> : <Crosshair size={16} />}
          </button>
        ) : null}
        <CopyButton text={answerPlainText(version)} onCopy={props.onCopy} label="Copy answer" />
      </div>
      </div>
    </article>
  );
}

// humanizeErrorCode maps an internal blocked-state errorCode to a short, plain-language chip label.
// BUSINESS PURPOSE: Nielsen #9 — users never see a raw code ("gateway_unreachable"); the code still rides in
// the chip's title for support, and the full recovery sentence is the safe-action line below the answer.
// CRITICALITY: LOW (presentation). DEPENDENCIES: none.
function humanizeErrorCode(code: string | undefined): string {
  switch (code) {
    case "gateway_unreachable":
    case "chat_session_create_failed":
      return "offline";
    case "invalid_answer_envelope":
    case "prefetch_failed":
      return "error";
    default:
      return "blocked";
  }
}

function StatusChip({ version }: { version: AnswerVersion }) {
  if (version.ward) {
    return <span className="chip ok ward-chip">protego</span>;
  }
  if (version.state === "blocked") {
    // Plain-language chip (Nielsen #9: no error codes for users); the raw code rides in the title for support,
    // and the full recovery sentence is the safe-action line below the answer.
    return <span className="chip warn" title={version.errorCode}>{humanizeErrorCode(version.errorCode)}</span>;
  }
  if (version.state === "sending" || version.state === "generating") {
    // Say WHAT is happening during the long pre-answer wait rather than a generic "working" — the stage comes
    // from the gateway's observed progress (search finished => first token), not a timer.
    const label = version.stage === "generating" ? "writing" : version.stage === "retrieving" ? "searching" : "working";
    return <span className="chip info working-chip">{label}</span>;
  }
  if (version.draft && version.state === "ready") {
    // An email draft is model_only, but "draft" reads clearer than "model only" for a review-before-send card.
    return <span className="chip info">draft</span>;
  }
  const confidence = version.structured?.confidence;
  if (confidence === "refusal") {
    // Refusal is graceful, not an error (components.md): a neutral chip, not warn/danger.
    return <span className="chip">no case data</span>;
  }
  if (confidence === "high") {
    return <span className="chip ok">high confidence</span>;
  }
  if (confidence === "medium") {
    // A grounded deduction from the retrieved context (verify) — a caution state, like low, distinguished by label.
    return <span className="chip warn">medium confidence</span>;
  }
  if (confidence === "low") {
    return <span className="chip warn">low confidence</span>;
  }
  // Fallback: an ungrounded model-only answer (rare now the gateway grounds via the RAG worker).
  return <span className="chip info">model only</span>;
}

function VersionSwitcher(props: { activeIndex: number; count: number; onChange: (index: number) => void }) {
  return (
    <div className="version-switcher" aria-label="Answer versions">
      <button
        type="button"
        aria-label="Previous answer version"
        onClick={() => props.onChange(Math.max(0, props.activeIndex - 1))}
        disabled={props.activeIndex === 0}
      >
        ‹
      </button>
      <span>{props.activeIndex + 1}/{props.count}</span>
      <button
        type="button"
        aria-label="Next answer version"
        onClick={() => props.onChange(Math.min(props.count - 1, props.activeIndex + 1))}
        disabled={props.activeIndex === props.count - 1}
      >
        ›
      </button>
    </div>
  );
}

function renderEntities(text: string, entities: EntityRef[], onEntityOpen: (entity: EntityRef) => void) {
  const matches = entities
    .map((entity) => ({ entity, index: text.indexOf(entity.label) }))
    .filter((item) => item.index >= 0)
    .sort((a, b) => a.index - b.index);

  if (matches.length === 0) {
    return text;
  }

  const parts: React.ReactNode[] = [];
  let cursor = 0;
  for (const match of matches) {
    if (match.index < cursor) {
      continue;
    }
    if (match.index > cursor) {
      parts.push(text.slice(cursor, match.index));
    }
    parts.push(
      <button
        key={`${match.entity.id}-${match.index}`}
        type="button"
        className={`inline-entity ${match.entity.kind}`}
        onClick={() => onEntityOpen(match.entity)}
      >
        {match.entity.label}
      </button>
    );
    cursor = match.index + match.entity.label.length;
  }
  if (cursor < text.length) {
    parts.push(text.slice(cursor));
  }
  return parts;
}

// renderPlainAnswerText structures the streaming (pre-envelope) markdown into the SAME designed answer
// card blocks the final structured answer uses, so the live view already reads as bottom-line + steps
// rather than a wall of text.
function renderPlainAnswerText(
  text: string,
  entities: EntityRef[],
  onEntityOpen: (entity: EntityRef) => void,
  isStreaming = false
) {
  // Streaming (pre-envelope): figures aren't known yet; markers are stripped, images arrive with the
  // final "answer" event.
  return (
    <>
      {renderAnswerBlocks(parseAnswerBlocks(text), entities, onEntityOpen, [])}
      {isStreaming ? <span className="stream-cursor" aria-hidden="true" /> : null}
    </>
  );
}

function renderStructuredAnswer(
  answer: StructuredAnswer,
  entities: EntityRef[],
  onEntityOpen: (entity: EntityRef) => void,
  versionId?: string,
  completedSteps?: Record<string, boolean>,
  onToggleStep?: (stepKey: string) => void
) {
  return renderAnswerBlocks(
    answer.blocks,
    entities,
    onEntityOpen,
    answer.figures ?? [],
    versionId,
    completedSteps,
    onToggleStep,
    answer.figuresAnchored === true
  );
}

// renderEmailDraft renders a drafted customer email: the gateway's note blocks ABOVE the compose card, and
// the card's body built from everything EXCEPT those notes.
//
// BUSINESS PURPOSE: a note is written for the engineer — a deduction warning, or the audience advisory that
// names an internal procedure left in the draft — and must never reach the customer. The card builds its
// To/Subject/Message from the flattened answer, and answerPlainText joins EVERY block, so each note was
// landing at the bottom of the email body the engineer copies and sends. renderEmailAnswer drops notes from
// its body for the same reason.
// CRITICALITY: HIGH (what the customer receives). DEPENDS ON: renderAnswerBlocks, DraftEmailCard.
export function renderEmailDraft(
  version: AnswerVersion,
  entities: EntityRef[],
  onEntityOpen: (entity: EntityRef) => void,
  onCopy: (text: string) => void,
  onRegenerate?: () => void
) {
  const blocks = version.structured?.blocks ?? [];
  const notes = blocks.filter((block) => block.type === "note");
  const body = blocks
    .filter((block) => block.type !== "note")
    .map((block) => [block.title, block.text].filter(Boolean).join("\n"))
    .join("\n\n");
  return (
    <>
      {notes.length > 0 ? renderAnswerBlocks(notes, entities, onEntityOpen, []) : null}
      <DraftEmailCard
        sourceText={body}
        versionId={version.id}
        figures={version.structured?.figures ?? []}
        onCopy={onCopy}
        onRegenerate={onRegenerate}
      />
    </>
  );
}

// renderEmailAnswer renders an ESCALATED answer — drawn from the separate past-correspondence email corpus —
// AS an email: a subject + sender ("John S.", never an address) + date header, the retrieved body, and a
// "verify" footer. The leading provenance note block is dropped (the header + footer carry that framing); the
// email's source chip sits in the normal citations footer and opens the email disclosure.
function renderEmailAnswer(
  emailSource: EmailSourceMeta,
  answer: StructuredAnswer,
  entities: EntityRef[],
  onEntityOpen: (entity: EntityRef) => void,
  versionId?: string
) {
  const body: StructuredAnswer = { ...answer, blocks: answer.blocks.filter((block) => block.type !== "note") };
  return (
    <div className="email-answer" role="group" aria-label="Answer drawn from past email correspondence">
      <header className="email-answer__head">
        <span className="email-answer__eyebrow">
          <Envelope size={13} aria-hidden="true" />
          From past correspondence
        </span>
        <h3 className="email-answer__subject">{emailSource.subject}</h3>
        <p className="email-answer__meta">
          From {emailSource.from}
          {emailSource.date ? (
            <>
              {" · "}
              <time dateTime={emailSource.date}>{emailSource.date}</time>
            </>
          ) : null}
        </p>
      </header>
      <div className="email-answer__body">{renderStructuredAnswer(body, entities, onEntityOpen, versionId)}</div>
      <p className="email-answer__verify">
        <Info size={13} aria-hidden="true" />
        Informal — verify against a manual or case before acting.
      </p>
    </div>
  );
}

// renderWard renders the easter-egg ward: an ASCII flourish, the spell, then the flourish again
// (the composed `flourish\nspell\nflourish` from easter.ts). Flourishes are decorative (aria-hidden);
// the spell is the meaningful line. Text is a fixed local constant, still escaped as a text node.
function renderWard(text: string) {
  const lines = text.split("\n");
  if (lines.length !== 3) {
    return <div className="ward" role="note"><p className="ward-spell">{text}</p></div>;
  }
  return (
    <div className="ward" role="note">
      <p className="ward-flourish" aria-hidden="true">{lines[0]}</p>
      <p className="ward-spell">{lines[1]}</p>
      <p className="ward-flourish" aria-hidden="true">{lines[2]}</p>
    </div>
  );
}

// renderClarify renders a "narrow it down" card instead of a guessed answer. Instruments come STRUCTURED
// (relevance order) from the payload — never parsed from prose. A tap resolves the pick directly (onClarify):
// its answer was prefetched the moment this card appeared, so it renders instantly (or shows a "working"
// turn while its generation finishes). "Something else" (onOther) drops the speculation and hands the FSE an
// empty composer that still carries the original question as context. Only the ACTIVE (tail) card is
// interactive — a superseded card renders the intro + diagnostics with no chips.
function renderClarify(answer: StructuredAnswer, onClarify?: (instrument: string) => void, onOther?: () => void) {
  const intro = answer.blocks.find((b) => b.type === "summary")?.text ?? "I need a bit more to help precisely.";
  const instruments = answer.clarifyInstruments ?? [];
  // The first step block is the instrument question (rendered as chips); the rest are the diagnostic prompts.
  const followups = answer.blocks.filter((b) => b.type === "step").slice(1).map((b) => b.text);
  return (
    <div className="clarify" role="group" aria-label="Narrow down which instrument">
      <p className="clarify-intro">{intro}</p>
      {instruments.length > 0 && onClarify ? (
        <div className="clarify-pick">
          <p className="clarify-label" id="clarify-instrument-label">Which instrument?</p>
          <div className="clarify-options" role="group" aria-labelledby="clarify-instrument-label">
            {instruments.map((inst) => (
              <button key={inst} type="button" className="clarify-chip" onClick={() => onClarify(inst)}>
                {inst}
              </button>
            ))}
            {onOther ? (
              <button type="button" className="clarify-chip clarify-chip-other" onClick={onOther}>
                Something else
              </button>
            ) : null}
          </div>
        </div>
      ) : null}
      {followups.length > 0 ? (
        <div className="clarify-more">
          <p className="clarify-more-label">Or add what you&rsquo;re seeing:</p>
          <ul>
            {followups.map((q, i) => (
              <li key={i}>{q}</li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  );
}

// shortCaption trims a caption to a compact inline length WITHOUT cutting mid-word — the full text shows
// in the zoom view. Keeps chat rows tidy; a trailing ellipsis signals there is more on click.
export function shortCaption(text: string, max = 80): string {
  const trimmed = text.trim();
  if (trimmed.length <= max) {
    return trimmed;
  }
  const cut = trimmed.slice(0, max);
  const lastSpace = cut.lastIndexOf(" ");
  return `${(lastSpace > max * 0.6 ? cut.slice(0, lastSpace) : cut).replace(/[\s.,;:]+$/, "")}…`;
}

// FIGURE_MARKER_RE matches the inline [Figure N] tokens the model places at the step a figure illustrates.
const FIGURE_MARKER_RE = /\[Figure (\d+)\]/g;

// extractFigureMarkers strips [Figure N] tokens from display text and returns the labels found (in order,
// de-duplicated). Markers are ALWAYS removed from the prose — even mid-stream before the figures arrive —
// so a raw "[Figure 2]" never shows; the image renders as a block beneath the step instead.
export function extractFigureMarkers(text: string): { text: string; labels: string[] } {
  const labels: string[] = [];
  const cleaned = text
    .replace(FIGURE_MARKER_RE, (_match, n: string) => {
      const label = `Figure ${n}`;
      if (!labels.includes(label)) {
        labels.push(label);
      }
      return "";
    })
    .replace(/[ \t]{2,}/g, " ")
    .replace(/\s+([.,;:])/g, "$1")
    .trim();
  return { text: cleaned, labels };
}

// FigureView renders one figure inline in the answer card: a bordered thumbnail with a caption; clicking
// opens a full-size lightbox. The lightbox is self-contained (local state + a body portal) so it overlays
// the whole app without threading a callback through the message tree. The image src is our own proxy URL.
function FigureView({ figure }: { figure: Figure }) {
  const [zoomed, setZoomed] = useState(false);
  return (
    <>
      <figure className="answer-figure">
        <button
          type="button"
          className="answer-figure-open"
          onClick={() => setZoomed(true)}
          aria-label={`Enlarge ${figure.label}`}
        >
          <img src={figureAssetUrl(figure.image)} alt={figure.caption || figure.label} loading="lazy" />
        </button>
        <figcaption>{figure.caption ? shortCaption(figure.caption) : figure.label}</figcaption>
      </figure>
      {zoomed ? <FigureReticleViewer figure={figure} containerMode="modal" onClose={() => setZoomed(false)} /> : null}
    </>
  );
}

// FIGURE_ANCHOR_STOPWORDS drop caption boilerplate ("a screenshot showing…") and generic English so caption↔
// step matching keys on the DISCRIMINATING nouns (windows/date/time/settings/interlock), not words every
// caption shares. Kept small on purpose — over-stopping would starve the overlap score.
const FIGURE_ANCHOR_STOPWORDS = new Set([
  "this", "that", "with", "from", "your", "will", "which", "when", "into", "then", "here", "have", "there",
  "screenshot", "image", "figure", "shown", "showing", "depicts", "depicting", "illustrates", "illustrating",
  "photo", "picture", "diagram", "displays", "displaying", "showcase", "above", "below", "click", "select"
]);

// figureAnchorTokens reduces text to its distinctive lowercase tokens (len >= 4, non-stopword) for overlap
// scoring. A Set so repeated words count once.
function figureAnchorTokens(text: string): Set<string> {
  const tokens = new Set<string>();
  for (const raw of text.toLowerCase().split(/[^a-z0-9]+/)) {
    if (raw.length >= 4 && !FIGURE_ANCHOR_STOPWORDS.has(raw)) {
      tokens.add(raw);
    }
  }
  return tokens;
}

// anchorFiguresByCaption deterministically places figures the MODEL did not tag with a [Figure N] marker: it
// matches each figure's caption against every block and anchors it beneath the best-matching one. The score is
// the HARMONIC MEAN (F1) of how much of the caption the block covers and how much of the block the caption
// covers — which penalizes BOTH a tiny block that shares a word by chance (low caption-cover) AND a verbose
// block that mentions the topic in passing (low block-cover), so the concise step that is actually ABOUT the
// figure wins. A figure anchors only when the best score clears FIGURE_ANCHOR_MIN_SCORE with at least
// FIGURE_ANCHOR_MIN_SHARED shared tokens; otherwise it falls to the gallery, so a generic figure is never
// forced onto an unrelated step. The local model is unreliable about emitting markers, so this makes "inline
// with the step" hold regardless. Returns blockIndex -> figures to append.
const FIGURE_ANCHOR_MIN_SHARED = 2;
const FIGURE_ANCHOR_MIN_SCORE = 0.22;
export function anchorFiguresByCaption(blockTexts: string[], figures: Figure[]): Map<number, Figure[]> {
  const blockTokens = blockTexts.map(figureAnchorTokens);
  const anchored = new Map<number, Figure[]>();
  for (const figure of figures) {
    const capTokens = figureAnchorTokens(figure.caption ?? "");
    if (capTokens.size === 0) {
      continue;
    }
    let bestIndex = -1;
    let bestScore = 0;
    blockTokens.forEach((tokens, index) => {
      if (tokens.size === 0) {
        return;
      }
      let shared = 0;
      for (const token of capTokens) {
        if (tokens.has(token)) {
          shared += 1;
        }
      }
      if (shared < FIGURE_ANCHOR_MIN_SHARED) {
        return;
      }
      const capCover = shared / capTokens.size;
      const blockCover = shared / tokens.size;
      const score = (2 * capCover * blockCover) / (capCover + blockCover); // harmonic mean (F1)
      if (score > bestScore) {
        bestScore = score;
        bestIndex = index;
      }
    });
    if (bestIndex >= 0 && bestScore >= FIGURE_ANCHOR_MIN_SCORE) {
      const list = anchored.get(bestIndex) ?? [];
      list.push(figure);
      anchored.set(bestIndex, list);
    }
  }
  return anchored;
}

// serverFigureAnchors turns the gateway's per-figure block index into the same Map the lexical anchorer
// returns, so the renderer below has one shape to consume.
//
// An out-of-range index is DROPPED rather than clamped: it means the gateway and the client disagree about
// how many blocks the answer has, and pinning the figure to the nearest block would assert a placement
// neither side computed. The figure falls to the gallery, which is the safe direction — an unplaced figure
// is merely unhelpful, a misplaced one reads as part of the instruction.
export function serverFigureAnchors(blockCount: number, figures: Figure[]): Map<number, Figure[]> {
  const anchored = new Map<number, Figure[]>();
  for (const figure of figures) {
    const index = figure.block;
    if (index === undefined || index < 0 || index >= blockCount) {
      continue;
    }
    const list = anchored.get(index) ?? [];
    list.push(figure);
    anchored.set(index, list);
  }
  return anchored;
}

// renderAnswerBlocks renders the typed blocks into the answer card. Steps are numbered by CSS counter
// (see .answer-block.step); text is always an escaped node via asNodesWithEntities. A figure the model tagged
// with a [Figure N] marker renders inline beneath that block; a figure it left untagged is anchored to its
// best-matching block by caption similarity; anything still unplaced falls to a trailing gallery so no image
// is lost.
// splitParagraphs honours the paragraph breaks the gateway deliberately preserves. parseBlocks records a
// blank line "so multi-paragraph prose survives as separate paragraphs the client can split on" — and the
// client never did, so every block collapsed into one <p>. It showed up when the procedural persona gained
// the safety rule: a note came back as <conditional>\n\nSafety: …\n\nSources: … and the lethal-charge
// warning was swallowed mid-paragraph between a BIOS note and a citation list.
//
// Falls back to the whole string rather than rendering nothing, so a block that is only whitespace still
// produces the (empty) paragraph the caller expects instead of vanishing.
function splitParagraphs(text: string): string[] {
  const paragraphs = text.split(/\n\s*\n/).map((para) => para.trim()).filter(Boolean);
  return paragraphs.length > 0 ? paragraphs : [text];
}

export function renderAnswerBlocks(
  blocks: StructuredAnswerBlock[],
  entities: EntityRef[],
  onEntityOpen: (entity: EntityRef) => void,
  figures: Figure[] = [],
  versionId?: string,
  completedSteps?: Record<string, boolean>,
  onToggleStep?: (stepKey: string) => void,
  figuresAnchored = false
) {
  const byLabel = new Map(figures.map((figure) => [figure.label, figure]));
  const placed = new Set<string>();
  // Strip the [Figure N] markers so they never render as literal text. Their LABELS are no longer used to
  // place anything (see below), so nothing is counted here any more.
  const stripped = blocks.map((block) => ({ text: extractFigureMarkers(block.text).text }));
  // Markers are STRIPPED from the text but no longer PLACE anything. Measured over real answers in
  // spike_34: the model assigns figures positionally — it walks the page-ordered list and drops them on
  // consecutive steps — so its markers put 2 figures right and 3 wrong, and preferring them over caption
  // matching cost 4 wrong placements against caption matching's 1, for the same number of correct ones.
  // A wrong figure beside a procedure step is the expensive failure, so the weakest signal is dropped.
  const perBlock = stripped.map(({ text }) => ({ text, markerFigures: [] as Figure[] }));
  // PLACEMENT PRECEDENCE: the gateway's embedding match, else caption overlap here.
  //
  // The gateway embeds every block against every caption with the model already resident for retrieval and
  // stamps figure.block (pkg/rag.AnchorFigures). Spike 34 measured it at 11 correct / 1 wrong over 22
  // figures where this lexical pass scores 7/1 — so when the server has spoken, it is trusted COMPLETELY
  // and a figure it declined to place goes to the gallery rather than being re-placed here. Mixing the two
  // would undo the server's exclusivity (one figure per block) and let a lexical match land on a block the
  // embedder already assigned, which is the figure-stacking this was built to remove.
  //
  // The gateway sends an EXPLICIT success flag rather than the client inferring one from "some figure has a
  // block". The inference cannot tell a successful withhold (the matcher ran and judged that no block earned
  // the figure — which must be honoured) from a dead embedder (which must be replaced), because both produce
  // figures with no block at all. An older gateway, a Python-served answer, and a failed embed all leave the
  // flag false and render exactly as before.
  const anchored = figuresAnchored
    ? serverFigureAnchors(perBlock.length, figures)
    : anchorFiguresByCaption(
        perBlock.map((entry) => entry.text),
        figures.filter((figure) => !placed.has(figure.label))
      );
  anchored.forEach((list) => list.forEach((figure) => placed.add(figure.label)));
  const stepBlocks = blocks.filter((b) => b.type === "step");
  const totalSteps = stepBlocks.length;
  let completedCount = 0;
  if (totalSteps > 0 && completedSteps) {
    for (let i = 0; i < totalSteps; i++) {
      // Same key scheme as the checkbox write below (`${versionId ?? "default"}:step:N`) — otherwise a
      // missing versionId would count "undefined:…" keys while the checkbox toggles "default:…" keys.
      if (completedSteps[`${versionId ?? "default"}:step:${i}`]) {
        completedCount++;
      }
    }
  }

  let stepCounter = 0;
  const sections: React.ReactNode[] = [];

  if (totalSteps >= 2 && onToggleStep) {
    sections.push(
      <ProcedureProgressBar
        key={`procedure-progress-${versionId ?? "default"}`}
        completed={completedCount}
        total={totalSteps}
      />
    );
  }

  perBlock.forEach((entry, index) => {
    const blockFigures = [...entry.markerFigures, ...(anchored.get(index) ?? [])];
    // A lone step is not a "procedure" — render it as prose (no number badge, no checkbox) so a one-line answer
    // isn't dressed up as a single-item checklist that merely restates itself. Numbered/interactive steps need
    // at least two, matching the ProcedureProgressBar gate above.
    const renderAsStep = blocks[index].type === "step" && totalSteps >= 2;
    const currentStepIdx = renderAsStep ? stepCounter++ : 0;
    const stepKey = `${versionId ?? "default"}:step:${currentStepIdx}`;
    const isCompleted = renderAsStep && Boolean(completedSteps?.[stepKey]);
    // Demote a lone step to a plain text block; keep every other block's own type.
    const blockClass = renderAsStep ? "step" : blocks[index].type === "step" ? "text" : blocks[index].type;
    const withCheck = renderAsStep && Boolean(onToggleStep);

    const content = (
      <>
        {blocks[index].title ? <h3>{asNodesWithEntities(blocks[index].title!, entities, onEntityOpen, `title-${index}`)}</h3> : null}
        {splitParagraphs(entry.text).map((para, paraIndex) => (
          <p key={paraIndex}>{asNodesWithEntities(para, entities, onEntityOpen, `text-${index}-${paraIndex}`)}</p>
        ))}
        {blockFigures.map((figure, figureIndex) => (
          <FigureView key={`${figure.label}-${figureIndex}`} figure={figure} />
        ))}
      </>
    );

    sections.push(
      <section
        key={`${blocks[index].type}-${index}`}
        className={`answer-block ${blockClass}${withCheck ? " has-check" : ""}${isCompleted ? " is-step-completed" : ""}`}
      >
        {withCheck ? (
          // Ticker first, then the numbered badge (::before), then the body — the checkbox sits to the LEFT of
          // the single step number (CSS `order` on .has-check), with no second number.
          <>
            <StepCheckbox
              stepIndex={currentStepIdx}
              isCompleted={isCompleted}
              onToggle={() => onToggleStep!(stepKey)}
              label={`Mark step ${currentStepIdx + 1} as ${isCompleted ? "incomplete" : "complete"}`}
            />
            <div className="step-body-wrap">{content}</div>
          </>
        ) : (
          content
        )}
      </section>
    );
  });

  const gallery = figures.filter((figure) => !placed.has(figure.label));
  if (gallery.length > 0) {
    sections.push(
      <section key="figure-gallery" className="answer-block figure-gallery" aria-label="Related figures">
        <div className="figure-gallery-grid">
          {gallery.map((figure, figureIndex) => (
            <FigureView key={`gallery-${figure.label}-${figureIndex}`} figure={figure} />
          ))}
        </div>
      </section>
    );
  }
  return sections;
}

function asNodesWithEntities(text: string, entities: EntityRef[], onEntityOpen: (entity: EntityRef) => void, keyPrefix: string) {
  const rendered = renderEntities(text, entities, onEntityOpen);
  if (!Array.isArray(rendered)) {
    return [<Fragment key={keyPrefix}>{rendered}</Fragment>];
  }
  return rendered.map((node, index) => <Fragment key={`${keyPrefix}-${index}`}>{node}</Fragment>);
}

export function answerPlainText(version: AnswerVersion) {
  if (!version.structured) {
    return version.text;
  }
  return version.structured.blocks
    .map((block) => [block.title, block.text].filter(Boolean).join("\n"))
    .join("\n\n");
}

// LOTO (lockout/tagout) gate: a hazardous, step-bearing procedure stays behind a de-energize acknowledgment.
// A high-voltage Acme instrument's pulse-capacitor bank holds a lethal charge after power-off, so the
// steps must not be actionable until the engineer confirms lockout.
const HAZARD_RE = /high[- ]?voltage|\bhv\b|3,?000\s*v|capacitor|discharg|de-?energiz|lockout|lethal|\bmains\b/i;

function needsLoto(version: AnswerVersion): boolean {
  if (!version.structured || version.structured.clarify) {
    return false;
  }
  if (!version.structured.blocks.some((block) => block.type === "step")) {
    return false;
  }
  return HAZARD_RE.test(answerPlainText(version));
}

// The gate uses a real disabled <fieldset>, not pointer-events:none, so keyboard + AT users are gated too
// (you cannot Tab into a disabled fieldset). Until acknowledged, the procedure is blurred and inert.
export function LotoGate(props: { children: React.ReactNode }) {
  const [acked, setAcked] = useState(false);
  return (
    <div className="loto">
      <div className="loto-notice" role="note">
        <Warning size={16} className="loto-icon" />
        <div className="loto-copy">
          <strong>High-voltage procedure — lock out first</strong>
          <p>Power down, disconnect mains, and verify the pulse capacitors are discharged before you begin — the bank can hold a lethal charge after power-off.</p>
          <label className="loto-ack">
            <input type="checkbox" checked={acked} onChange={(event) => setAcked(event.target.checked)} />
            <span>I have locked out and verified the instrument is de-energized</span>
          </label>
        </div>
      </div>
      <fieldset className={`loto-steps ${acked ? "unlocked" : "locked"}`} disabled={!acked}>
        {props.children}
      </fieldset>
    </div>
  );
}

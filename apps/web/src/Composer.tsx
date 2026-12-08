// Business Purpose: the composer — the prompt editor plus its control rail (send/stop, deep search, scope,
//   verbosity, answer model), and Tip, the app's styled instant tooltip that every control in this rail
//   speaks through instead of the browser's delayed native `title`.
// Criticality Level: [MED] — the FSE's only input path. A dropped keystroke or a stuck "generating" state
//   blocks the whole product, so send/stop state is driven by props rather than inferred locally.
// Interconnections & Dependencies: LexicalComposerInput (the contenteditable editor + its imperative focus
//   handle), icons.tsx, types.ts (AnswerModel, Verbosity, ScopedEntity). Rendered by App.tsx, which owns the
//   draft text and the generation lifecycle.
//
// Split out of App.tsx, which had grown to 4k lines with its top-level component alone spanning 1,876.
import { LexicalComposerInput, type LexicalComposerInputHandle } from "./LexicalComposerInput";
import { BookOpen, Cog, Cube, FileText, Menu, Plus, Send, Stop, X } from "./icons";
import { ANSWER_MODELS } from "./types";
import type { AnswerModel, ScopedEntity, Verbosity } from "./types";

export function Tip({ text, side = "top", children }: { text: string; side?: "top" | "right"; children: React.ReactNode }) {
  return (
    <span className={`tip-wrap${side === "right" ? " tip-wrap-right" : ""}`}>
      {children}
      <span className="tip" aria-hidden="true">{text}</span>
    </span>
  );
}

export function Composer(props: {
  draft: string;
  editMode: "regenerate" | "resend" | null;
  patronusWaiting: number;
  scopedEntity: ScopedEntity | null;
  onClearScope: () => void;
  verbosity: Verbosity;
  verbosityOpen: boolean;
  deepSearch: boolean;
  answerModel: AnswerModel;
  think: boolean;
  onDeepSearchChange: (on: boolean) => void;
  onAnswerModelChange: (model: AnswerModel) => void;
  onThinkChange: (on: boolean) => void;
  onDraftChange: (value: string) => void;
  onRecallOlder: () => boolean;
  onRecallNewer: () => boolean;
  onCancelRecall: () => boolean;
  onPasteTsv: (text: string) => string | null;
  composerRef: React.Ref<LexicalComposerInputHandle>;
  onSend: () => void;
  streaming: boolean;
  onStop: () => void;
  onNewConversation: () => void;
  onToggleHistory: () => void;
  onVerbosityOpenChange: (open: boolean) => void;
  onVerbosityChange: (verbosity: Verbosity) => void;
}) {
  const options: Array<{ value: Verbosity; label: string; short: string }> = [
    { value: "brief", label: "Brief", short: "B" },
    { value: "standard", label: "Standard", short: "S" },
    { value: "verbose", label: "Verbose", short: "V" }
  ];

  return (
    <form className="composer-bar" data-tour="composer" onSubmit={(event) => { event.preventDefault(); props.onSend(); }}>
      <div className="composer-rail">
        <Tip text="New conversation" side="right">
          <button
            type="button"
            className="composer-new"
            onClick={props.onNewConversation}
            aria-label="New conversation"
          >
            <Plus size={20} />
          </button>
        </Tip>
        <Tip text={props.patronusWaiting > 0 ? "A Patronus is waiting" : "Toggle conversations"} side="right">
          <button
            type="button"
            className={`hamburger ${props.patronusWaiting > 0 ? "has-patronus" : ""}`}
            onClick={props.onToggleHistory}
            aria-label="Toggle conversations"
            aria-describedby={props.patronusWaiting > 0 ? "patronus-waiting-desc" : undefined}
          >
            <Menu size={22} />
            {props.patronusWaiting > 0 ? (
              <>
                <span className="hamburger-badge" aria-hidden="true">{props.patronusWaiting}</span>
                <span id="patronus-waiting-desc" className="sr-only">
                  {props.patronusWaiting} Patronus{props.patronusWaiting === 1 ? "" : "es"} waiting
                </span>
              </>
            ) : null}
          </button>
        </Tip>
      </div>
      <div className="composer">
        {props.scopedEntity ? (
          <div className="scoped-badge-bar">
            <span className="scoped-badge-prefix">Query Scoped:</span>
            <span className="scoped-pill">
              {props.scopedEntity.type === "case" ? (
                <Cube size={12} aria-hidden="true" />
              ) : (
                <FileText size={12} aria-hidden="true" />
              )}
              <span className="scoped-pill-label">{props.scopedEntity.label ?? props.scopedEntity.ref}</span>
              <button
                type="button"
                className="scoped-badge-dismiss"
                onClick={props.onClearScope}
                aria-label={`Clear ${props.scopedEntity.type === "case" ? "case" : "document"} scope`}
                title={`Clear ${props.scopedEntity.type === "case" ? "case" : "document"} scope`}
              >
                <X size={11} aria-hidden="true" />
              </button>
            </span>
            <span className="scoped-badge-hint">
              Answers grounded in this {props.scopedEntity.type === "case" ? "case" : "document"}
            </span>
          </div>
        ) : null}
        <label className="sr-only" htmlFor="chat-draft">Ask Patronus</label>
        <LexicalComposerInput
          ref={props.composerRef}
          value={props.draft}
          placeholder={
            props.editMode === "regenerate"
              ? "Edit and re-run this prompt..."
              : props.editMode === "resend"
                ? "Edit and re-send as a new prompt..."
                : "Ask about a case, instrument, or part… (or “draft an email about…”)"
          }
          onChange={props.onDraftChange}
          onSend={props.onSend}
          onRecallOlder={props.onRecallOlder}
          onRecallNewer={props.onRecallNewer}
          onCancelRecall={props.onCancelRecall}
          onPasteTsv={props.onPasteTsv}
        />
        <div className="composer-actions" data-tour="composer-rail">
          <div className="vwrap">
            <div className={`vsel ${props.verbosityOpen ? "open" : ""}`} role="group" aria-label="Answer length">
              <button
                type="button"
                className="vsel-cur"
                onClick={() => props.onVerbosityOpenChange(!props.verbosityOpen)}
                aria-expanded={props.verbosityOpen}
                aria-describedby="verbosity-tip"
                aria-label={`Answer length: ${options.find((option) => option.value === props.verbosity)?.label}`}
              >
                {options.find((option) => option.value === props.verbosity)?.short}
              </button>
              <div className="vsel-opts">
                {options.map((option) => (
                  <button
                    key={option.value}
                    type="button"
                    aria-pressed={props.verbosity === option.value}
                    onClick={() => {
                      props.onVerbosityChange(option.value);
                      props.onVerbosityOpenChange(false);
                    }}
                  >
                    {option.label}
                  </button>
                ))}
              </div>
            </div>
            <span className="vtip" id="verbosity-tip" role="tooltip">
              How much detail Patronus gives. Sources are chosen automatically from your prompt, and may be blended.
            </span>
          </div>
          <Tip text={`Answer model: ${ANSWER_MODELS.find((m) => m.value === props.answerModel)?.label ?? props.answerModel} — click to switch`}>
            <button
              type="button"
              className="model-toggle"
              aria-label={`Answer model: ${ANSWER_MODELS.find((m) => m.value === props.answerModel)?.label ?? props.answerModel}. Click to switch.`}
              onClick={() => {
                const i = ANSWER_MODELS.findIndex((m) => m.value === props.answerModel);
                props.onAnswerModelChange(ANSWER_MODELS[(i + 1) % ANSWER_MODELS.length].value);
              }}
            >
              <Cube size={15} />
              <span>{ANSWER_MODELS.find((m) => m.value === props.answerModel)?.short ?? props.answerModel}</span>
            </button>
          </Tip>
          <Tip text={props.think
            ? "Reasoning on — the model thinks step by step before answering (more accurate, slower)"
            : "Reasoning off — faster, more direct answers"}>
            <button
              type="button"
              className={`think-toggle ${props.think ? "on" : ""}`}
              role="switch"
              aria-checked={props.think}
              aria-label="Reasoning"
              onClick={() => props.onThinkChange(!props.think)}
            >
              <Cog size={15} />
              <span>Think</span>
            </button>
          </Tip>
          <Tip text={props.deepSearch
            ? "Deep Search on — searching cases and product documents"
            : "Deep Search off — Salesforce cases only. Turn on to also search the manuals."}>
            <button
              type="button"
              className={`deep-toggle ${props.deepSearch ? "on" : ""}`}
              role="switch"
              aria-checked={props.deepSearch}
              aria-label="Deep Search"
              onClick={() => props.onDeepSearchChange(!props.deepSearch)}
            >
              <BookOpen size={15} />
              <span>Deep</span>
            </button>
          </Tip>
          {props.streaming ? (
            <button type="button" className="send stop" onClick={props.onStop} aria-label="Stop generating" title="Stop generating">
              <Stop size={18} />
            </button>
          ) : (
            <button type="submit" className="send" disabled={props.draft.trim() === ""} aria-label="Send prompt" title="Send prompt">
              <Send size={22} />
            </button>
          )}
        </div>
      </div>
    </form>
  );
}

// RightPanel is the shared right-hand surface with two modes: Disclosure (case/document facts) and Canvas (an
// auto-surfaced part schematic). A tab header switches between whichever modes are available; the panel opens
// (or auto-opens for a canvas) from the App. One aside so the two never fight for the slot.

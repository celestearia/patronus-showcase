// Business Purpose: the conversations rail — the thread list, each thread's row (rename, armed delete,
//   share), the share popover, and the Patronus toast that confirms a send to a colleague.
// Criticality Level: [MED] — it is the only way back to earlier work, and delete is destructive: the row
//   arms first and disarms on a timeout (DELETE_ARM_TIMEOUT_MS) so a stray click cannot drop a thread.
// Interconnections & Dependencies: patronus.ts (COLLEAGUES, IncomingPatronus), ThreadView (MessageBubble for
//   the arrival preview), types.ts (Conversation, EntityRef), icons.tsx. Rendered by App.tsx, which owns the
//   conversation list and its server persistence.
//
// Split out of App.tsx, which had grown to 4k lines with its top-level component alone spanning 1,876.
import { MessageBubble } from "./ThreadView";
import { Archive, ChevronRight, Eye, EyeSlash, PatronusMark, Plus, RotateCcw, SendBack, Trash2, X } from "./icons";
import { COLLEAGUES, type Colleague, type IncomingPatronus } from "./patronus";
import type { Conversation, EntityRef } from "./types";
import { useEffect, useRef, useState } from "react";

// How long an ARMED delete stays armed before auto-disarming. Deleting is a two-click in-row confirm (no
// popup, no countdown): the first click arms the trash (solo + amber, "click again to delete"), the second
// deletes. Auto-disarm so a stray arm never lingers; recovery is simply not clicking again.
const DELETE_ARM_TIMEOUT_MS = 4000;

export function SharePopover(props: { anchor: DOMRect; onPick: (colleague: Colleague) => void; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const { onClose } = props;
  useEffect(() => {
    ref.current?.querySelector<HTMLButtonElement>("button")?.focus();
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") {
        onClose();
      }
    }
    function onDown(event: MouseEvent) {
      if (ref.current && !ref.current.contains(event.target as Node)) {
        onClose();
      }
    }
    window.addEventListener("keydown", onKey);
    window.addEventListener("mousedown", onDown);
    window.addEventListener("scroll", onClose, true);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("scroll", onClose, true);
    };
  }, [onClose]);

  const width = 268;
  const left = Math.max(12, Math.min(props.anchor.left, window.innerWidth - width - 12));
  const top = props.anchor.bottom + 8;
  return (
    <div
      ref={ref}
      className="patronus-popover"
      role="dialog"
      aria-label="Send a Patronus"
      style={{ position: "fixed", top, left, width }}
    >
      <p className="pp-head"><PatronusMark size={14} aria-hidden="true" /> Send a Patronus to…</p>
      <ul className="pp-list">
        {COLLEAGUES.map((colleague) => (
          <li key={colleague.id}>
            <button type="button" onClick={() => props.onPick(colleague)}>
              <span className="pp-name">{colleague.name}</span>
              <span className="pp-role">{colleague.role}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}

// The Patronus flight/receipt toast — tells the send story ("flying…" → "received") or, on the
// receiving side, confirms the receipt was sent. Silvery, polite live region.
export function PatronusToast(props: {
  toast: { kind: "sending"; who: string; stage: "flying" | "received" } | { kind: "receipt"; who: string };
}) {
  const message =
    props.toast.kind === "receipt"
      ? `You let ${props.toast.who} know their Patronus arrived.`
      : props.toast.stage === "flying"
        ? `Your Patronus is flying to ${props.toast.who}…`
        : `${props.toast.who} received your Patronus.`;
  const flying = props.toast.kind === "sending" && props.toast.stage === "flying";
  return (
    <div className={`toast patronus-toast ${flying ? "flying" : "landed"}`} role="status" aria-live="polite">
      <PatronusMark size={16} aria-hidden="true" />
      <span className="toast-msg">{message}</span>
    </div>
  );
}

export function HistoryPanel(props: {
  conversations: Conversation[];
  activeConversationId: string;
  visible: boolean;
  archivedOpen: boolean;
  onNew: () => void;
  onSelect: (id: string) => void;
  onPin: (id: string) => void;
  onArchive: (id: string) => void;
  onDelete: (id: string) => void;
  onEntityOpen: (entity: EntityRef) => void;
  incoming: IncomingPatronus[];
  acceptingPatronusId: string | null;
  onAcceptPatronus: (patronus: IncomingPatronus) => void;
  onDismissPatronus: (id: string) => void;
  onClose: () => void;
  onToggleArchived: () => void;
}) {
  // Last-touched-first: the thread with the most recent activity leads each list. touchedAt is a sortable ms
  // epoch (updatedAt is only a display label). Stable sort keeps insertion order among equal timestamps.
  const byTouched = (a: Conversation, b: Conversation) => b.touchedAt - a.touchedAt;
  const active = props.conversations.filter((conversation) => !conversation.archived).sort(byTouched);
  const archived = props.conversations.filter((conversation) => conversation.archived).sort(byTouched);

  return (
    <aside className="col hist" data-tour="history" data-visible={props.visible} aria-hidden={!props.visible} inert={!props.visible ? true : undefined} aria-label="Conversation history">
      <div className="pane">
        <div className="hist-head">
          <span className="t">Chats</span>
          <button type="button" className="icon-btn new" onClick={props.onNew} aria-label="New conversation" title="New conversation">
            <Plus size={18} />
          </button>
          <button type="button" className="icon-btn hist-close" onClick={props.onClose} aria-label="Close conversations" title="Close conversations">
            <X size={18} />
          </button>
        </div>
        {props.incoming.length > 0 ? (
          <ul className="patronus-inbox" aria-label="Incoming Patronuses">
            {props.incoming.map((patronus) => (
              <li key={patronus.id} className={`patronus-arrival ${patronus.id === props.acceptingPatronusId ? "leaving" : ""}`}>
                <span className="pa-glow" aria-hidden="true"><PatronusMark size={20} /></span>
                <div className="pa-body">
                  <p className="pa-kind">A Patronus from {patronus.from}</p>
                  <p className="pa-title">“{patronus.title}”</p>
                  <div className="pa-actions">
                    <button type="button" className="pa-accept" onClick={() => props.onAcceptPatronus(patronus)}>
                      Accept &amp; open
                    </button>
                    <button
                      type="button"
                      className="pa-reject"
                      aria-label="Send the Patronus back"
                      title="Send it back"
                      onClick={() => props.onDismissPatronus(patronus.id)}
                    >
                      <SendBack size={16} />
                    </button>
                  </div>
                </div>
              </li>
            ))}
          </ul>
        ) : null}
        <ul className="hist-list">
          {active.map((conversation) => (
            <ConversationRow
              key={conversation.id}
              conversation={conversation}
              active={conversation.id === props.activeConversationId}
              onSelect={props.onSelect}
              onPin={props.onPin}
              onArchive={props.onArchive}
              onDelete={props.onDelete}
              onEntityOpen={props.onEntityOpen}
            />
          ))}
        </ul>
        {archived.length > 0 ? (
          <div className={`hist-arch ${props.archivedOpen ? "open" : ""}`}>
            <button type="button" className="arch-toggle" aria-expanded={props.archivedOpen} onClick={props.onToggleArchived}>
              <ChevronRight className="chev" size={13} />
              Archived <span>({archived.length})</span>
            </button>
            <ul className="arch-list">
              {archived.map((conversation) => (
                <ConversationRow
                  key={conversation.id}
                  conversation={conversation}
                  active={conversation.id === props.activeConversationId}
                  onSelect={props.onSelect}
                  onPin={props.onPin}
                  onArchive={props.onArchive}
                  onDelete={props.onDelete}
                  onEntityOpen={props.onEntityOpen}
                />
              ))}
            </ul>
          </div>
        ) : null}
      </div>
    </aside>
  );
}

function ConversationRow(props: {
  conversation: Conversation;
  active: boolean;
  onSelect: (id: string) => void;
  onPin: (id: string) => void;
  onArchive: (id: string) => void;
  onDelete: (id: string) => void;
  onEntityOpen: (entity: EntityRef) => void;
}) {
  // The pull-down toggle expands the thread INLINE, straight down from its title line — a read-only
  // view of the whole conversation (same MessageBubble rendering as the live thread, minus the ways
  // to reply/edit). `pinned` is the persisted "expanded" flag. Rows can expand independently.
  const expanded = props.conversation.pinned;
  const historyId = `conv-history-${props.conversation.id}`;

  // Two-click in-row delete confirm: the first click ARMS the trash (it goes solo + amber, "click again to
  // delete"); the second click deletes via onDelete. Auto-disarms after DELETE_ARM_TIMEOUT_MS or when focus
  // leaves the armed button — so a stray arm never lingers. No popup, no countdown; not clicking again is the undo.
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    if (!armed) {
      return;
    }
    const id = window.setTimeout(() => setArmed(false), DELETE_ARM_TIMEOUT_MS);
    return () => window.clearTimeout(id);
  }, [armed]);

  return (
    <li className={`conv ${props.active ? "active" : ""} ${expanded ? "expanded" : ""} ${armed ? "armed" : ""}`}>
      <div className="conv-row">
        <button type="button" className="cv" onClick={() => props.onSelect(props.conversation.id)}>
          <span className="ct">{props.conversation.title}</span>
          <span className="cs">{props.conversation.snippet}</span>
        </button>
        <div className="acts" aria-label={`${props.conversation.title} actions`}>
          {armed ? (
            // Armed: the trash stands ALONE, amber, "click again to delete" — the whole confirmation, no popup.
            <button
              type="button"
              className="del armed"
              onClick={() => props.onDelete(props.conversation.id)}
              onBlur={() => setArmed(false)}
              aria-label={`Delete ${props.conversation.title} — click again to confirm`}
              title="Click again to delete"
              autoFocus
            >
              <Trash2 size={16} />
            </button>
          ) : (
            <>
              <button
                type="button"
                className={`pop ${expanded ? "pinned" : ""}`}
                aria-pressed={expanded}
                aria-expanded={expanded}
                aria-controls={expanded ? historyId : undefined}
                onClick={() => props.onPin(props.conversation.id)}
                aria-label={expanded ? "Collapse chat history" : "Expand chat history"}
                title={expanded ? "Collapse history" : "Expand history"}
              >
                {expanded ? <Eye size={16} /> : <EyeSlash size={16} />}
              </button>
              <button type="button" className="arch" onClick={() => props.onArchive(props.conversation.id)} aria-label={props.conversation.archived ? "Unarchive conversation" : "Archive conversation"} title={props.conversation.archived ? "Unarchive" : "Archive"}>
                {props.conversation.archived ? <RotateCcw size={16} /> : <Archive size={16} />}
              </button>
              <button type="button" className="del" onClick={() => setArmed(true)} aria-label="Delete conversation" title="Delete">
                <Trash2 size={16} />
              </button>
            </>
          )}
        </div>
      </div>
      {expanded ? (
        <div className="conv-history" id={historyId} role="region" aria-label={`${props.conversation.title} history`}>
          {props.conversation.messages.length === 0 ? (
            <p className="settings-note">This thread has no messages yet.</p>
          ) : (
            props.conversation.messages.map((message) => (
              <MessageBubble
                key={message.id}
                message={message}
                editable={false}
                isEditing={false}
                onEntityOpen={props.onEntityOpen}
                onEditPrompt={() => {}}
                onCopy={(text) => void navigator.clipboard?.writeText(text)}
                onVersionChange={() => {}}
              />
            ))
          )}
        </div>
      ) : null}
    </li>
  );
}

// BUSINESS PURPOSE: Displays a calm, ghosted orientation watermark before the first question,
//   with curated intent starter chips to guide the service engineer to instant troubleshooting queries.
// CRITICALITY: MEDIUM (first-run guidance and onboarding ergonomics).
// INTERCONNECTIONS: Rendered inside the thread column when activeConversation.messages is empty;


// composeClarifyQuery threads the original question and the picked instrument into one grounded query, so the
// gateway retrieves against BOTH ("how do I change the clock" + "Ginkgo") rather than the bare instrument name.

// Business Purpose: The WYSIWYG prompt composer. The FSE types and SEES real formatting (bold, italic, inline
//   code, bulleted/numbered lists, fenced code blocks) as they type; on every change it serializes back to
//   Markdown so what's sent to Patronus is plain Markdown (structure the model can read). Built on Lexical.
// Criticality Level: [HIGH] — the primary chat input. Keyboard model: in a LIST, Enter AND Shift+Enter both
//   continue the list (never send); a plain Enter on an empty item exits to an unindented line; a further Enter
//   there sends. In PROSE, Enter sends and Shift+Enter adds a new line. In a CODE block, both insert a newline.
//   Also preserves ↑/↓ prompt recall, Escape cancels recall, table paste → Markdown, and focus control.
// Interconnections & Dependencies: Rendered by Composer in App.tsx (replaces the raw textarea). The parent owns
//   the Markdown draft string; this component renders it formatted and reports edits back as Markdown.
import { forwardRef, useEffect, useImperativeHandle, useRef } from "react";
import { LexicalComposer } from "@lexical/react/LexicalComposer";
import { RichTextPlugin } from "@lexical/react/LexicalRichTextPlugin";
import { ContentEditable } from "@lexical/react/LexicalContentEditable";
import { LexicalErrorBoundary } from "@lexical/react/LexicalErrorBoundary";
import { HistoryPlugin } from "@lexical/react/LexicalHistoryPlugin";
import { OnChangePlugin } from "@lexical/react/LexicalOnChangePlugin";
import { ListPlugin } from "@lexical/react/LexicalListPlugin";
import { MarkdownShortcutPlugin } from "@lexical/react/LexicalMarkdownShortcutPlugin";
import { useLexicalComposerContext } from "@lexical/react/LexicalComposerContext";
import {
  $convertFromMarkdownString,
  $convertToMarkdownString,
  ELEMENT_TRANSFORMERS,
  MULTILINE_ELEMENT_TRANSFORMERS,
  TEXT_FORMAT_TRANSFORMERS,
  type Transformer
} from "@lexical/markdown";
import { HeadingNode, QuoteNode } from "@lexical/rich-text";
import { $isListItemNode, ListItemNode, ListNode } from "@lexical/list";
import { $isCodeNode, CodeHighlightNode, CodeNode } from "@lexical/code";
import { $findMatchingParent } from "@lexical/utils";
import {
  $getRoot,
  $getSelection,
  $isRangeSelection,
  COMMAND_PRIORITY_HIGH,
  COMMAND_PRIORITY_LOW,
  KEY_ARROW_DOWN_COMMAND,
  KEY_ARROW_UP_COMMAND,
  KEY_ENTER_COMMAND,
  KEY_ESCAPE_COMMAND,
  PASTE_COMMAND
} from "lexical";

// Markdown subset we support — deliberately excludes LINK (TEXT_MATCH_TRANSFORMERS), so no LinkNode is needed
// and a stray "http://" never trips a transformer. Covers headings, quote, fenced code, lists, bold, italic,
// inline code — matching the color-cue set the composer highlighted before.
const MD: Transformer[] = [
  ...MULTILINE_ELEMENT_TRANSFORMERS,
  ...ELEMENT_TRANSFORMERS,
  ...TEXT_FORMAT_TRANSFORMERS
];

const THEME = {
  paragraph: "lx-p",
  quote: "lx-quote",
  heading: { h1: "lx-h1", h2: "lx-h2", h3: "lx-h3", h4: "lx-h4", h5: "lx-h5", h6: "lx-h6" },
  list: { ul: "lx-ul", ol: "lx-ol", listitem: "lx-li", nested: { listitem: "lx-nested-li" } },
  text: { bold: "lx-bold", italic: "lx-italic", code: "lx-inline-code" },
  code: "lx-code-block"
};

export interface LexicalComposerInputHandle {
  focus: () => void;
}

interface LexicalComposerInputProps {
  value: string;
  placeholder: string;
  onChange: (markdown: string) => void;
  onSend: () => void;
  onRecallOlder: () => boolean; // ↑ at the top of the editor; returns true if a prompt was recalled
  onRecallNewer: () => boolean; // ↓ at the bottom; returns true if handled
  onCancelRecall: () => boolean; // Escape; returns true if it exited recall
  onPasteTsv: (text: string) => string | null; // spreadsheet paste → Markdown table, or null to fall through
}

// serialize reads the current editor state as Markdown (must run inside editor.read/update).
function serialize(): string {
  return $convertToMarkdownString(MD);
}

export const LexicalComposerInput = forwardRef<LexicalComposerInputHandle, LexicalComposerInputProps>(
  function LexicalComposerInput(props, ref) {
    return (
      <LexicalComposer
        initialConfig={{
          namespace: "patronus-composer",
          theme: THEME,
          nodes: [HeadingNode, QuoteNode, ListNode, ListItemNode, CodeNode, CodeHighlightNode],
          // Seed the editor from the initial Markdown draft (recall/regenerate/email flows also push via ValueSync).
          editorState: () => $convertFromMarkdownString(props.value ?? "", MD),
          onError(error) {
            // Never let an editor error take down the composer; surface it for debugging.
            console.error("Lexical composer error:", error);
          }
        }}
      >
        <div className="lx-input-wrap">
          <RichTextPlugin
            contentEditable={
              <ContentEditable
                id="chat-draft"
                className="lx-input"
                aria-label="Ask Patronus"
                aria-placeholder={props.placeholder}
                placeholder={<div className="lx-placeholder">{props.placeholder}</div>}
              />
            }
            ErrorBoundary={LexicalErrorBoundary}
          />
        </div>
        <HistoryPlugin />
        <ListPlugin />
        <MarkdownShortcutPlugin transformers={MD} />
        <OnChangePlugin onChange={(editorState) => editorState.read(() => props.onChange(serialize()))} />
        <ValueSyncPlugin value={props.value} />
        <KeyBindingsPlugin
          onSend={props.onSend}
          onRecallOlder={props.onRecallOlder}
          onRecallNewer={props.onRecallNewer}
          onCancelRecall={props.onCancelRecall}
          onPasteTsv={props.onPasteTsv}
        />
        <FocusHandlePlugin handleRef={ref} />
      </LexicalComposer>
    );
  }
);

// ValueSyncPlugin makes the editor reflect EXTERNAL draft changes (↑/↓ recall, regenerate, "draft an email…",
// clear-on-send) without a feedback loop: it reloads only when the incoming value differs from the last Markdown
// the editor itself emitted. On reload it drops the caret at the end (recall expects an editable, end-positioned
// draft).
function ValueSyncPlugin({ value }: { value: string }) {
  const [editor] = useLexicalComposerContext();
  const lastMarkdown = useRef<string | null>(null);

  // Track what the editor emits so an echo (our own onChange → setDraft → value) never triggers a reload.
  useEffect(() => {
    return editor.registerUpdateListener(({ editorState }) => {
      editorState.read(() => {
        lastMarkdown.current = serialize();
      });
    });
  }, [editor]);

  useEffect(() => {
    if (value === lastMarkdown.current) {
      return;
    }
    editor.update(() => {
      $convertFromMarkdownString(value ?? "", MD);
      const root = $getRoot();
      root.selectEnd();
    });
    lastMarkdown.current = value;
  }, [editor, value]);

  return null;
}

function KeyBindingsPlugin(props: {
  onSend: () => void;
  onRecallOlder: () => boolean;
  onRecallNewer: () => boolean;
  onCancelRecall: () => boolean;
  onPasteTsv: (text: string) => string | null;
}) {
  const [editor] = useLexicalComposerContext();
  const { onSend, onRecallOlder, onRecallNewer, onCancelRecall, onPasteTsv } = props;

  useEffect(() => {
    const unregisterEnter = editor.registerCommand(
      KEY_ENTER_COMMAND,
      (event) => {
        const selection = $getSelection();
        const node = $isRangeSelection(selection) ? selection.anchor.getNode() : null;

        // Inside a fenced code block, Enter and Shift+Enter both insert a newline — never send.
        if (node !== null && $findMatchingParent(node, $isCodeNode) !== null) {
          return false;
        }
        // Shift+Enter NEVER sends. It inserts a new BLOCK — a new paragraph in prose, or the next item in a list
        // — via insertParagraph, NOT Shift+Enter's built-in soft line break. The distinction matters: a soft
        // break keeps the caret mid-paragraph, so a following "- " / "1. " / "``` " does NOT autoformat (the
        // markdown shortcut only fires at the start of a block); a fresh block lets it fire. Command handlers run
        // inside an editor.update, so we mutate the selection directly. In a list, insertParagraph continues it
        // (or exits from an empty item) — exactly what plain Enter does there.
        if (event?.shiftKey) {
          if ($isRangeSelection(selection)) {
            event.preventDefault();
            selection.insertParagraph();
            return true;
          }
          return false;
        }
        // Plain Enter: in a list, continue the list / exit from an empty item (Lexical default, never sends); in
        // prose, SEND. So the send gesture from a list is: Enter to exit to a plain line, then Enter to send.
        if (node !== null && $findMatchingParent(node, $isListItemNode) !== null) {
          return false;
        }
        event?.preventDefault();
        onSend();
        return true;
      },
      COMMAND_PRIORITY_HIGH
    );

    const unregisterUp = editor.registerCommand(
      KEY_ARROW_UP_COMMAND,
      (event) => {
        const selection = $getSelection();
        if (!$isRangeSelection(selection) || !selection.isCollapsed()) {
          return false;
        }
        // Only recall when the caret sits in the FIRST top-level block (↑ would otherwise leave the editor).
        const top = selection.anchor.getNode().getTopLevelElement();
        if (top !== null && top === $getRoot().getFirstChild()) {
          if (onRecallOlder()) {
            event?.preventDefault();
            return true;
          }
        }
        return false;
      },
      COMMAND_PRIORITY_LOW
    );

    const unregisterDown = editor.registerCommand(
      KEY_ARROW_DOWN_COMMAND,
      (event) => {
        const selection = $getSelection();
        if (!$isRangeSelection(selection) || !selection.isCollapsed()) {
          return false;
        }
        const top = selection.anchor.getNode().getTopLevelElement();
        if (top !== null && top === $getRoot().getLastChild()) {
          if (onRecallNewer()) {
            event?.preventDefault();
            return true;
          }
        }
        return false;
      },
      COMMAND_PRIORITY_LOW
    );

    const unregisterEscape = editor.registerCommand(
      KEY_ESCAPE_COMMAND,
      () => onCancelRecall(),
      COMMAND_PRIORITY_LOW
    );

    const unregisterPaste = editor.registerCommand(
      PASTE_COMMAND,
      (event) => {
        // Duck-type the clipboard rather than `instanceof ClipboardEvent`: that global is undefined in jsdom
        // (component tests) and would throw a ReferenceError, and the type varies across environments anyway.
        const clipboard =
          event && typeof event === "object" && "clipboardData" in event
            ? (event as { clipboardData: DataTransfer | null }).clipboardData
            : null;
        if (!clipboard) {
          return false;
        }
        const md = onPasteTsv(clipboard.getData("text/plain"));
        if (md === null) {
          return false; // not a table — let the normal paste run
        }
        event.preventDefault();
        editor.update(() => {
          const selection = $getSelection();
          if ($isRangeSelection(selection)) {
            selection.insertText(md);
          }
        });
        return true;
      },
      COMMAND_PRIORITY_HIGH
    );

    return () => {
      unregisterEnter();
      unregisterUp();
      unregisterDown();
      unregisterEscape();
      unregisterPaste();
    };
  }, [editor, onSend, onRecallOlder, onRecallNewer, onCancelRecall, onPasteTsv]);

  return null;
}

function FocusHandlePlugin({ handleRef }: { handleRef: React.ForwardedRef<LexicalComposerInputHandle> }) {
  const [editor] = useLexicalComposerContext();
  useImperativeHandle(handleRef, () => ({ focus: () => editor.focus() }), [editor]);
  return null;
}

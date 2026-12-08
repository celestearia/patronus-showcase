// Test helper for the Lexical WYSIWYG composer (LexicalComposerInput). The composer is a contenteditable, not a
// <textarea>, so `fireEvent.change(box, { target: { value } })` does nothing — jsdom can't drive a contenteditable
// through a `change` event, and Lexical ignores synthetic beforeinput/paste in jsdom. The reliable seam is the
// editor's own public API: Lexical attaches the LexicalEditor to its root DOM node as `__lexicalEditor`, so we grab
// it and run an editor.update(). That fires OnChangePlugin → the app's onChange → setDraft, exactly as typing would.
import { act, screen } from "@testing-library/react";
import { $createParagraphNode, $createTextNode, $getRoot, type LexicalEditor } from "lexical";

type EditableWithEditor = HTMLElement & { __lexicalEditor?: LexicalEditor };

// getComposer returns the composer's contenteditable element (role=textbox, aria-label "Ask Patronus").
export function getComposer(): EditableWithEditor {
  return screen.getByRole("textbox", { name: "Ask Patronus" }) as EditableWithEditor;
}

function getComposerEditor(): LexicalEditor {
  const editor = getComposer().__lexicalEditor;
  if (!editor) {
    throw new Error("Lexical composer editor not mounted (no __lexicalEditor on the contenteditable root)");
  }
  return editor;
}

// setComposerText replaces the composer's entire content with `text` as a single paragraph and drops the caret at
// the end — the contenteditable analogue of the old `fireEvent.change(textarea, { target: { value: text } })`. It
// drives the real editor, so the app's draft state updates through the normal onChange path.
export function setComposerText(text: string): void {
  const editor = getComposerEditor();
  act(() => {
    editor.update(
      () => {
        const root = $getRoot();
        root.clear();
        const paragraph = $createParagraphNode();
        if (text.length > 0) {
          paragraph.append($createTextNode(text));
        }
        root.append(paragraph);
        root.selectEnd();
      },
      // discrete forces a synchronous commit, so OnChangePlugin's onChange (→ the app's setDraft) fires before
      // this returns — without it Lexical defers the listener to a microtask and the draft wouldn't be set when
      // the test's next synchronous line (e.g. clicking Send) runs.
      { discrete: true }
    );
  });
}

// composerText is the current plain-text content of the composer (the contenteditable's textContent). An empty
// editor reads as "" (Lexical renders an empty paragraph as <p><br></p>).
export function composerText(): string {
  return getComposer().textContent ?? "";
}

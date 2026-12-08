import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent, act } from "@testing-library/react";
import { createRef } from "react";
import { $createTextNode, $getRoot, type LexicalEditor } from "lexical";
import { $createListItemNode, $createListNode, $isListNode } from "@lexical/list";
import { LexicalComposerInput, type LexicalComposerInputHandle } from "./LexicalComposerInput";
import { setComposerText, composerText } from "./test/composer";

type Props = React.ComponentProps<typeof LexicalComposerInput>;

function renderComposer(overrides: Partial<Props> = {}) {
  const onChange = vi.fn();
  const onSend = vi.fn();
  const onRecallOlder = vi.fn(() => true);
  const onRecallNewer = vi.fn(() => true);
  const onCancelRecall = vi.fn(() => true);
  const onPasteTsv = vi.fn<(text: string) => string | null>(() => null);
  const props: Props = {
    value: "",
    placeholder: "Ask Patronus",
    onChange,
    onSend,
    onRecallOlder,
    onRecallNewer,
    onCancelRecall,
    onPasteTsv,
    ...overrides
  };
  const utils = render(<LexicalComposerInput {...props} />);
  const box = screen.getByRole("textbox", { name: "Ask Patronus" });
  return { ...utils, box, onChange, onSend, onRecallOlder, onRecallNewer, onCancelRecall, onPasteTsv };
}

describe("LexicalComposerInput", () => {
  it("exposes the contenteditable as a textbox named by its aria-label", () => {
    const { box } = renderComposer();
    expect(box.id).toBe("chat-draft");
    expect(box.getAttribute("contenteditable")).toBe("true");
  });

  it("Enter sends; Shift+Enter inserts a newline and never sends", () => {
    const { box, onSend } = renderComposer({ value: "a question" });
    act(() => {
      box.focus();
      fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
    });
    expect(onSend).not.toHaveBeenCalled(); // Shift+Enter is a line break, not a submit

    act(() => {
      fireEvent.keyDown(box, { key: "Enter" });
    });
    expect(onSend).toHaveBeenCalledTimes(1);
  });

  it("in a list, neither Enter nor Shift+Enter sends (list continuation is verified in-browser)", () => {
    const { box, onSend } = renderComposer();
    const editor = (box as HTMLElement & { __lexicalEditor?: LexicalEditor }).__lexicalEditor!;
    // Build a one-item bullet list with the caret at the end of the item.
    act(() => {
      editor.update(
        () => {
          const root = $getRoot();
          root.clear();
          const list = $createListNode("bullet");
          const item = $createListItemNode();
          item.append($createTextNode("buy milk"));
          list.append(item);
          root.append(list);
          item.selectEnd();
        },
        { discrete: true }
      );
    });
    expect(editor.getEditorState().read(() => $isListNode($getRoot().getFirstChild()))).toBe(true);

    // The regression guard: inside a list, a plain Enter (continue) and a Shift+Enter (continue) must NOT send —
    // sending only happens from a plain unindented line. (The actual continue/exit list mutation depends on
    // Lexical's DOM selection, which jsdom doesn't model faithfully, so the full flow is asserted in Playwright.)
    act(() => {
      fireEvent.keyDown(box, { key: "Enter" });
      fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
    });
    expect(onSend).not.toHaveBeenCalled();
  });

  it("ArrowUp at the top recalls older, ArrowDown at the bottom recalls newer, Escape cancels", () => {
    const { box, onRecallOlder, onRecallNewer, onCancelRecall } = renderComposer({ value: "draft" });
    act(() => {
      box.focus();
      fireEvent.keyDown(box, { key: "ArrowUp" });
    });
    expect(onRecallOlder).toHaveBeenCalled();
    act(() => {
      fireEvent.keyDown(box, { key: "ArrowDown" });
    });
    expect(onRecallNewer).toHaveBeenCalled();
    act(() => {
      fireEvent.keyDown(box, { key: "Escape" });
    });
    expect(onCancelRecall).toHaveBeenCalled();
  });

  it("reflects an external value change (recall / regenerate / email / clear) and then stops re-syncing", async () => {
    const onChange = vi.fn();
    const { rerender } = renderComposer({ onChange });
    const rerenderWith = (value: string) =>
      rerender(
        <LexicalComposerInput
          value={value}
          placeholder="Ask Patronus"
          onChange={onChange}
          onSend={() => {}}
          onRecallOlder={() => true}
          onRecallNewer={() => true}
          onCancelRecall={() => true}
          onPasteTsv={() => null}
        />
      );
    await act(async () => {
      rerenderWith("Dear team, here is the update");
      await Promise.resolve();
    });
    expect(composerText()).toContain("Dear team, here is the update");

    // Feedback-loop guard: re-rendering with the SAME value the editor already holds must not re-convert it (the
    // ValueSyncPlugin compares against the last Markdown it emitted). Applying it once fires onChange; applying it
    // again must not fire any further onChange, or setDraft→value→sync would cycle.
    onChange.mockClear();
    await act(async () => {
      rerenderWith("Dear team, here is the update");
      await Promise.resolve();
    });
    expect(onChange).not.toHaveBeenCalled();
  });

  it("does not throw on paste when ClipboardEvent is undefined (jsdom) and routes text through onPasteTsv", () => {
    // Regression: the handler used `event instanceof ClipboardEvent`, which throws a ReferenceError wherever that
    // global is absent. It must duck-type the clipboard instead.
    const onPasteTsv = vi.fn<(text: string) => string | null>(() => null);
    const { box } = renderComposer({ onPasteTsv });
    expect(() =>
      act(() => {
        box.focus();
        fireEvent.paste(box, {
          clipboardData: { getData: (t: string) => (t === "text/plain" ? "plain pasted text" : ""), types: ["text/plain"] }
        });
      })
    ).not.toThrow();
    expect(onPasteTsv).toHaveBeenCalledWith("plain pasted text");
  });

  it("inserts the Markdown table onPasteTsv returns for a tabular paste", async () => {
    const onPasteTsv = vi.fn<(text: string) => string | null>(() => "col-a col-b header row");
    const { box } = renderComposer({ onPasteTsv });
    await act(async () => {
      box.focus();
      fireEvent.paste(box, {
        clipboardData: { getData: () => "a\tb\n1\t2", types: ["text/plain"] }
      });
      await Promise.resolve();
    });
    expect(onPasteTsv).toHaveBeenCalledWith("a\tb\n1\t2");
    // The returned Markdown (not the raw TSV) is what lands in the editor.
    expect(composerText()).toContain("col-a col-b header row");
  });

  it("serializes typed content back to Markdown through onChange", () => {
    const { onChange } = renderComposer();
    setComposerText("low conductivity buffer");
    expect(onChange).toHaveBeenCalledWith("low conductivity buffer");
  });

  it("focus() via the imperative handle focuses the editor without throwing", () => {
    const ref = createRef<LexicalComposerInputHandle>();
    render(
      <LexicalComposerInput
        ref={ref}
        value=""
        placeholder="Ask Patronus"
        onChange={() => {}}
        onSend={() => {}}
        onRecallOlder={() => false}
        onRecallNewer={() => false}
        onCancelRecall={() => false}
        onPasteTsv={() => null}
      />
    );
    expect(() => act(() => ref.current?.focus())).not.toThrow();
  });
});

import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { CommandPalette, type CommandPaletteProps } from "./CommandPalette";
import type { Conversation } from "./types";

describe("CommandPalette", () => {
  const dummyConversations: Conversation[] = [
    {
      id: "conv-1",
      title: "Aspen Flow Rate Failure",
      snippet: "Check pressure sensor calibration",
      updatedAt: "10:00",
      touchedAt: 2,
      pinned: false,
      archived: false,
      messages: []
    },
    {
      id: "conv-2",
      title: "Electrode Voltage Diagnostic",
      snippet: "Inspect cable harness",
      updatedAt: "09:30",
      touchedAt: 1,
      pinned: false,
      archived: false,
      messages: []
    }
  ];

  // Full, valid prop set for the focus/keyboard tests below; override only what a case cares about.
  function makeProps(overrides: Partial<CommandPaletteProps> = {}): CommandPaletteProps {
    return {
      isOpen: true,
      onOpen: vi.fn(),
      onClose: vi.fn(),
      conversations: dummyConversations,
      activeConversationId: "conv-1",
      onSelectConversation: vi.fn(),
      onNewConversation: vi.fn(),
      onToggleTheme: vi.fn(),
      theme: "dark",
      answerModel: "ornith-1.5:35b",
      onSelectModel: vi.fn(),
      deepSearch: false,
      onToggleDeepSearch: vi.fn(),
      ...overrides
    };
  }

  it("shows a resting trigger (no listbox or input) when closed", () => {
    render(<CommandPalette {...makeProps({ isOpen: false })} />);
    expect(screen.getByRole("button", { name: "Search or run a command" })).toBeDefined();
    // The expanding field, combobox and dropdown only exist once opened.
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("asks to open when the resting trigger is clicked", () => {
    const onOpen = vi.fn();
    render(<CommandPalette {...makeProps({ isOpen: false, onOpen })} />);
    fireEvent.click(screen.getByRole("button", { name: "Search or run a command" }));
    expect(onOpen).toHaveBeenCalledTimes(1);
  });

  it("renders the combobox + options and focuses the input when open", () => {
    render(<CommandPalette {...makeProps()} />);
    const combobox = screen.getByRole("combobox");
    expect(combobox).toBeDefined();
    // Non-modal: it is a combobox/listbox, not a dialog.
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(combobox).toHaveAttribute("aria-expanded", "true");
    expect(combobox).toHaveAttribute("aria-controls", "cmd-palette-list");
    expect(document.activeElement).toBe(combobox);
    expect(screen.getByText("New Support Thread")).toBeDefined();
    expect(screen.getByText("Aspen Flow Rate Failure")).toBeDefined();
  });

  it("filters actions and threads based on user query", () => {
    render(<CommandPalette {...makeProps()} />);
    fireEvent.change(screen.getByRole("combobox"), { target: { value: "electrode" } });

    expect(screen.getByText("Electrode Voltage Diagnostic")).toBeDefined();
    expect(screen.queryByText("Aspen Flow Rate Failure")).toBeNull();
  });

  it("executes an action when clicked (and closes)", () => {
    const onNewConversation = vi.fn();
    const onClose = vi.fn();
    render(<CommandPalette {...makeProps({ onNewConversation, onClose })} />);
    fireEvent.click(screen.getByText("New Support Thread"));

    expect(onNewConversation).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it("moves the active option with arrow keys and closes on Escape", () => {
    const onClose = vi.fn();
    render(<CommandPalette {...makeProps({ onClose })} />);
    const combobox = screen.getByRole("combobox");

    // First option is active on open; ArrowDown advances aria-activedescendant to the second.
    expect(combobox).toHaveAttribute("aria-activedescendant", "cmd-item-new-thread");
    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    expect(combobox).toHaveAttribute("aria-activedescendant", "cmd-item-toggle-theme");

    fireEvent.keyDown(combobox, { key: "Escape" });
    expect(onClose).toHaveBeenCalled();
  });

  it("pressing Enter runs the active option only from the input, not the close button", () => {
    const onNewConversation = vi.fn();
    render(<CommandPalette {...makeProps({ onNewConversation })} />);
    // Enter on the close button must NOT fire the highlighted action (it activates the button).
    fireEvent.keyDown(screen.getByRole("button", { name: "Close search" }), { key: "Enter" });
    expect(onNewConversation).not.toHaveBeenCalled();
    // Enter on the input fires the active option.
    fireEvent.keyDown(screen.getByRole("combobox"), { key: "Enter" });
    expect(onNewConversation).toHaveBeenCalled();
  });

  it("stops Escape from bubbling to an outer window-level handler", () => {
    const onClose = vi.fn();
    const outerEscape = vi.fn();
    window.addEventListener("keydown", outerEscape);
    try {
      render(<CommandPalette {...makeProps({ onClose })} />);
      fireEvent.keyDown(screen.getByRole("combobox"), { key: "Escape" });

      expect(onClose).toHaveBeenCalledTimes(1);
      // stopPropagation() must keep App's window Escape handler from also firing (and closing an
      // unrelated surface).
      expect(outerEscape).not.toHaveBeenCalled();
    } finally {
      window.removeEventListener("keydown", outerEscape);
    }
  });

  it("closes on an outside pointer-down (no scrim — it is a dropdown)", () => {
    const onClose = vi.fn();
    render(<CommandPalette {...makeProps({ onClose })} />);
    fireEvent.mouseDown(document.body);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("does NOT close on a pointer-down inside the search cell", () => {
    const onClose = vi.fn();
    render(<CommandPalette {...makeProps({ onClose })} />);
    fireEvent.mouseDown(screen.getByRole("combobox"));
    expect(onClose).not.toHaveBeenCalled();
  });

  it("restores focus to the opener element when it closes", () => {
    function Harness({ open }: { open: boolean }) {
      return (
        <>
          <button type="button">Opener</button>
          <CommandPalette {...makeProps({ isOpen: open })} />
        </>
      );
    }

    const { rerender } = render(<Harness open={false} />);
    const opener = screen.getByRole("button", { name: "Opener" });
    opener.focus();
    expect(document.activeElement).toBe(opener);

    rerender(<Harness open={true} />);
    // Opening pulls focus into the palette (the search input).
    expect(document.activeElement).toBe(screen.getByRole("combobox"));

    rerender(<Harness open={false} />);
    // Closing hands focus back to the opener.
    expect(document.activeElement).toBe(opener);
  });

  it("renders its results inside the shared .header-reveal dropdown card", () => {
    const { container } = render(<CommandPalette {...makeProps()} />);
    const reveal = container.querySelector(".header-reveal");
    expect(reveal).not.toBeNull();
    // The listbox lives inside the shared card.
    expect(reveal?.querySelector('[role="listbox"]')).not.toBeNull();
  });
});

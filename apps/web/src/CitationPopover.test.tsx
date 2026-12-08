import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, act } from "@testing-library/react";
import { CitationPopover } from "./CitationPopover";
import type { Citation } from "./types";

describe("CitationPopover", () => {
  const dummyDocCitation: Citation = {
    id: "doc:memo-17",
    label: "MEMO-17 Acme Protocols",
    sourceType: "manual"
  };

  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("renders children without popover initially", () => {
    render(
      <CitationPopover citation={dummyDocCitation}>
        <button type="button">Open MEMO-17</button>
      </CitationPopover>
    );

    expect(screen.getByRole("button", { name: "Open MEMO-17" })).toBeDefined();
    expect(screen.queryByRole("tooltip")).toBeNull();
  });

  it("reveals popover tooltip on mouse enter after hover debounce", () => {
    render(
      <CitationPopover citation={dummyDocCitation}>
        <button type="button">Open MEMO-17</button>
      </CitationPopover>
    );

    const trigger = screen.getByRole("button", { name: "Open MEMO-17" });
    fireEvent.mouseEnter(trigger);

    // Debounce delay
    expect(screen.queryByRole("tooltip")).toBeNull();

    act(() => {
      vi.advanceTimersByTime(200);
    });

    expect(screen.getByRole("tooltip")).toBeDefined();
    expect(screen.getByText("Technical Document")).toBeDefined();
    expect(screen.getByText("MEMO-17 Acme Protocols")).toBeDefined();
  });

  it("hides popover on mouse leave after hide delay", () => {
    render(
      <CitationPopover citation={dummyDocCitation}>
        <button type="button">Open MEMO-17</button>
      </CitationPopover>
    );

    const trigger = screen.getByRole("button", { name: "Open MEMO-17" });
    fireEvent.mouseEnter(trigger);
    act(() => {
      vi.advanceTimersByTime(200);
    });
    expect(screen.getByRole("tooltip")).toBeDefined();

    fireEvent.mouseLeave(trigger);
    act(() => {
      vi.advanceTimersByTime(150);
    });

    expect(screen.queryByRole("tooltip")).toBeNull();
  });

  it("clears a pending hover timer on unmount (no timer leak)", () => {
    const clearSpy = vi.spyOn(window, "clearTimeout");
    const { unmount } = render(
      <CitationPopover citation={dummyDocCitation}>
        <button type="button">Open MEMO-17</button>
      </CitationPopover>
    );

    // Arm the show timer, then tear down before it fires.
    fireEvent.mouseEnter(screen.getByRole("button", { name: "Open MEMO-17" }));
    expect(clearSpy).not.toHaveBeenCalled();

    unmount();
    // Without the unmount cleanup this timer would leak (and could setState post-teardown).
    expect(clearSpy).toHaveBeenCalled();
    clearSpy.mockRestore();
  });
});

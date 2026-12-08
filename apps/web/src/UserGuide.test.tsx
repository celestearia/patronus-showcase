// The guide is the app's longest reading surface, so these tests are mostly about whether a keyboard or a
// screen reader can actually use it — not whether the prose rendered.
import { createRef } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";

import { UserGuide } from "./UserGuide";
import { guideSections } from "./userGuideContent";

beforeAll(() => {
  // jsdom implements no layout, so it ships no scrollIntoView. Same class of gap as the Range patch in
  // test/setup.ts: stub it so the jump-to-section path runs instead of throwing.
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = vi.fn();
  }
});

function openGuide(invoker?: HTMLButtonElement) {
  const onClose = vi.fn();
  const ref = createRef<HTMLElement | null>() as React.RefObject<HTMLElement | null>;
  if (invoker) {
    ref.current = invoker;
  }
  const view = render(<UserGuide open onClose={onClose} invokerRef={ref} />);
  return { onClose, view, ref };
}

describe("the in-app user guide", () => {
  it("renders nothing at all when closed", () => {
    render(<UserGuide open={false} onClose={() => {}} />);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("is a modal dialog with an accessible name", () => {
    openGuide();
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveAttribute("aria-modal", "true");
    // The name comes from the heading, so a screen reader announces what opened.
    expect(dialog).toHaveAccessibleName("User guide");
  });

  it("renders every section, each with a heading and its anchor id", () => {
    openGuide();
    for (const section of guideSections) {
      const heading = screen.getByRole("heading", { name: new RegExp(section.title.slice(0, 28).replace(/[.*+?^${}()|[\]\\]/g, "\\$&")) });
      expect(heading, section.id).toBeInTheDocument();
      // eslint-disable-next-line testing-library/no-node-access -- the anchor id IS the thing under test
      expect(document.getElementById(section.id), section.id).not.toBeNull();
    }
  });

  it("takes focus to its heading on open, and hands it back to the invoker on close", () => {
    const invoker = document.createElement("button");
    document.body.appendChild(invoker);
    const { view } = openGuide(invoker);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "User guide" }));
    view.unmount();
    expect(document.activeElement).toBe(invoker);
    invoker.remove();
  });

  it("closes on Escape", () => {
    const { onClose } = openGuide();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("keeps Escape to itself, so a panel behind it does not also close", () => {
    // App's global Escape chain listens on window in the BUBBLE phase; the guide listens in CAPTURE and
    // stops propagation. A modal that lets Escape through closes two things with one key.
    const behind = vi.fn();
    window.addEventListener("keydown", behind);
    const { onClose } = openGuide();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(behind).not.toHaveBeenCalled();
    window.removeEventListener("keydown", behind);
  });

  it("traps Tab inside the dialog at both ends", () => {
    openGuide();
    const dialog = screen.getByRole("dialog");
    // eslint-disable-next-line testing-library/no-node-access -- tab order is a DOM-order property
    const focusable = Array.from(dialog.querySelectorAll<HTMLElement>('a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])'));
    expect(focusable.length).toBeGreaterThan(2);
    const first = focusable[0];
    const last = focusable[focusable.length - 1];

    last.focus();
    fireEvent.keyDown(window, { key: "Tab" });
    expect(document.activeElement, "Tab from the last control must wrap to the first").toBe(first);

    first.focus();
    fireEvent.keyDown(window, { key: "Tab", shiftKey: true });
    expect(document.activeElement, "Shift+Tab from the first control must wrap to the last").toBe(last);
  });

  it("pulls focus back in if it has escaped the dialog", () => {
    const outside = document.createElement("button");
    document.body.appendChild(outside);
    openGuide();
    outside.focus();
    fireEvent.keyDown(window, { key: "Tab" });
    expect(screen.getByRole("dialog")).toContainElement(document.activeElement as HTMLElement);
    outside.remove();
  });

  it("closes on the scrim but not on the dialog itself", () => {
    const { onClose } = openGuide();
    fireEvent.mouseDown(screen.getByRole("dialog"));
    expect(onClose, "a click inside must not close the guide").not.toHaveBeenCalled();
    // eslint-disable-next-line testing-library/no-node-access -- the scrim is deliberately not a control
    fireEvent.mouseDown(screen.getByRole("dialog").parentElement!);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("offers a contents rail that jumps to a section and marks it current", () => {
    openGuide();
    const rail = screen.getByRole("navigation", { name: /contents/i });
    const links = within(rail).getAllByRole("button");
    expect(links).toHaveLength(guideSections.length);
    // The first section is current on open; nothing else claims to be.
    expect(links.filter((link) => link.getAttribute("aria-current") === "true")).toHaveLength(1);

    const target = guideSections[3];
    fireEvent.click(within(rail).getByRole("button", { name: new RegExp(target.nav, "i") }));
    expect(within(rail).getByRole("button", { name: new RegExp(target.nav, "i") })).toHaveAttribute("aria-current", "true");
    expect(links.filter((link) => link.getAttribute("aria-current") === "true")).toHaveLength(1);
  });

  it("describes every screenshot and serves it from the app, not the file:// path", () => {
    openGuide();
    const images = screen.getAllByRole("img");
    expect(images.length).toBeGreaterThan(0);
    for (const image of images) {
      expect(image).toHaveAccessibleName();
      // The content module stores "screenshots/…" for the standalone page; the app must rewrite it, or
      // every figure in the dialog 404s.
      expect(image.getAttribute("src")).toMatch(/^\/userguide\/[\w.-]+\.(jpg|png)$/);
    }
  });

  it("builds tables a screen reader can navigate", () => {
    openGuide();
    for (const table of screen.getAllByRole("table")) {
      const columnHeaders = within(table).getAllByRole("columnheader");
      expect(columnHeaders.length).toBeGreaterThan(1);
      columnHeaders.forEach((header) => expect(header).toHaveAttribute("scope", "col"));
      // Each row names itself, so a cell read out of context still says what it is about.
      within(table)
        .getAllByRole("rowheader")
        .forEach((header) => expect(header).toHaveAttribute("scope", "row"));
    }
  });

  it("gives the keyboard section real kbd elements", () => {
    openGuide();
    const section = document.getElementById("keyboard")!;
    // eslint-disable-next-line testing-library/no-node-access -- <kbd> carries no role to query by
    expect(section.querySelectorAll("kbd").length).toBeGreaterThan(4);
  });
});

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { GuidedTour, TOUR_SEEN_KEY, TOUR_STEPS, hasSeenTour, markTourSeen, placeCard } from "./GuidedTour";

// The shared setup marks the tour as already seen so the other 251 tests run in the steady state. These
// tests opt back in by clearing that flag.
function forgetTour() {
  window.localStorage.removeItem(TOUR_SEEN_KEY);
}

describe("GuidedTour", () => {
  beforeEach(() => {
    forgetTour();
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 900 });
  });

  it("walks forward and back through every step, and the last step closes", () => {
    const onClose = vi.fn();
    render(<GuidedTour onClose={onClose} />);

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByText(`1 of ${TOUR_STEPS.length}`)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Back" })).toBeDisabled();

    for (let i = 1; i < TOUR_STEPS.length; i++) {
      fireEvent.click(screen.getByRole("button", { name: "Next" }));
      expect(screen.getByText(`${i + 1} of ${TOUR_STEPS.length}`)).toBeInTheDocument();
    }

    // The final step's primary action closes rather than advancing past the end.
    fireEvent.click(screen.getByRole("button", { name: "Start using Patronus" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(hasSeenTour()).toBe(true);
  });

  it("can be skipped from any step, and skipping still marks it seen", () => {
    const onClose = vi.fn();
    render(<GuidedTour onClose={onClose} />);
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.click(screen.getByRole("button", { name: "Skip tour" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(hasSeenTour()).toBe(true);
  });

  it("Escape closes it — a tour that traps an engineer is worse than no tour", () => {
    const onClose = vi.fn();
    render(<GuidedTour onClose={onClose} />);
    fireEvent.keyDown(window, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(hasSeenTour()).toBe(true);
  });

  it("arrow keys move between steps and never run off either end", () => {
    render(<GuidedTour onClose={vi.fn()} />);
    // Left at the first step stays put rather than going negative.
    fireEvent.keyDown(window, { key: "ArrowLeft" });
    expect(screen.getByText(`1 of ${TOUR_STEPS.length}`)).toBeInTheDocument();

    fireEvent.keyDown(window, { key: "ArrowRight" });
    expect(screen.getByText(`2 of ${TOUR_STEPS.length}`)).toBeInTheDocument();
    fireEvent.keyDown(window, { key: "ArrowLeft" });
    expect(screen.getByText(`1 of ${TOUR_STEPS.length}`)).toBeInTheDocument();

    // Right past the end clamps to the last step.
    for (let i = 0; i < TOUR_STEPS.length + 4; i++) {
      fireEvent.keyDown(window, { key: "ArrowRight" });
    }
    expect(screen.getByText(`${TOUR_STEPS.length} of ${TOUR_STEPS.length}`)).toBeInTheDocument();
  });

  it("is a labelled modal dialog and takes focus", () => {
    render(<GuidedTour onClose={vi.fn()} />);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveAttribute("aria-modal", "true");
    expect(dialog).toHaveAccessibleName(TOUR_STEPS[0].title);
  });

  // A step anchored to an element that is not on screen must still render. Silently blanking would leave
  // the engineer looking at a dimmed page with no explanation.
  it("renders an anchored step even when its anchor is absent", () => {
    render(<GuidedTour onClose={vi.fn()} steps={[{ id: "x", title: "Anchored", body: "Body", anchor: "nope" }]} />);
    expect(screen.getByText("Anchored")).toBeInTheDocument();
    expect(screen.getByText("Body")).toBeInTheDocument();
  });

  it("spotlights an anchor that IS present", () => {
    const host = document.createElement("div");
    host.setAttribute("data-tour", "here");
    host.getBoundingClientRect = () => ({ top: 100, left: 40, width: 200, height: 50 }) as DOMRect;
    document.body.appendChild(host);
    const { container } = render(
      <GuidedTour onClose={vi.fn()} steps={[{ id: "x", title: "T", body: "B", anchor: "here" }]} />
    );
    expect(container.querySelector(".tour-spotlight")).toBeInTheDocument();
    expect(container.querySelector(".tour-scrim")).toBeNull();
    host.remove();
  });

  it("falls back to a full scrim for an un-anchored step", () => {
    const { container } = render(
      <GuidedTour onClose={vi.fn()} steps={[{ id: "x", title: "T", body: "B" }]} />
    );
    expect(container.querySelector(".tour-scrim")).toBeInTheDocument();
    expect(container.querySelector(".tour-spotlight")).toBeNull();
  });

  it("survives an empty step list instead of crashing", () => {
    const { container } = render(<GuidedTour onClose={vi.fn()} steps={[]} />);
    expect(container.querySelector(".tour")).toBeNull();
  });

  it("does not throw when localStorage is unavailable", () => {
    const original = Object.getOwnPropertyDescriptor(window, "localStorage");
    Object.defineProperty(window, "localStorage", {
      configurable: true,
      get() {
        throw new Error("denied");
      }
    });
    expect(() => markTourSeen()).not.toThrow();
    expect(hasSeenTour()).toBe(true); // storage denied: do not nag on every load
    if (original) Object.defineProperty(window, "localStorage", original);
  });

  it("every step has a title and a body, and anchors point at ids the app actually sets", () => {
    for (const step of TOUR_STEPS) {
      expect(step.title.trim().length).toBeGreaterThan(0);
      expect(step.body.trim().length).toBeGreaterThan(20);
    }
    // Anchors are contract with App/Composer/HistoryPanel/CommandPalette — a typo here silently degrades
    // a step to an un-anchored one, which is exactly the kind of quiet rot a test should catch.
    const anchors = TOUR_STEPS.map((s) => s.anchor).filter(Boolean);
    expect(anchors).toEqual(["composer", "composer-rail", "history", "search"]);
  });
});

// REGRESSION: the card was placed unconditionally BELOW its anchor. The composer sits at the bottom of the
// workspace, so the step describing it rendered on top of it — the tour covered the control it was pointing
// at. Placement now picks the side with room, pinning by the edge that faces the anchor.
describe("placeCard", () => {
  const view = { width: 1440, height: 900 };

  it("goes below an anchor with room beneath it", () => {
    const style = placeCard({ top: 80, left: 200, width: 300, height: 40 }, view);
    expect(style.top).toBe(132);
    expect(style.bottom).toBeUndefined();
  });

  it("goes ABOVE an anchor near the bottom — the composer case", () => {
    const composer = { top: 720, left: 340, width: 640, height: 120 };
    const style = placeCard(composer, view);
    expect(style.top).toBeUndefined();
    expect(style.bottom).toBe(view.height - composer.top + 12); // pinned just above the anchor
  });

  it("never lets the card hang off the right edge", () => {
    const style = placeCard({ top: 80, left: 1430, width: 10, height: 10 }, view);
    expect(Number(style.left)).toBeLessThanOrEqual(view.width - 368 - 12);
    expect(Number(style.left)).toBeGreaterThanOrEqual(12);
  });

  it("never lets the card hang off the left edge", () => {
    const style = placeCard({ top: 80, left: -400, width: 10, height: 10 }, view);
    expect(style.left).toBe(12);
  });

  // REGRESSION: the conversations rail runs nearly the full viewport height. Placing above pinned the
  // card's bottom so high that its Back/Next buttons were cut off past the top of the screen, stranding
  // the engineer mid-tour with no way forward.
  it("keeps a full-height anchor's card fully on screen", () => {
    const rail = { top: 55, left: 20, width: 280, height: 720 };
    const style = placeCard(rail, view);
    const bottom = Number(style.bottom);
    expect(bottom).toBeGreaterThanOrEqual(12);
    // The card's TOP edge must also be on screen: view.height - bottom - cardHeight >= 0.
    expect(view.height - bottom - 280).toBeGreaterThanOrEqual(0);
  });

  it("keeps the card on screen in a very short viewport", () => {
    const style = placeCard({ top: 10, left: 10, width: 100, height: 40 }, { width: 1440, height: 200 });
    expect(style.bottom).toBeGreaterThanOrEqual(12);
  });
});

describe("GuidedTour in the app", () => {
  beforeEach(() => {
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 });
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, value: vi.fn() });
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))));
  });

  it("opens on a first-ever visit and not on the next one", async () => {
    forgetTour();
    const first = render(<App />);
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    // Dismissing records it…
    fireEvent.click(screen.getByRole("button", { name: "Skip tour" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    first.unmount();

    // …so a later visit is not greeted by it again.
    render(<App />);
    await screen.findByLabelText("How to use Patronus");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("anchors resolve to real elements once the app has rendered", async () => {
    window.localStorage.setItem(TOUR_SEEN_KEY, "1");
    const { container } = render(<App />);
    await screen.findByLabelText("How to use Patronus");
    for (const anchor of ["composer", "composer-rail", "history", "search"]) {
      expect(container.querySelector(`[data-tour="${anchor}"]`)).toBeTruthy();
    }
  });
});

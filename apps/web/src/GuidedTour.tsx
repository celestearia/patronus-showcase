// Business Purpose: the first thing a Field Service Engineer sees. A short, skippable walkthrough that
//   points at the real controls on screen and says what each one is for, so the first question they ask is
//   a useful one rather than an experiment. It runs once, on first open, and can be replayed from the
//   command palette.
// Criticality Level: [LOW] — it teaches, it never blocks. It cannot send a prompt, change a setting, or
//   alter a thread; skipping it costs nothing and it never returns uninvited.
// Interconnections & Dependencies: anchors to elements carrying `data-tour="<id>"` (App.tsx, Composer.tsx);
//   remembers completion in localStorage under TOUR_SEEN_KEY. No gateway calls — it is pure UI.
//
// WHY A SPOTLIGHT AND NOT A SLIDESHOW: an engineer is about to use this on a bench, one-handed, next to an
// instrument. A tour that describes the UI in the abstract has to be translated onto the screen afterwards.
// Pointing at the actual control removes that step.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { deployment } from "./deploymentVocabulary";

export const TOUR_SEEN_KEY = "patronus.tour.seen.v1";

/** A tour step. `anchor` is the `data-tour` id to spotlight; omit it for a centred, un-anchored step. */
export interface TourStep {
  id: string;
  title: string;
  body: string;
  anchor?: string;
}

// The tour covers what is ACTUALLY ON SCREEN at first open, plus one step that previews the shape of an
// answer. It deliberately does not walk through the Canvas or citations: those need a real answer, and a
// tour that lies about what is in front of you is worse than no tour.
export const TOUR_STEPS: TourStep[] = [
  {
    id: "welcome",
    title: "Patronus answers from your own manuals",
    body:
      "Every answer is grounded in your service documents and past cases, cited to its source, and produced " +
      "on this machine. Nothing you type or read here leaves it. This takes about a minute — press Esc to skip.",
  },
  {
    id: "composer",
    title: "Ask in plain words",
    body:
      `Describe the problem the way you would to a colleague — “no display on the ${deployment.exampleInstruments[0]} after a CMOS swap”. ` +
      "You do not need error codes or keywords, though they help when you have them.",
    anchor: "composer",
  },
  {
    id: "controls",
    title: "Change the scope when an answer misses",
    body:
      "Deep searches the product manuals as well as cases. Think shows the model's reasoning. The model " +
      "selector trades speed for depth. Start with the defaults; reach for these when an answer comes back thin.",
    anchor: "composer-rail",
  },
  {
    id: "history",
    title: "Your threads are kept",
    body:
      "Each job gets its own thread, saved on this machine and still here after a reload or a closed browser. " +
      "Older threads are archived rather than deleted, and come back when you open them.",
    anchor: "history",
  },
  {
    id: "palette",
    title: "Everything is one shortcut away",
    body:
      "Press ⌘K (Ctrl+K) to jump to a thread, change a setting, or start a new conversation without leaving " +
      "the keyboard. You can replay this tour from there at any time.",
    anchor: "search",
  },
  {
    id: "answers",
    title: "What an answer gives you",
    body:
      "A confidence badge, the procedure as tickable steps, and a citation for every source used — open one to " +
      "see the case or document behind it. Where the manual has a figure for the part, it opens beside the answer. " +
      "If the corpus cannot support an answer, Patronus says so instead of guessing.",
  },
];

interface Rect {
  top: number;
  left: number;
  width: number;
  height: number;
}

/** Measure an anchor by its `data-tour` id. Returns null when the element is absent or not laid out. */
function measureAnchor(anchor: string | undefined): Rect | null {
  if (!anchor || typeof document === "undefined") {
    return null;
  }
  const el = document.querySelector<HTMLElement>(`[data-tour="${anchor}"]`);
  if (!el || typeof el.getBoundingClientRect !== "function") {
    return null;
  }
  const r = el.getBoundingClientRect();
  if (!r || (r.width === 0 && r.height === 0)) {
    return null; // present but not laid out (hidden panel, collapsed rail) — treat as un-anchored
  }
  return { top: r.top, left: r.left, width: r.width, height: r.height };
}

export function hasSeenTour(): boolean {
  try {
    return window.localStorage.getItem(TOUR_SEEN_KEY) === "1";
  } catch {
    return true; // storage unavailable: do not nag on every load
  }
}

export function markTourSeen(): void {
  try {
    window.localStorage.setItem(TOUR_SEEN_KEY, "1");
  } catch {
    /* a tour that cannot be remembered is still better than one that throws */
  }
}

// Geometry constants. GAP is the breathing room between the spotlight and the card; CARD_MAX_HEIGHT is a
// conservative estimate used only to decide which SIDE of the anchor has room — the card is then pinned by
// the edge facing the anchor, so the estimate never has to be exact.
const GAP = 12;
const EDGE = 12;
const CARD_WIDTH = 368;
const CARD_MAX_HEIGHT = 280;

/**
 * Where to put the card relative to its spotlight.
 *
 * Below the anchor when there is room, ABOVE it when there is not — pinned by `bottom` in that case, so no
 * measurement of the rendered card is needed. This is the whole reason the function exists: the composer
 * sits at the bottom of the workspace, and a card placed unconditionally below it landed on top of the very
 * control the step was pointing at.
 */
export function placeCard(rect: Rect, view: { width: number; height: number }): React.CSSProperties {
  const left = Math.max(EDGE, Math.min(rect.left, Math.max(EDGE, view.width - CARD_WIDTH - EDGE)));
  const roomBelow = view.height - (rect.top + rect.height);
  if (roomBelow >= CARD_MAX_HEIGHT + GAP) {
    const maxTop = Math.max(EDGE, view.height - CARD_MAX_HEIGHT - EDGE);
    return { top: Math.min(rect.top + rect.height + GAP, maxTop), left };
  }
  // Above. Clamped at BOTH ends: a tall anchor — the conversations rail runs nearly the full height —
  // otherwise pins the card so high that its buttons are cut off past the top of the viewport. When
  // neither side has room the card overlaps the anchor, which is the lesser fault: an unreachable
  // "Next" strands the engineer mid-tour.
  const maxBottom = Math.max(EDGE, view.height - CARD_MAX_HEIGHT - EDGE);
  return { bottom: Math.min(Math.max(EDGE, view.height - rect.top + GAP), maxBottom), left };
}

export function GuidedTour({ onClose, steps = TOUR_STEPS }: { onClose: () => void; steps?: TourStep[] }) {
  const [index, setIndex] = useState(0);
  const [rect, setRect] = useState<Rect | null>(null);
  const cardRef = useRef<HTMLDivElement | null>(null);
  const step = steps[Math.min(index, steps.length - 1)];
  const isLast = index >= steps.length - 1;

  const finish = useCallback(() => {
    markTourSeen();
    onClose();
  }, [onClose]);

  // Re-measure on step change, and whenever the window moves under us. The anchor rect is viewport-relative,
  // so a scroll or resize invalidates it.
  useLayoutEffect(() => {
    const update = () => setRect(measureAnchor(step?.anchor));
    update();
    window.addEventListener("resize", update);
    window.addEventListener("scroll", update, true);
    return () => {
      window.removeEventListener("resize", update);
      window.removeEventListener("scroll", update, true);
    };
  }, [step?.anchor]);

  // Move focus into the card so the keyboard lands somewhere sensible and a screen reader announces the step.
  useEffect(() => {
    cardRef.current?.focus();
  }, [index]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        finish();
      } else if (e.key === "ArrowRight") {
        e.preventDefault();
        setIndex((i) => Math.min(i + 1, steps.length - 1));
      } else if (e.key === "ArrowLeft") {
        e.preventDefault();
        setIndex((i) => Math.max(i - 1, 0));
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [finish, steps.length]);

  if (!step) {
    return null;
  }

  const cardStyle: React.CSSProperties = rect
    ? placeCard(rect, { width: window.innerWidth, height: window.innerHeight })
    : {};

  return (
    <div className="tour" role="dialog" aria-modal="true" aria-labelledby="tour-title" data-tour-overlay>
      {rect ? (
        <div
          className="tour-spotlight"
          aria-hidden="true"
          style={{ top: rect.top - 6, left: rect.left - 6, width: rect.width + 12, height: rect.height + 12 }}
        />
      ) : (
        <div className="tour-scrim" aria-hidden="true" />
      )}

      <div
        className={`tour-card${rect ? " is-anchored" : " is-centred"}`}
        style={cardStyle}
        ref={cardRef}
        tabIndex={-1}
      >
        <p className="tour-progress" aria-hidden="true">
          {index + 1} of {steps.length}
        </p>
        <h2 className="tour-title" id="tour-title">
          {step.title}
        </h2>
        <p className="tour-body">{step.body}</p>

        <div className="tour-actions">
          <button type="button" className="tour-skip" onClick={finish}>
            {isLast ? "Close" : "Skip tour"}
          </button>
          <div className="tour-nav">
            <button
              type="button"
              className="tour-back"
              onClick={() => setIndex((i) => Math.max(i - 1, 0))}
              disabled={index === 0}
            >
              Back
            </button>
            <button
              type="button"
              className="tour-next"
              onClick={() => (isLast ? finish() : setIndex((i) => i + 1))}
            >
              {isLast ? "Start using Patronus" : "Next"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

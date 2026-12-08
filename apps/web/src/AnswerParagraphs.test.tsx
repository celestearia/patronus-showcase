import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderAnswerBlocks } from "./ThreadView";

// REGRESSION: the gateway deliberately preserves paragraph breaks in prose blocks — parseBlocks records a
// blank line "so multi-paragraph prose survives as separate paragraphs the client can split on". The client
// never split on them: every block's text went into ONE <p>, so a note carrying three paragraphs rendered
// as one wall of text.
//
// It surfaced when the procedural persona gained the safety rule. A real answer came back as
//
//   <conditional note>\n\nSafety: …unplugging the AC power cord…\n\nSources: …
//
// and the lethal-charge warning was swallowed mid-paragraph between a BIOS note and a citation list — the
// exact burial the rule exists to prevent.
describe("prose blocks keep their paragraphs", () => {
  const noop = vi.fn();

  function renderNote(text: string) {
    return render(<div>{renderAnswerBlocks([{ type: "note", text }], [], noop, [])}</div>);
  }

  it("splits a multi-paragraph note into one paragraph each", () => {
    const { container } = renderNote(
      "If the system was powered up, no setup is lost.\n\n" +
        "Safety: disconnect the mains lead before opening the enclosure.\n\n" +
        "Sources: Arbor Aspen Operating Manual."
    );
    const paras = container.querySelectorAll("p");
    expect(paras).toHaveLength(3);
    expect(paras[1].textContent).toMatch(/^Safety:/);
    expect(paras[2].textContent).toMatch(/^Sources:/);
  });

  it("keeps a single-paragraph block as one paragraph", () => {
    const { container } = renderNote("A single line of prose with no breaks.");
    expect(container.querySelectorAll("p")).toHaveLength(1);
  });

  it("does not emit empty paragraphs for runs of blank lines", () => {
    const { container } = renderNote("First.\n\n\n\nSecond.");
    const paras = [...container.querySelectorAll("p")];
    expect(paras).toHaveLength(2);
    for (const p of paras) expect(p.textContent?.trim()).not.toBe("");
  });

  it("renders a step's text unchanged", () => {
    render(<div>{renderAnswerBlocks([{ type: "step", text: "Disconnect the mains lead." }], [], noop, [])}</div>);
    expect(screen.getByText("Disconnect the mains lead.")).toBeInTheDocument();
  });

  // Entity links must survive the split — they are what makes a case number clickable, and they live
  // inside the paragraph text.
  it("keeps entity linking inside each paragraph", () => {
    const entities = [{ id: "case-00001713", kind: "case" as const, label: "Case 00001713" }];
    const { container } = render(
      <div>{renderAnswerBlocks([{ type: "note", text: "First para.\n\nSee Case 00001713 for detail." }], entities, noop, [])}</div>
    );
    expect(container.querySelectorAll("p")).toHaveLength(2);
    expect(container.textContent).toContain("Case 00001713");
  });
});

// Figure placement is decided by CAPTION MATCHING, never by the model's [Figure N] markers. Measured over
// real answers in spike_34 (13 adjudicated figures on the confident set):
//
//   markers only      2 correct,  3 wrong
//   markers-first     5 correct,  4 wrong   <- what shipped
//   caption only      5 correct,  1 wrong   <- this
//
// The model assigns figures POSITIONALLY: it walks the page-ordered figure list and drops labels on
// consecutive steps, so [Figure 2] lands on "remove the screws" and [Figure 3] on "unplug the battery"
// regardless of what the photographs show. Its markers are the weakest available signal, so they are
// stripped from the text and otherwise ignored.
describe("figure attribution", () => {
  const noop = vi.fn();
  const benchMeter = {
    label: "Figure 3",
    image: "bench-meter.jpg",
    caption: "Bench meter probes across a coin cell, reading DC volts."
  };

  it("places by caption, NOT by which step the marker sits on", () => {
    const { container } = render(
      <div>
        {renderAnswerBlocks(
          [
            // The model tagged the battery step FIRST — marker-based placement would put it here.
            { type: "step", text: "Detach the coin cell from the logic board [Figure 3]." },
            // ...but the caption is about a bench meter reading a voltage, which is THIS step.
            { type: "step", text: "Set the bench meter to DC volts and note the reading [Figure 3]." }
          ],
          [],
          noop,
          [benchMeter]
        )}
      </div>
    );
    const steps = [...container.querySelectorAll(".answer-block.step")];
    expect(steps[0].querySelector("img")).toBeNull();
    expect(steps[1].querySelector("img")).toBeTruthy();
    expect(container.querySelectorAll("img")).toHaveLength(1);
  });

  it("declines to place a figure whose caption matches nothing, even when the model tagged it", () => {
    // Tagging is not evidence. The caption and this step share ZERO tokens, under the floor, so this correctly
    // falls to the gallery rather than being forced onto the step the model pointed at. An orphaned image
    // is a safe failure; a confident wrong one beside a procedure step is not.
    const { container } = render(
      <div>
        {renderAnswerBlocks(
          [{ type: "step", text: "Refit the access panel [Figure 3]." }, { type: "step", text: "Refit the plate." }],
          [],
          noop,
          [benchMeter]
        )}
      </div>
    );
    expect(container.querySelector(".figure-gallery")).toBeTruthy();
    expect(container.querySelectorAll(".answer-block.step img")).toHaveLength(0);
  });

  // A figure that matches nothing must NOT be forced onto an unrelated step — a wrong attribution on a
  // procedure is worse than an unplaced image. The gallery stays as the honest fallback.
  it("leaves a genuinely unmatched figure in the gallery rather than guessing", () => {
    const { container } = render(
      <div>
        {renderAnswerBlocks(
          [{ type: "step", text: "Refit the shroud and its fasteners." }],
          [],
          noop,
          [{ label: "Figure 9", image: "rack.jpg", caption: "A server rack in a datacentre corridor." }]
        )}
      </div>
    );
    expect(container.querySelector(".figure-gallery")).toBeTruthy();
  });
});

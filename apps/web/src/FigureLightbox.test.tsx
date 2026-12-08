import { render, screen, fireEvent } from "@testing-library/react";
import { describe, it, expect } from "vitest";
import { renderAnswerBlocks } from "./ThreadView";
import type { Figure } from "./types";

// Regression guard: clicking an inline answer figure must open the enlarge lightbox. This behavior (FigureView's
// click-to-zoom) had no test, so a refactor could silently break "clicking a screenshot enlarges it".
describe("answer figure lightbox", () => {
  const figure: Figure = { label: "Figure 1", image: "cmos-battery.jpg", caption: "CMOS battery on the SBC" };

  it("opens the enlarge lightbox when an inline figure is clicked", () => {
    const blocks = [{ type: "step", text: "Locate and unplug the CMOS battery [Figure 1]." }] as never;
    render(<>{renderAnswerBlocks(blocks, [], () => {}, [figure])}</>);

    const openButton = screen.getByRole("button", { name: /Enlarge Figure 1/i });
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(openButton);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});
